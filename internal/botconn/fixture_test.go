package botconn

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/botconn/connmock"
	"github.com/dalton-hq/semper/internal/secrets"
	"github.com/dalton-hq/semper/internal/usage"
)

// fakeKeys is a keychain in memory: tests never touch the real one.
type fakeKeys struct {
	mu    sync.Mutex
	items map[string]string
	max   int   // the longest value it takes; 0 is any
	fail  error // every read and write fails with it
}

func (k *fakeKeys) Get(item string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.fail != nil {
		return "", k.fail
	}
	v, ok := k.items[item]
	if !ok {
		return "", fmt.Errorf("keychain %s: %w", item, secrets.ErrNotFound)
	}
	return v, nil
}

func (k *fakeKeys) Set(item, v string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.fail != nil {
		return k.fail
	}
	if k.max > 0 && len(v) > k.max {
		return errors.New("data passed to Set was too big")
	}
	k.items[item] = v
	return nil
}

func (k *fakeKeys) Delete(item string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.fail != nil {
		return k.fail
	}
	if _, ok := k.items[item]; !ok {
		return fmt.Errorf("keychain %s: %w", item, secrets.ErrNotFound)
	}
	delete(k.items, item)
	return nil
}

func (k *fakeKeys) breaks(err error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.fail = err
}

func (k *fakeKeys) all() map[string]string {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := map[string]string{}
	for i, v := range k.items {
		out[i] = v
	}
	return out
}

// logs is a log that hides nothing by itself.
type logs struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// clock is a clock a test moves.
type clock struct {
	mu sync.Mutex
	at time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

// rig is a manager and everything around it.
type rig struct {
	*Manager
	t     *testing.T
	store Store
	keys  *fakeKeys
	reg   *secrets.Registry
	log   *logs
	clock *clock
	meter *usage.Meter

	cmu     sync.Mutex
	changes []string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, store: NewMemStore(), keys: &fakeKeys{items: map[string]string{}}, log: &logs{}, clock: &clock{at: time.Now()}, meter: usage.NewMeter(nil)}
	r.start()
	return r
}

// start makes the manager; again, it is Semper after a restart.
func (r *rig) start() {
	r.t.Helper()
	r.reg = secrets.NewRegistry()
	m := New(Options{Store: r.store, Secrets: r.keys, Registry: r.reg, Now: r.clock.now, Version: "0.0.1-test", Meter: r.meter,
		Log: slog.New(slog.NewJSONHandler(r.log, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	m.OnChange(func(id string) {
		r.cmu.Lock()
		defer r.cmu.Unlock()
		r.changes = append(r.changes, id)
	})
	r.Manager = m
	r.t.Cleanup(m.Close)
}

func (r *rig) changeCount() int {
	r.cmu.Lock()
	defer r.cmu.Unlock()
	return len(r.changes)
}

func (r *rig) one(id string) Connector {
	r.t.Helper()
	cs, err := r.Get(ctx(r.t), []string{id})
	if err != nil || len(cs) != 1 {
		r.t.Fatalf("get %s: %v %v", id, cs, err)
	}
	return cs[0]
}

// add adds a connector that must work.
func (r *rig) add(url, token string) Connector {
	r.t.Helper()
	c, err := r.Add(ctx(r.t), "Tracker", url, token)
	if err != nil {
		r.t.Fatalf("add: %v", err)
	}
	return c
}

func ctx(t *testing.T) context.Context {
	t.Helper()
	c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return c
}

func mock(t *testing.T, o connmock.Options) *connmock.Server {
	t.Helper()
	s, err := connmock.New(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

// eventually waits for something another goroutine does.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("never happened: %s", what)
}

// contains fails t when s lacks a part.
func contains(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(s, p) {
			t.Errorf("%q does not say %q", s, p)
		}
	}
}

// notSent fails t unless err says that nothing ran.
func notSent(t *testing.T, err error, parts ...string) {
	t.Helper()
	if !errors.Is(err, ErrNotSent) {
		t.Fatalf("want ErrNotSent, got %v", err)
	}
	contains(t, err.Error(), append(parts, nothingRan)...)
}

// unknown fails t unless err says that the call may have run.
func unknown(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil || errors.Is(err, ErrNotSent) {
		t.Fatalf("want an unknown outcome, got %v", err)
	}
	contains(t, err.Error(), append(parts, "may have run")...)
}

// ---------- a server made by hand, for what a real one would not do ----------

// raw is a small MCP server that answers what a test says, word for word.
type raw struct {
	*httptest.Server
	mu   sync.Mutex
	got  []rpc
	http []*http.Request
}

type rpc struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// newRaw starts one. answer returns the result of a method as JSON, or an
// error object when it starts with "!"; "" lets the raw server answer.
func newRaw(t *testing.T, answer func(w http.ResponseWriter, m rpc) string) *raw {
	t.Helper()
	s := &raw{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var m rpc
		_ = json.Unmarshal(body, &m)
		s.mu.Lock()
		s.got = append(s.got, m)
		s.http = append(s.http, r)
		s.mu.Unlock()
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		a := answer(w, m)
		if a == "-" {
			return // it has answered
		}
		if len(m.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		if a == "" {
			switch m.Method {
			case "initialize":
				a = `{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"raw","version":"1"}}`
			case "tools/list":
				a = `{"tools":[{"name":"do","inputSchema":{"type":"object"}}]}`
			default:
				a = `!{"code":-32601,"message":"no such method"}`
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if e, bad := strings.CutPrefix(a, "!"); bad {
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":%s}`, m.ID, e)
			return
		}
		fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, m.ID, a)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *raw) count(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, m := range s.got {
		if m.Method == method {
			n++
		}
	}
	return n
}

// calling is a raw server whose tool "do" answers one thing.
func calling(t *testing.T, result string) *raw {
	return newRaw(t, func(_ http.ResponseWriter, m rpc) string {
		if m.Method == callMethod {
			return result
		}
		return ""
	})
}
