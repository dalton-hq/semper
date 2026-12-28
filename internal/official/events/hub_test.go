package events

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/official"
	"github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/secrets"
	"github.com/dalton-hq/semper/internal/store"
	"github.com/dalton-hq/semper/internal/usage"
)

const testSecret = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"

// fakeChatGPT is a dot's event address: it answers the challenge, keeps
// every post and checks each signature.
type fakeChatGPT struct {
	mu     sync.Mutex
	posts  []post
	status int  // for events; 0 is 202
	wrong  bool // echo a wrong challenge
	hang   chan struct{}
}

type post struct {
	headers http.Header
	body    map[string]any
	signed  bool
}

func (f *fakeChatGPT) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	ts, _ := strconv.ParseInt(r.Header.Get("webhook-timestamp"), 10, 64)
	want, _ := Sign(testSecret, r.Header.Get("webhook-id"), ts, raw)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	f.mu.Lock()
	f.posts = append(f.posts, post{headers: r.Header.Clone(), body: body, signed: want == r.Header.Get("webhook-signature")})
	status, wrong, hang := f.status, f.wrong, f.hang
	f.mu.Unlock()
	if body["type"] == "verification" {
		c, _ := body["challenge"].(string)
		if wrong {
			c = "nope"
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"challenge": c})
		return
	}
	if hang != nil {
		<-hang
	}
	if status == 0 {
		status = http.StatusAccepted
	}
	w.WriteHeader(status)
}

func (f *fakeChatGPT) all() []post {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]post(nil), f.posts...)
}

type harness struct {
	hub     *Hub
	chatgpt *fakeChatGPT
	secrets *MemSecrets
	store   *MemStore
	now     *time.Time
	revoked map[string]bool
	reg     *secrets.Registry
}

// newHarness sends every post for chatgpt.com to a local TLS server.
func newHarness(t *testing.T) *harness {
	t.Helper()
	f := &fakeChatGPT{}
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().String()
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // a test server
	now := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	h := &harness{chatgpt: f, secrets: NewMemSecrets(), store: NewMemStore(), now: &now, revoked: map[string]bool{}, reg: secrets.NewRegistry()}
	n := 0
	h.hub = New(Options{
		Platform: connector.Dots,
		Store:    h.store,
		Secrets:  h.secrets,
		Client:   &http.Client{Transport: tr},
		Registry: h.reg,
		Live:     func(_ context.Context, g string) bool { return !h.revoked[g] },
		Now:      func() time.Time { return *h.now },
		NewID:    func() string { n++; return "evt_" + strconv.Itoa(n) },
	})
	return h
}

func subscribeRaw(agent, url, secret string) json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"name":      EventName,
		"arguments": map[string]string{"agent": agent},
		"delivery":  map[string]string{"mode": "webhook", "url": url, "secret": secret},
	})
	return b
}

const callback = "https://chatgpt.com/backend-api/mcp/events/abc"

func TestListGivesTheOneEvent(t *testing.T) {
	h := newHarness(t)
	got, rerr := h.hub.List(context.Background())
	if rerr != nil {
		t.Fatal(rerr)
	}
	b, _ := json.Marshal(got)
	for _, want := range []string{`"name":"answers_waiting"`, `"delivery":["webhook"]`, `"inputSchema"`, `"payloadSchema"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("events/list lacks %s: %s", want, b)
		}
	}
}

func TestSubscribeChecksTheCallbackThenWakesOnceSigned(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if h.hub.Subscribed("scout") {
		t.Fatal("subscribed before subscribing")
	}
	got, rerr := h.hub.Subscribe(ctx, "grant-1", subscribeRaw("scout", callback, testSecret))
	if rerr != nil {
		t.Fatalf("subscribe: %+v", rerr)
	}
	res := got.(map[string]any)
	id, _ := res["id"].(string)
	if !strings.HasPrefix(id, "sub_") || res["refreshBefore"] != "2026-12-20T09:00:00Z" {
		t.Fatalf("result = %v", res)
	}
	posts := h.chatgpt.all()
	if len(posts) != 1 || posts[0].body["type"] != "verification" || !posts[0].signed {
		t.Fatalf("verification posts = %+v", posts)
	}
	if s, _ := h.secrets.Secret(id); s != testSecret {
		t.Fatal("the secret was not kept")
	}
	if h.reg.Scrub("x "+testSecret) == "x "+testSecret {
		t.Fatal("the secret is not registered for redaction")
	}
	if !h.hub.Subscribed("scout") || h.hub.Subscribed("other") {
		t.Fatal("Subscribed is wrong")
	}

	// The same subscribe again keeps one subscription with the same id.
	again, _ := h.hub.Subscribe(ctx, "grant-1", subscribeRaw("scout", callback, testSecret))
	if again.(map[string]any)["id"] != id {
		t.Fatal("a renewal changed the id")
	}
	if all, _ := h.store.All(ctx, connector.DotsID); len(all) != 1 {
		t.Fatalf("subscriptions = %d", len(all))
	}

	w := h.hub.Wake(ctx, "scout")
	if !w.Sent || w.Words != "" {
		t.Fatalf("wake = %+v", w)
	}
	posts = h.chatgpt.all()
	ev := posts[len(posts)-1]
	if !ev.signed {
		t.Fatal("the event is not signed with the subscription's secret")
	}
	for k, v := range map[string]string{"webhook-id": "evt_1", "X-MCP-Subscription-Id": id, "Content-Type": "application/json"} {
		if ev.headers.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, ev.headers.Get(k), v)
		}
	}
	data, _ := ev.body["data"].(map[string]any)
	if ev.body["eventId"] != "evt_1" || ev.body["name"] != EventName || data["agent"] != "scout" || len(data) != 1 {
		t.Fatalf("event body = %v", ev.body)
	}
	if _, ok := ev.body["cursor"]; !ok {
		t.Fatal("the body has no cursor")
	}
}

func TestSubscribeRefusals(t *testing.T) {
	cases := []struct {
		name string
		raw  json.RawMessage
		code int
		want string
	}{
		{"another event", json.RawMessage(`{"name":"x","arguments":{"agent":"a"},"delivery":{"mode":"webhook","url":"` + callback + `","secret":"` + testSecret + `"}}`), official.CodeInvalidParams, "one event"},
		{"bad agent", subscribeRaw("no spaces allowed", callback, testSecret), official.CodeInvalidParams, "arguments.agent"},
		{"not webhook", json.RawMessage(`{"name":"answers_waiting","arguments":{"agent":"a"},"delivery":{"mode":"poll"}}`), official.CodeInvalidParams, "webhook only"},
		{"another host", subscribeRaw("a", "https://evil.example/hook", testSecret), official.CodeInvalidParams, "not to evil.example"},
		{"a look-alike host", subscribeRaw("a", "https://chatgpt.com.evil.example/hook", testSecret), official.CodeInvalidParams, "not to"},
		{"http", subscribeRaw("a", "http://chatgpt.com/hook", testSecret), official.CodeInvalidParams, "https"},
		{"another port", subscribeRaw("a", "https://chatgpt.com:8443/hook", testSecret), official.CodeInvalidParams, "port 443"},
		{"userinfo", subscribeRaw("a", "https://u:p@chatgpt.com/hook", testSecret), official.CodeInvalidParams, "no name"},
		{"short secret", subscribeRaw("a", callback, "whsec_c2hvcnQ="), official.CodeInvalidParams, "secret"},
		{"not json", json.RawMessage(`[`), official.CodeInvalidParams, "shape"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			_, rerr := h.hub.Subscribe(context.Background(), "g", c.raw)
			if rerr == nil || rerr.Code != c.code || !strings.Contains(rerr.Message, c.want) {
				t.Fatalf("err = %+v, want %d with %q", rerr, c.code, c.want)
			}
			if len(h.chatgpt.all()) != 0 {
				t.Fatal("Semper posted to a refused address")
			}
		})
	}
}

func TestSubscribeFailsWhenTheChallengeIsNotEchoed(t *testing.T) {
	h := newHarness(t)
	h.chatgpt.wrong = true
	_, rerr := h.hub.Subscribe(context.Background(), "g", subscribeRaw("a", callback, testSecret))
	if rerr == nil || rerr.Code != CodeCallback {
		t.Fatalf("err = %+v", rerr)
	}
	if d, _ := rerr.Data.(map[string]string); d["reason"] != "challenge_failed" {
		t.Fatalf("data = %v", rerr.Data)
	}
	if h.hub.Subscribed("a") {
		t.Fatal("a failed check left a subscription")
	}
}

func TestSubscribeRefusesARevokedConnectionAndTheCap(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.revoked["gone"] = true
	if _, rerr := h.hub.Subscribe(ctx, "gone", subscribeRaw("a", callback, testSecret)); rerr == nil {
		t.Fatal("a revoked connection subscribed")
	}
	for i := range MaxSubscriptions {
		if _, rerr := h.hub.Subscribe(ctx, "g", subscribeRaw("a"+strconv.Itoa(i), callback, testSecret)); rerr != nil {
			t.Fatalf("subscribe %d: %+v", i, rerr)
		}
	}
	if _, rerr := h.hub.Subscribe(ctx, "g", subscribeRaw("one-more", callback, testSecret)); rerr == nil || !strings.Contains(rerr.Message, "at most") {
		t.Fatalf("past the cap: %+v", rerr)
	}
	// A renewal at the cap still goes through.
	if _, rerr := h.hub.Subscribe(ctx, "g", subscribeRaw("a0", callback, testSecret)); rerr != nil {
		t.Fatalf("renewal at the cap: %+v", rerr)
	}
}

func TestWakeIsNeverSentTwiceWhenUnclear(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if _, rerr := h.hub.Subscribe(ctx, "g", subscribeRaw("a", callback, testSecret)); rerr != nil {
		t.Fatal(rerr)
	}
	h.chatgpt.hang = make(chan struct{})
	defer close(h.chatgpt.hang)
	cctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	w := h.hub.Wake(cctx, "a")
	if w.Sent || !strings.Contains(w.Words, "does not send it again") {
		t.Fatalf("wake = %+v", w)
	}
	if n := len(h.chatgpt.all()); n != 2 { // verification + one event
		t.Fatalf("posts = %d, want 2", n)
	}
}

func TestWakeHonorsGoneRefusalsAndRevocation(t *testing.T) {
	ctx := context.Background()
	t.Run("410 drops the subscription", func(t *testing.T) {
		h := newHarness(t)
		got, _ := h.hub.Subscribe(ctx, "g", subscribeRaw("a", callback, testSecret))
		id := got.(map[string]any)["id"].(string)
		h.chatgpt.status = http.StatusGone
		w := h.hub.Wake(ctx, "a")
		if w.Sent || !strings.Contains(w.Words, "ended this subscription") {
			t.Fatalf("wake = %+v", w)
		}
		if h.hub.Subscribed("a") {
			t.Fatal("still subscribed after 410")
		}
		if s, _ := h.secrets.Secret(id); s != "" {
			t.Fatal("the secret outlived its subscription")
		}
	})
	t.Run("a refusal says so", func(t *testing.T) {
		h := newHarness(t)
		_, _ = h.hub.Subscribe(ctx, "g", subscribeRaw("a", callback, testSecret))
		h.chatgpt.status = http.StatusRequestEntityTooLarge
		if w := h.hub.Wake(ctx, "a"); w.Sent || !strings.Contains(w.Words, "HTTP 413") {
			t.Fatalf("wake = %+v", w)
		}
		if n := len(h.chatgpt.all()); n != 2 {
			t.Fatalf("posts = %d: a refusal was retried", n)
		}
	})
	t.Run("a revoked connection is not woken", func(t *testing.T) {
		h := newHarness(t)
		_, _ = h.hub.Subscribe(ctx, "g", subscribeRaw("a", callback, testSecret))
		h.revoked["g"] = true
		if w := h.hub.Wake(ctx, "a"); w.Sent || !strings.Contains(w.Words, "Nothing subscribed") {
			t.Fatalf("wake = %+v", w)
		}
		if n := len(h.chatgpt.all()); n != 1 {
			t.Fatalf("posts = %d", n)
		}
	})
	t.Run("an expired subscription is not woken", func(t *testing.T) {
		h := newHarness(t)
		_, _ = h.hub.Subscribe(ctx, "g", subscribeRaw("a", callback, testSecret))
		*h.now = h.now.Add(DefaultTTL)
		if h.hub.Subscribed("a") {
			t.Fatal("an expired subscription counts")
		}
	})
	t.Run("turning dots off drops every subscription", func(t *testing.T) {
		h := newHarness(t)
		got, _ := h.hub.Subscribe(ctx, "g", subscribeRaw("a", callback, testSecret))
		_, _ = h.hub.Subscribe(ctx, "g", subscribeRaw("b", callback, testSecret))
		h.hub.DropAll(ctx)
		if all, _ := h.store.All(ctx, connector.DotsID); len(all) != 0 {
			t.Fatalf("left %d", len(all))
		}
		if s, _ := h.secrets.Secret(got.(map[string]any)["id"].(string)); s != "" {
			t.Fatal("a secret outlived DropAll")
		}
	})
	t.Run("unsubscribe forgets it", func(t *testing.T) {
		h := newHarness(t)
		_, _ = h.hub.Subscribe(ctx, "g", subscribeRaw("a", callback, testSecret))
		if _, rerr := h.hub.Unsubscribe(ctx, "g", subscribeRaw("a", callback, "")); rerr != nil {
			t.Fatal(rerr)
		}
		if h.hub.Subscribed("a") {
			t.Fatal("still subscribed")
		}
		if _, rerr := h.hub.Unsubscribe(ctx, "g", subscribeRaw("a", callback, "")); rerr != nil {
			t.Fatal("unsubscribe is not idempotent")
		}
	})
}

func TestStoresKeepTheSameContract(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "semper.db"), store.Options{NormalizeVersion: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for name, s := range map[string]Store{"mem": NewMemStore(), "sql": SQLStore{Writer: db.Writer(), Reader: db.Reader()}} {
		t.Run(name, func(t *testing.T) {
			at := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
			a := Subscription{ID: "sub_a", Provider: connector.DotsID, Grant: "g", Agent: "scout", Event: EventName, URL: callback, CreatedAt: at, RefreshBefore: at.Add(time.Hour)}
			b := a
			b.ID, b.Agent = "sub_b", "other"
			c := a
			c.ID, c.Provider = "sub_c", connector.DuetID
			for _, x := range []Subscription{a, b, c} {
				if err := s.Put(ctx, x); err != nil {
					t.Fatal(err)
				}
			}
			a.RefreshBefore = at.Add(2 * time.Hour)
			if err := s.Put(ctx, a); err != nil {
				t.Fatal(err)
			}
			got, err := s.ByAgent(ctx, connector.DotsID, "scout")
			if err != nil || len(got) != 1 || !got[0].RefreshBefore.Equal(a.RefreshBefore) || got[0].URL != callback {
				t.Fatalf("by agent = %+v, %v", got, err)
			}
			all, _ := s.All(ctx, connector.DotsID)
			if len(all) != 2 {
				t.Fatalf("all = %d", len(all))
			}
			if err := s.Delete(ctx, "sub_a"); err != nil {
				t.Fatal(err)
			}
			if got, _ := s.ByAgent(ctx, connector.DotsID, "scout"); len(got) != 0 {
				t.Fatal("delete kept it")
			}
		})
	}
}

// The dots row in Settings, Usage says where events may go and counts each
// post under OpenAI dots.
func TestUsageDeclaresTheEventsHostsAndCountsThePosts(t *testing.T) {
	tool := official.ConnectorUsage(connector.Dots, 0, "0.1.0")
	hosts := fmt.Sprint(tool.Hosts)
	for _, d := range DefaultPolicy.Domains {
		if !strings.Contains(hosts, d) {
			t.Errorf("events may go under %s; the page does not say so", d)
		}
	}
	m := usage.NewMeter(time.Now)
	prev := usage.Default
	usage.Default = m
	t.Cleanup(func() { usage.Default = prev })
	h := newHarness(t)
	ctx := context.Background()
	if _, rerr := h.hub.Subscribe(ctx, "g", subscribeRaw("a", callback, testSecret)); rerr != nil {
		t.Fatal(rerr)
	}
	h.hub.Wake(ctx, "a")
	keys := tool.Keys()
	got := map[string]int64{}
	for _, c := range m.Snapshot() {
		if c.Tool != string(connector.DotsID) || !keys[c.Key] {
			t.Errorf("counted %+v, not declared for OpenAI dots", c)
		}
		got[c.Key] = c.N
	}
	if got[official.VerifyCall] != 1 || got[official.WakeCall] != 1 {
		t.Errorf("counts %v", got)
	}
}
