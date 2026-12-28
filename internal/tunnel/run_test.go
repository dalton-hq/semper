package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeRunner stands in for cloudflared: each start does the next step of
// its script. "busy" writes Cloudflare's 429 to the log and exits; "fail"
// exits with other words; "up:<host>" serves /quicktunnel and /ready on the
// metrics port the arguments name, like cloudflared once Cloudflare gave it
// a quick tunnel and it connected, until it is stopped or killed. drop and
// back take its connections away and give them back; say adds lines to its
// log. It never runs anything.
type fakeRunner struct {
	t *testing.T

	mu      sync.Mutex
	script  []string
	starts  [][]string
	confs   []string
	procs   map[int]*fakeProc
	next    int
	stopped []int
}

type fakeProc struct {
	pid  int
	done chan struct{}
	srv  *http.Server
	once sync.Once
	log  string
	// conns is how many connections to Cloudflare /ready reports.
	conns atomic.Int32
}

func (p *fakeProc) exit() {
	p.once.Do(func() {
		if p.srv != nil {
			p.srv.Close()
		}
		close(p.done)
	})
}

func newFakeRunner(t *testing.T, script ...string) *fakeRunner {
	f := &fakeRunner{t: t, script: script, procs: map[int]*fakeProc{}, next: 4100}
	t.Cleanup(func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, p := range f.procs {
			p.exit()
		}
	})
	return f
}

func (f *fakeRunner) Start(bin string, args []string, log string) (Proc, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, append([]string{bin}, args...))
	if len(args) != 8 || args[0] != "tunnel" || args[1] != "--no-autoupdate" || args[2] != "--metrics" || args[4] != "--url" || args[6] != "--config" {
		f.t.Errorf("cloudflared %v: not the quick tunnel's arguments", args)
		return Proc{}, errors.New("bad arguments")
	}
	conf, err := os.ReadFile(args[7])
	if err != nil {
		f.t.Errorf("cloudflared's config was not there when it started: %v", err)
	}
	f.confs = append(f.confs, string(conf))
	if !strings.HasPrefix(args[3], "127.0.0.1:") || !strings.HasPrefix(args[5], "http://127.0.0.1:") {
		f.t.Errorf("cloudflared %v: the metrics and the door must be on 127.0.0.1", args)
	}
	if len(f.script) == 0 {
		f.t.Errorf("an unexpected start: %v", args)
		return Proc{}, errors.New("no script left")
	}
	step := f.script[0]
	f.script = f.script[1:]
	f.next++
	p := &fakeProc{pid: f.next, done: make(chan struct{}), log: log}
	f.procs[p.pid] = p
	switch {
	case step == "busy":
		os.WriteFile(log, []byte(`2026-12-14T10:00:00Z INF Requesting new quick Tunnel on trycloudflare.com...
2026-12-14T10:00:01Z ERR Error unmarshaling QuickTunnel response: error code: 1015 error="invalid character 'e' looking for beginning of value" status_code="429 Too Many Requests"
failed to unmarshal quick Tunnel: invalid character 'e' looking for beginning of value
`), 0o600)
		p.exit()
	case step == "fail":
		os.WriteFile(log, []byte("2026-12-14T10:00:01Z ERR failed to request quick Tunnel: dial tcp: lookup api.trycloudflare.com: no such host\n"), 0o600)
		p.exit()
	case strings.HasPrefix(step, "up:"):
		host := strings.TrimPrefix(step, "up:")
		ln, err := net.Listen("tcp", args[3])
		if err != nil {
			f.t.Errorf("listen on %s: %v", args[3], err)
			p.exit()
			break
		}
		os.WriteFile(log, []byte("2026-12-14T19:00:01Z INF Registered tunnel connection connIndex=0 event=0 location=fra08 protocol=quic\n"), 0o600)
		p.conns.Store(4)
		mux := http.NewServeMux()
		mux.HandleFunc("/quicktunnel", func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"hostname":"%s"}`, host)
		})
		mux.HandleFunc("/ready", func(w http.ResponseWriter, r *http.Request) {
			n := p.conns.Load()
			if n == 0 {
				w.WriteHeader(http.StatusServiceUnavailable)
				fmt.Fprint(w, `{"status":503,"readyConnections":0,"connectorId":"5f0c0a3e-0d5b-4a8e-9f61-2b7b1d2c9a10"}`)
				return
			}
			fmt.Fprintf(w, `{"status":200,"readyConnections":%d,"connectorId":"5f0c0a3e-0d5b-4a8e-9f61-2b7b1d2c9a10"}`, n)
		})
		p.srv = &http.Server{Handler: mux}
		go p.srv.Serve(ln)
	default:
		f.t.Fatalf("unknown step %q", step)
	}
	return Proc{Pid: p.pid, Done: p.done}, nil
}

func (f *fakeRunner) Alive(pid int) bool {
	f.mu.Lock()
	p := f.procs[pid]
	f.mu.Unlock()
	if p == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (f *fakeRunner) Stop(pid int) error {
	f.mu.Lock()
	p := f.procs[pid]
	f.stopped = append(f.stopped, pid)
	f.mu.Unlock()
	if p == nil {
		return errors.New("no such process")
	}
	p.exit()
	return nil
}

// kill makes a tunnel die by itself.
func (f *fakeRunner) kill(pid int) {
	f.mu.Lock()
	p := f.procs[pid]
	f.mu.Unlock()
	p.exit()
}

// drop takes the tunnel's connections to Cloudflare away: /ready answers
// 503, and the log says what cloudflared said.
func (f *fakeRunner) drop(pid int, log string) {
	f.mu.Lock()
	p := f.procs[pid]
	f.mu.Unlock()
	p.conns.Store(0)
	f.say(pid, log)
}

// back gives the tunnel its connections again.
func (f *fakeRunner) back(pid int) {
	f.mu.Lock()
	p := f.procs[pid]
	f.mu.Unlock()
	p.conns.Store(4)
}

// say adds lines to the tunnel's log, as cloudflared would.
func (f *fakeRunner) say(pid int, lines string) {
	f.mu.Lock()
	p := f.procs[pid]
	f.mu.Unlock()
	l, err := os.OpenFile(p.log, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		f.t.Errorf("open the log: %v", err)
		return
	}
	defer l.Close()
	if _, err := l.WriteString(lines); err != nil {
		f.t.Errorf("write the log: %v", err)
	}
}

func (f *fakeRunner) startCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.starts)
}

func (f *fakeRunner) stops() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.stopped)
}

const testBin = "/opt/homebrew/bin/cloudflared"

// waits records each backoff and lets the test hold it.
type waits struct {
	mu   sync.Mutex
	got  []time.Duration
	hold chan struct{} // nil: return at once
}

func (w *waits) wait(ctx context.Context, d time.Duration) error {
	w.mu.Lock()
	w.got = append(w.got, d)
	hold := w.hold
	w.mu.Unlock()
	if hold == nil {
		return ctx.Err()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-hold:
		return nil
	}
}

func (w *waits) all() []time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.got)
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }

func (c *clock) add(d time.Duration) { c.mu.Lock(); defer c.mu.Unlock(); c.t = c.t.Add(d) }

func newManager(t *testing.T, home string, r Runner, w *waits, now func() time.Time) *Manager {
	t.Helper()
	return newManagerAfter(t, home, r, w, now, 0)
}

// newManagerAfter is newManager with Semper giving up on a tunnel with no
// connection after dead; 0 is the default.
func newManagerAfter(t *testing.T, home string, r Runner, w *waits, now func() time.Time, dead time.Duration) *Manager {
	t.Helper()
	if w == nil {
		w = &waits{}
	}
	m := New(Options{Home: home, Runner: r, Find: func() string { return testBin }, Wait: w.wait, Now: now,
		Poll: 5 * time.Millisecond, Watch: 10 * time.Millisecond, StartTimeout: 5 * time.Second, DeadAfter: dead,
		Logger: slog.New(slog.DiscardHandler)})
	t.Cleanup(m.Close)
	return m
}

func waitState(t *testing.T, m *Manager, what string, ok func(State) bool) State {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		st := m.State()
		if ok(st) {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: never; the tunnel is %+v", what, st)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func recordOf(t *testing.T, home string) Record {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(home, RecordFile))
	if err != nil {
		t.Fatalf("read the record: %v", err)
	}
	var r Record
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

// The tunnel starts with the quick tunnel's arguments, its address comes
// from the metrics endpoint, and its pid and port are written down.
func TestTheTunnelStartsAndGivesItsAddress(t *testing.T) {
	home := t.TempDir()
	r := newFakeRunner(t, "up:brave-otter.trycloudflare.com")
	m := newManager(t, home, r, nil, time.Now)
	m.Ensure(context.Background(), Door{Port: 7725})
	if p := m.State().Phase; p != Starting && p != Up {
		t.Errorf("right after Ensure: %q, want starting", p) // never off while it starts
	}
	st := waitState(t, m, "the address", func(s State) bool { return s.Phase == Up })
	if st.Host != "brave-otter.trycloudflare.com" || st.Binary != testBin || !st.ChangedAt.IsZero() {
		t.Fatalf("state = %+v", st)
	}
	args := r.starts[0]
	if args[0] != testBin || args[6] != "http://127.0.0.1:7725" {
		t.Errorf("started %v", args)
	}
	rec := recordOf(t, home)
	mport, _ := strconv.Atoi(strings.TrimPrefix(args[4], "127.0.0.1:"))
	if rec.Pid != 4101 || rec.MetricsPort != mport || rec.DoorPort != 7725 || rec.Host != st.Host {
		t.Errorf("record = %+v", rec)
	}
	m.Ensure(context.Background(), Door{Port: 7725}) // again: nothing new
	time.Sleep(30 * time.Millisecond)
	if n := r.startCount(); n != 1 {
		t.Errorf("started %d times, want once", n)
	}
}

// Cloudflare's 429: Semper waits 30 s, 60 s, 120 s, then every 2 min, and
// says Cloudflare is busy with the working light's words.
func TestBusyCloudflareBacksOff(t *testing.T) {
	for i, want := range []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 2 * time.Minute, 2 * time.Minute} {
		if got := Backoff(i); got != want {
			t.Errorf("Backoff(%d) = %v, want %v", i, got, want)
		}
	}
	home := t.TempDir()
	r := newFakeRunner(t, "busy", "busy", "busy", "fail", "up:calm-heron.trycloudflare.com")
	w := &waits{hold: make(chan struct{})}
	c := &clock{t: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)}
	m := newManager(t, home, r, w, c.now)
	m.Ensure(context.Background(), Door{Port: 7725})
	words := []string{
		"Cloudflare is busy. Semper tries again in 1 min.",
		"Cloudflare is busy. Semper tries again in 1 min.",
		"Cloudflare is busy. Semper tries again in 2 min.",
	}
	for i, want := range words {
		st := waitState(t, m, fmt.Sprintf("busy %d", i+1), func(s State) bool { return len(w.all()) == i+1 })
		if st.Phase != Busy || st.Words != want || !st.RetryAt.Equal(c.now().Add(Backoff(i))) {
			t.Errorf("after 429 number %d: %+v, want busy with %q", i+1, st, want)
		}
		w.hold <- struct{}{}
	}
	st := waitState(t, m, "the other failure", func(s State) bool { return len(w.all()) == 4 })
	if st.Phase != Failed || !strings.Contains(st.Words, "Semper tries again in 2 min.") {
		t.Errorf("after another failure: %+v", st)
	}
	w.hold <- struct{}{}
	st = waitState(t, m, "the address", func(s State) bool { return s.Phase == Up })
	if st.Host != "calm-heron.trycloudflare.com" || st.Words != "" || !st.RetryAt.IsZero() {
		t.Errorf("after the backoff: %+v", st)
	}
	if got := w.all(); !slices.Equal(got, []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 2 * time.Minute}) {
		t.Errorf("waited %v", got)
	}
}

// A restart of Semper reuses the tunnel that still runs and points at this
// door: the same address, and no new cloudflared.
func TestARestartReusesTheTunnel(t *testing.T) {
	home := t.TempDir()
	r := newFakeRunner(t, "up:brave-otter.trycloudflare.com")
	m := newManager(t, home, r, nil, time.Now)
	m.Ensure(context.Background(), Door{Port: 7725})
	waitState(t, m, "the address", func(s State) bool { return s.Phase == Up })
	m.Close() // Semper quits: the tunnel keeps running
	if len(r.stops()) != 0 || !r.Alive(4101) {
		t.Fatalf("quitting Semper stopped the tunnel: stops %v", r.stops())
	}

	m2 := newManager(t, home, r, nil, time.Now)
	m2.Ensure(context.Background(), Door{Port: 7725})
	st := waitState(t, m2, "the address after a restart", func(s State) bool { return s.Phase == Up })
	if st.Host != "brave-otter.trycloudflare.com" || !st.ChangedAt.IsZero() {
		t.Errorf("after a restart: %+v", st)
	}
	if n := r.startCount(); n != 1 {
		t.Errorf("started %d cloudflareds, want the one reused", n)
	}
}

// A recorded tunnel that points at another door is stopped, and a new one
// starts for this door.
func TestARecordedTunnelForAnotherDoorIsReplaced(t *testing.T) {
	home := t.TempDir()
	r := newFakeRunner(t, "up:brave-otter.trycloudflare.com", "up:calm-heron.trycloudflare.com")
	m := newManager(t, home, r, nil, time.Now)
	m.Ensure(context.Background(), Door{Port: 7725})
	waitState(t, m, "the address", func(s State) bool { return s.Phase == Up })
	m.Close()

	m2 := newManager(t, home, r, nil, time.Now)
	m2.Ensure(context.Background(), Door{Port: 7800})
	st := waitState(t, m2, "the new door's address", func(s State) bool { return s.Phase == Up && s.Host == "calm-heron.trycloudflare.com" })
	if !slices.Equal(r.stops(), []int{4101}) {
		t.Errorf("stops = %v, want the old tunnel stopped", r.stops())
	}
	if rec := recordOf(t, home); rec.DoorPort != 7800 || rec.Pid != 4102 {
		t.Errorf("record = %+v", rec)
	}
	_ = st
}

// A tunnel that dies is replaced at once. Its address changes, and Semper
// says when and from what.
func TestADeadTunnelIsReplacedWithANewAddress(t *testing.T) {
	home := t.TempDir()
	r := newFakeRunner(t, "up:brave-otter.trycloudflare.com", "up:calm-heron.trycloudflare.com")
	c := &clock{t: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)}
	m := newManager(t, home, r, nil, c.now)
	m.Ensure(context.Background(), Door{Port: 7725})
	waitState(t, m, "the address", func(s State) bool { return s.Phase == Up })
	c.mu.Lock()
	c.t = c.t.Add(time.Hour)
	c.mu.Unlock()
	r.kill(4101)
	st := waitState(t, m, "a new address", func(s State) bool { return s.Phase == Up && s.Host == "calm-heron.trycloudflare.com" })
	if st.Previous != "brave-otter.trycloudflare.com" || !st.ChangedAt.Equal(c.now()) {
		t.Errorf("after the change: %+v", st)
	}
	if rec := recordOf(t, home); rec.Host != st.Host || rec.Previous != st.Previous || !rec.ChangedAt.Equal(st.ChangedAt) {
		t.Errorf("record = %+v", rec)
	}
}

// Semper was away while the tunnel died: the next start opens a new one and
// says the address changed, from the one written down.
func TestADeadTunnelAfterARestartChangesTheAddress(t *testing.T) {
	home := t.TempDir()
	r := newFakeRunner(t, "up:brave-otter.trycloudflare.com", "up:calm-heron.trycloudflare.com")
	m := newManager(t, home, r, nil, time.Now)
	m.Ensure(context.Background(), Door{Port: 7725})
	waitState(t, m, "the address", func(s State) bool { return s.Phase == Up })
	m.Close()
	r.kill(4101)

	m2 := newManager(t, home, r, nil, time.Now)
	m2.Ensure(context.Background(), Door{Port: 7725})
	st := waitState(t, m2, "a new address", func(s State) bool { return s.Phase == Up })
	if st.Host != "calm-heron.trycloudflare.com" || st.Previous != "brave-otter.trycloudflare.com" || st.ChangedAt.IsZero() {
		t.Errorf("after the restart: %+v", st)
	}
	if len(r.stops()) != 0 {
		t.Errorf("stopped %v: a dead pid is never signalled", r.stops())
	}
}

// Turn off stops the tunnel and forgets it: the next one is a new address,
// and not a change the person must pass on.
func TestStopKillsTheTunnelAndForgetsIt(t *testing.T) {
	home := t.TempDir()
	r := newFakeRunner(t, "up:brave-otter.trycloudflare.com", "up:calm-heron.trycloudflare.com")
	m := newManager(t, home, r, nil, time.Now)
	m.Ensure(context.Background(), Door{Port: 7725})
	waitState(t, m, "the address", func(s State) bool { return s.Phase == Up })
	m.Stop()
	if !slices.Equal(r.stops(), []int{4101}) || r.Alive(4101) {
		t.Fatalf("stops = %v, want the tunnel stopped", r.stops())
	}
	if st := m.State(); st.Phase != Off || st.Host != "" {
		t.Errorf("after Stop: %+v", st)
	}
	if _, err := os.Stat(filepath.Join(home, RecordFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the record stays after Stop: %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	if n := r.startCount(); n != 1 {
		t.Errorf("a stopped tunnel came back: %d starts", n)
	}
	m.Ensure(context.Background(), Door{Port: 7725})
	st := waitState(t, m, "a new tunnel", func(s State) bool { return s.Phase == Up })
	if st.Host != "calm-heron.trycloudflare.com" || !st.ChangedAt.IsZero() || st.Previous != "" {
		t.Errorf("after Stop and a new start: %+v", st)
	}
}

// Stop also ends a tunnel Semper found from before a restart, and only
// one that still answers as a quick tunnel: a pid alone is never killed.
func TestStopEndsAReusedTunnel(t *testing.T) {
	home := t.TempDir()
	r := newFakeRunner(t, "up:brave-otter.trycloudflare.com")
	m := newManager(t, home, r, nil, time.Now)
	m.Ensure(context.Background(), Door{Port: 7725})
	waitState(t, m, "the address", func(s State) bool { return s.Phase == Up })
	m.Close()

	m2 := newManager(t, home, r, nil, time.Now)
	m2.Stop()
	if !slices.Equal(r.stops(), []int{4101}) {
		t.Errorf("stops = %v, want the reused tunnel stopped", r.stops())
	}

	// A record whose pid is alive but answers nothing: forgotten, never killed.
	os.WriteFile(filepath.Join(home, RecordFile), []byte(`{"pid":4101,"metrics_port":1,"door_port":7725}`), 0o600)
	r2 := newFakeRunner(t)
	r2.procs[4101] = &fakeProc{pid: 4101, done: make(chan struct{})}
	m3 := newManager(t, home, r2, nil, time.Now)
	m3.Stop()
	if len(r2.stops()) != 0 {
		t.Errorf("killed a pid that is not a quick tunnel: %v", r2.stops())
	}
}

// With no cloudflared, Semper says so; Get cloudflared downloads it and the
// tunnel starts. A refused download says why in one sentence.
func TestMissingCloudflared(t *testing.T) {
	home := t.TempDir()
	r := newFakeRunner(t, "up:brave-otter.trycloudflare.com")
	var mu sync.Mutex
	found := ""
	downloads := []error{errors.New(MismatchWords), nil}
	m := New(Options{Home: home, Runner: r, Poll: 5 * time.Millisecond, Watch: 10 * time.Millisecond, Logger: slog.New(slog.DiscardHandler),
		Find: func() string { mu.Lock(); defer mu.Unlock(); return found },
		Download: func(context.Context) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			err := downloads[0]
			downloads = downloads[1:]
			if err != nil {
				return "", wordsErr{words: err.Error()}
			}
			found = filepath.Join(home, "bin", "cloudflared")
			return found, nil
		}})
	t.Cleanup(m.Close)
	m.Ensure(context.Background(), Door{Port: 7725})
	st := waitState(t, m, "missing", func(s State) bool { return s.Phase == Missing })
	if st.Words != MissingWords {
		t.Errorf("missing: %+v", st)
	}
	m.GetBinary(context.Background())
	st = waitState(t, m, "the refusal", func(s State) bool { return s.Phase == Missing && s.Words != MissingWords })
	if st.Words != MismatchWords {
		t.Errorf("after a refused download: %q", st.Words)
	}
	m.GetBinary(context.Background())
	st = waitState(t, m, "the address", func(s State) bool { return s.Phase == Up })
	if st.Binary != filepath.Join(home, "bin", "cloudflared") || r.starts[0][0] != st.Binary {
		t.Errorf("after the download: %+v, started %v", st, r.starts)
	}
}

// Get cloudflared with nobody wanting a tunnel only downloads it.
func TestGetBinaryWithNoTunnelWanted(t *testing.T) {
	home := t.TempDir()
	r := newFakeRunner(t)
	m := New(Options{Home: home, Runner: r, Logger: slog.New(slog.DiscardHandler), Find: func() string { return "" },
		Download: func(context.Context) (string, error) { return "/x/cloudflared", nil }})
	t.Cleanup(m.Close)
	m.GetBinary(context.Background())
	st := waitState(t, m, "downloaded", func(s State) bool { return s.Phase == Off && s.Binary != "" })
	if st.Binary != "/x/cloudflared" || r.startCount() != 0 {
		t.Errorf("state %+v, starts %d", st, r.startCount())
	}
}

// Cloudflare's 429 reads differently across cloudflared releases. The second
// wording is what cloudflared 2026.12.0 printed on
// 2026-12-14, twice, before a quick tunnel came up on the third try.
func TestQuickTunnel429ReadsEachWordingCloudflaredUses(t *testing.T) {
	for _, tc := range []struct {
		name, log string
		want      bool
	}{
		{"error 1015", `ERR Error unmarshaling QuickTunnel response: error code: 1015 status_code="429 Too Many Requests"`, true},
		{"provisioning failed", "INF Requesting new quick Tunnel on trycloudflare.com...\nquick tunnel provisioning failed with status 429: [10000] Tunnelstore request failed\n", true},
		{"no such host", "ERR failed to request quick Tunnel: dial tcp: lookup api.trycloudflare.com: no such host\n", false},
		{"a 4290 port is not a 429", "INF Starting metrics server on 127.0.0.1:4290/metrics\n", false},
	} {
		if got := quickTunnel429(tc.log); got != tc.want {
			t.Errorf("%s: quickTunnel429 = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// On macOS and Linux the tunnel's own door is a private socket: cloudflared
// is told of nothing else, so the tunnel leads nowhere while Semper is
// closed, whoever takes a port (DECISIONS 374).
func TestTheTunnelLeadsToThePrivateSocket(t *testing.T) {
	home := t.TempDir()
	f := newFakeRunner(t, "up:brave-otter.trycloudflare.com", "up:calm-heron.trycloudflare.com")
	door := Door{Port: 7725, Socket: filepath.Join(home, "door.sock")}
	up := func(m *Manager) State {
		return waitState(t, m, "the address", func(s State) bool { return s.Phase == Up })
	}
	m := newManager(t, home, f, nil, time.Now)
	m.Ensure(context.Background(), Door{Port: 7725}) // a Semper from before
	up(m)
	m.Close()

	m2 := newManager(t, home, f, nil, time.Now)
	m2.Ensure(context.Background(), door)
	if st := up(m2); st.Host != "calm-heron.trycloudflare.com" || !slices.Equal(f.stopped, []int{4101}) {
		t.Errorf("the tunnel to the port was kept: %+v, stopped %v", st, f.stopped)
	}
	if args := f.starts[1][1:]; args[5] != "http://127.0.0.1:0" {
		t.Errorf("--url %s: a port that could be someone else's", args[5])
	}
	want := `service: "unix:` + door.Socket + `"`
	if conf := f.confs[1]; !strings.Contains(conf, want) || strings.Contains(conf, "7725") || strings.Contains(conf, "http:") {
		t.Errorf("cloudflared's config:\n%s\nwant only %s", conf, want)
	}
	if fi, err := os.Stat(filepath.Join(home, ConfigFile)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the config file: %v %v", fi, err)
	}
	if rec := recordOf(t, home); rec.DoorSocket != door.Socket {
		t.Errorf("the record's door: %+v", rec)
	}
	m2.Close()

	// The same socket, another port: the socket is what counts.
	m3 := newManager(t, home, f, nil, time.Now)
	m3.Ensure(context.Background(), Door{Port: 7800, Socket: door.Socket})
	if st := up(m3); st.Host != "calm-heron.trycloudflare.com" || len(f.stopped) != 1 {
		t.Errorf("the tunnel to the same socket was not reused: %+v, stopped %v", st, f.stopped)
	}
}
