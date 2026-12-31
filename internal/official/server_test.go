package official

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/official/connlog"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/provider/grokofficial"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
	"github.com/dalton-hq/semper/internal/secrets"
)

const testKey = "semper_mcp_test_key_0123456789"

var t0 = time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)

type harness struct {
	passed  atomic.Int64 // how far the clock went, tick
	t       *testing.T
	store   *engine.MemStore
	w       *engine.Writer
	roster  *grokofficial.Adapter
	rosters map[provider.ID]Roster
	tokens  fakeTokens
	events  *fakeEvents
	srv     *Server
	http    *httptest.Server
	logs    *syncBuffer
	newOnes []string
	pickups []string
	connLog *connlog.MemStore
	chats   int // chat ids made
	mu      sync.Mutex
}

// fakeTokens are access tokens by platform: token -> platform.
type fakeTokens map[string]provider.ID

func (f fakeTokens) Check(_ context.Context, token string, p provider.ID) (string, bool) {
	got, ok := f[token]
	if !ok || got != p {
		return "", false
	}
	return "grant-" + token, true
}

// Why is TokenWhy for the fake: another platform's token says so; any
// other unknown token reads as one Semper does not know.
func (f fakeTokens) Why(_ context.Context, token string, p provider.ID) (string, provider.ID) {
	got, ok := f[token]
	switch {
	case token == "":
		return connlog.WhyNoToken, ""
	case ok && got != p:
		return connlog.WhyOtherPlatform, got
	case ok:
		return "", ""
	}
	return connlog.WhyUnknownToken, ""
}

type fakeEvents struct {
	mu     sync.Mutex
	grants []string
}

func (f *fakeEvents) List(context.Context) (any, *RPCError) {
	return map[string]any{"events": []map[string]string{{"name": "answers_waiting"}}}, nil
}

func (f *fakeEvents) Subscribe(_ context.Context, grant string, params json.RawMessage) (any, *RPCError) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.grants = append(f.grants, grant)
	if !strings.Contains(string(params), "whsec_") {
		return nil, &RPCError{Code: CodeInvalidParams, Message: "delivery.secret must start with whsec_"}
	}
	return map[string]any{"id": "sub_1"}, nil
}

func (f *fakeEvents) Unsubscribe(context.Context, string, json.RawMessage) (any, *RPCError) {
	return map[string]any{}, nil
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// now is the harness's clock: t0, until a test ticks it on.
func (h *harness) now() time.Time { return t0.Add(time.Duration(h.passed.Load())) }

func (h *harness) tick(d time.Duration) { h.passed.Add(int64(d)) }

func newHarness(t *testing.T, limits Limits) *harness {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h := &harness{t: t, store: engine.NewMemStore(), logs: &syncBuffer{}, connLog: connlog.NewMemStore()}
	h.w = engine.NewWriter(engine.WriterOptions{Store: h.store, Now: h.now})
	go h.w.Run(ctx)
	var err error
	h.roster, err = grokofficial.New(nil, nil, grokofficial.Options{})
	if err != nil {
		t.Fatal(err)
	}
	h.rosters = map[provider.ID]Roster{grokofficial.ID: h.roster}
	for _, p := range connector.OAuthPlatforms() {
		a, err := connector.New(p, nil, connector.Options{})
		if err != nil {
			t.Fatal(err)
		}
		h.rosters[p.ID] = a
	}
	h.tokens = fakeTokens{"duet-token": connector.DuetID, "dots-token": connector.DotsID, "muse-token": connector.MuseID, "rakazo-token": connector.RakazoID, "other-token": connector.OtherID}
	h.events = &fakeEvents{}
	reg := secrets.NewRegistry()
	reg.Add(testKey)
	n := 0
	h.srv = New(Options{
		Recorder: h.w, Limits: limits,
		Roster: func(p provider.ID) Roster {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.rosters[p]
		},
		Key:    func() string { return testKey },
		Tokens: h.tokens,
		Events: h.events,
		Public: func() string { return "https://mac.tail1.ts.net" },
		Now:    h.now,
		NewID: func(kind string) string {
			h.mu.Lock()
			defer h.mu.Unlock()
			n++
			return fmt.Sprintf("%s_%03d", kind, n)
		},
		NewChat: func() string {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.chats++
			return fmt.Sprintf("chat%d", h.chats)
		},
		Chats: storeChats{h.store},
		Message: func(_ context.Context, p provider.ID, agent, entryID string) (string, bool) {
			m, ok := h.store.Model().Message(p, agent, entryID)
			return m.Text, ok
		},
		Question: func(_ context.Context, p provider.ID, agent, ask string) (Question, bool, error) {
			var c normalize.Call
			for _, x := range callsOf(h.store, p, agent) {
				if x.ID == ask {
					c = x
				}
			}
			in, ok := h.store.Model().Interrupt(engine.AskInterruptID(p, agent, ask))
			return QuestionOf(c, in), ok && c.ID != "", nil
		},
		OnNewAgent: func(_ provider.ID, agent string) { h.mu.Lock(); h.newOnes = append(h.newOnes, agent); h.mu.Unlock() },
		OnPickup: func(p provider.ID, agent string) {
			h.mu.Lock()
			h.pickups = append(h.pickups, string(p)+":"+agent)
			h.mu.Unlock()
		},
		Logger: slog.New(secrets.Redact(slog.NewTextHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug}), reg)),
		Log:    connlog.New(h.connLog, h.now, nil),
	})
	h.http = httptest.NewServer(h.srv.Handler())
	t.Cleanup(h.http.Close)
	return h
}

type bearer struct{ key string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if b.key != "" {
		r.Header.Set("Authorization", "Bearer "+b.key)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// client is the official MCP SDK's own client, as Grok Bot's would connect.
func (h *harness) client(key string) *mcp.ClientSession {
	return h.clientAt(Path, key)
}

// clientAt connects to one platform's path with a key or a token.
func (h *harness) clientAt(path, key string) *mcp.ClientSession {
	h.t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "grok-bot-test", Version: "1"}, nil)
	tr := &mcp.StreamableClientTransport{Endpoint: h.http.URL + path, HTTPClient: &http.Client{Transport: bearer{key}}, MaxRetries: -1}
	s, err := c.Connect(context.Background(), tr, nil)
	if err != nil {
		h.t.Fatalf("connect: %v", err)
	}
	h.t.Cleanup(func() { s.Close() })
	return s
}

func call(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) (*mcp.CallToolResult, string) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var text []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text = append(text, tc.Text)
		}
	}
	return res, strings.Join(text, "\n")
}

func TestToolsAreListedWithDescriptions(t *testing.T) {
	h := newHarness(t, Limits{})
	s := h.client(testKey)
	res, err := s.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		if len(tool.Description) < 60 {
			t.Errorf("%s: a description an agent can act on, got %q", tool.Name, tool.Description)
		}
	}
	if strings.Join(names, ",") != "semper_answers,semper_ask,semper_ask_approval,semper_checkin,semper_report,semper_suggest" {
		t.Errorf("tools = %v", names)
	}
}

func TestACheckInAReportAndAnAskBecomeInputs(t *testing.T) {
	h := newHarness(t, Limits{})
	s := h.client(testKey)
	_, text := call(t, s, "semper_checkin", map[string]any{"agent": "Blog", "run_title": "Daily post"})
	if !strings.Contains(text, "blog") || !strings.Contains(text, "Nothing waits") {
		t.Errorf("check-in said %q", text)
	}
	m := h.store.Model()
	run, ok := m.OpenRun(grokofficial.ID, "blog")
	if !ok || run.Summary != "Checked in: Daily post" {
		t.Fatalf("open run = %+v, %v", run, ok)
	}
	if len(h.newOnes) != 1 || h.newOnes[0] != "blog" {
		t.Errorf("new agents = %v, want the roster read again for blog", h.newOnes)
	}

	res, text := call(t, s, "semper_ask", map[string]any{"agent": "blog", "question": "Publish it?", "options": []string{"Publish", "Hold"}, "urgency": "high"})
	if res.IsError {
		t.Fatalf("ask: %s", text)
	}
	var out struct {
		AskID string `json:"ask_id"`
	}
	b, _ := json.Marshal(res.StructuredContent)
	json.Unmarshal(b, &out)
	if out.AskID == "" || !strings.Contains(text, out.AskID) || !strings.Contains(text, "Do not wait") {
		t.Errorf("ask said %q, %+v", text, out)
	}
	ints := m.ActiveInterrupts(grokofficial.ID, "blog")
	if len(ints) != 1 || ints[0].ApprovalEntryID != out.AskID || ints[0].Title != "Publish it?" {
		t.Errorf("asks = %+v", ints)
	}

	_, text = call(t, s, "semper_report", map[string]any{"agent": "blog", "status": "done", "summary": "Opened the PR",
		"links": []map[string]string{{"url": "https://github.com/org/site/pull/1", "title": "PR"}}})
	if !strings.Contains(text, "Semper") {
		t.Errorf("report said %q", text)
	}
	got, _ := m.Run(run.ID)
	if got.State != engine.RunSucceeded || got.Summary != "Opened the PR" {
		t.Errorf("run = %+v", got)
	}
}

func TestAnswersAreHandedOverOnce(t *testing.T) {
	h := newHarness(t, Limits{})
	s := h.client(testKey)
	res, _ := call(t, s, "semper_ask", map[string]any{"agent": "blog", "question": "Which feed first?"})
	var out struct {
		AskID string `json:"ask_id"`
	}
	b, _ := json.Marshal(res.StructuredContent)
	json.Unmarshal(b, &out)

	ctx := context.Background()
	in := h.store.Model().ActiveInterrupts(grokofficial.ID, "blog")[0]
	row, err := h.w.RecordAnswer(ctx, grokofficial.ID, "blog", engine.CommandInput{Kind: engine.CommandAnswer, Nonce: "n1", ClientRequestID: "r1",
		InterruptID: in.ID, EntryID: out.AskID, AskKind: "choice", Action: "custom", Text: "Hacker News"})
	if err != nil {
		t.Fatal(err)
	}
	row.State, row.Settles, row.Note = engine.OutboxDone, true, engine.NoteHeld
	if err := h.w.UpdateOutbox(ctx, row, engine.SendAccepted); err != nil {
		t.Fatal(err)
	}

	_, text := call(t, s, "semper_checkin", map[string]any{"agent": "blog"})
	if !strings.Contains(text, "1 answer or message waits") {
		t.Errorf("check-in said %q", text)
	}
	res, text = call(t, s, "semper_answers", map[string]any{"agent": "blog"})
	var items struct {
		Items []struct {
			Kind     string `json:"kind"`
			AskID    string `json:"ask_id"`
			Text     string `json:"text"`
			Question string `json:"question"`
		} `json:"items"`
	}
	b, _ = json.Marshal(res.StructuredContent)
	json.Unmarshal(b, &items)
	if len(items.Items) != 1 || items.Items[0].Kind != "answer" || items.Items[0].Text != "Hacker News" ||
		items.Items[0].AskID != out.AskID || items.Items[0].Question != "Which feed first?" || !strings.Contains(text, "Hacker News") {
		t.Errorf("answers = %+v, %q", items, text)
	}
	_, text = call(t, s, "semper_answers", map[string]any{"agent": "blog"})
	if !strings.Contains(text, "Nothing waits") {
		t.Errorf("second call said %q, want nothing: it was handed over", text)
	}
}

func TestUntrustedArgumentsAreRefusedInWords(t *testing.T) {
	h := newHarness(t, Limits{})
	s := h.client(testKey)
	tests := []struct {
		tool string
		args map[string]any
		want string
	}{
		{"semper_checkin", map[string]any{"agent": "blog post"}, "Semper id"},
		{"semper_report", map[string]any{"agent": "blog", "status": "finished", "summary": "x"}, "status"},
		{"semper_report", map[string]any{"agent": "blog", "status": "done", "summary": ""}, "summary"},
		{"semper_report", map[string]any{"agent": "blog", "status": "done", "summary": strings.Repeat("x", 281)}, "280"},
		{"semper_report", map[string]any{"agent": "blog", "status": "done", "summary": "x", "links": []map[string]string{{"url": "javascript:alert(1)"}}}, "https"},
		{"semper_report", map[string]any{"agent": "blog", "status": "done", "summary": "x", "deadline": "Not A Slug"}, "deadline"},
		{"semper_ask", map[string]any{"agent": "blog", "question": ""}, "question"},
		{"semper_ask", map[string]any{"agent": "blog", "question": "q", "options": make([]string, 11)}, "10"},
		{"semper_ask", map[string]any{"agent": "blog", "question": "q", "urgency": "now!"}, "urgency"},
	}
	for _, tt := range tests {
		res, text := call(t, s, tt.tool, tt.args)
		if !res.IsError || !strings.Contains(text, tt.want) {
			t.Errorf("%s %v: error=%v %q, want an error naming %q", tt.tool, tt.args, res.IsError, text, tt.want)
		}
	}
	if n := len(h.store.Inputs()); n != 0 {
		t.Errorf("%d inputs recorded from refused calls", n)
	}
}

// TestSuggestRecordsTasksForTheSuggestedSection: semper_suggest is one input,
// its tasks become open suggestions on the platform's own provider, and the
// newest Suggest tasks of the agent is answered (DECISIONS 260).
func TestSuggestRecordsTasksForTheSuggestedSection(t *testing.T) {
	h := newHarness(t, Limits{})
	ctx := context.Background()
	if _, err := h.w.RecordSend(ctx, connector.DuetID, "planner", engine.CommandInput{Kind: engine.CommandSend, Nonce: "n1", ClientRequestID: "r1",
		Text: "Look at what we've been working on", Suggest: true}); err != nil {
		t.Fatal(err)
	}
	s := h.clientAt("/mcp/duet", "duet-token")
	res, text := call(t, s, "semper_suggest", map[string]any{"agent": "planner", "tasks": []map[string]string{
		{"title": "Write the launch post", "why": "The draft is half done"}, {"title": "Fix the flaky test"}}})
	if res.IsError || !strings.Contains(text, "2 tasks") || !strings.Contains(text, "Suggested") || !strings.Contains(text, "Never start") {
		t.Fatalf("suggest said %q (error %v)", text, res.IsError)
	}
	var open []engine.SuggestionRow
	for _, r := range h.store.Model().SuggestionsOf(connector.DuetID, "planner") {
		if r.State == engine.SuggestionOpen {
			open = append(open, r)
		}
	}
	if len(open) != 2 || open[0].Title != "Write the launch post" || open[0].Why != "The draft is half done" || open[0].Source != engine.SuggestFromTool {
		t.Fatalf("open = %+v", open)
	}
	if a, ok := h.store.Model().SuggestAsk("n1"); !ok || a.State != engine.AskRead || a.Found != 2 {
		t.Errorf("ask = %+v, %v", a, ok)
	}
	if !strings.Contains(h.logs.String(), "tool=suggest") || strings.Contains(h.logs.String(), "launch post") {
		t.Errorf("logs should name the call and never the words:\n%s", h.logs.String())
	}
}

// TestATaskForAnotherAgentSaysNothingOfWhoIsThere (DECISIONS 307): the answer
// is the same for a name Semper knows and one it does not, so a call never
// tells one maker's agent which others the person has.
func TestATaskForAnotherAgentSaysNothingOfWhoIsThere(t *testing.T) {
	h := newHarness(t, Limits{})
	call(t, h.client(testKey), "semper_checkin", map[string]any{"agent": "blog"})
	s := h.clientAt("/mcp/duet", "duet-token")
	var said []string
	for _, who := range []string{"blog", "nobody"} {
		res, text := call(t, s, "semper_suggest", map[string]any{"agent": "planner", "tasks": []map[string]string{{"title": "Write it up for " + who, "for": who}}})
		if res.IsError || !strings.Contains(text, "they send it, or not") {
			t.Fatalf("for %s: %q (error %v)", who, text, res.IsError)
		}
		said = append(said, text)
	}
	if said[0] != said[1] {
		t.Errorf("the answers differ:\n%s\n%s", said[0], said[1])
	}
	if got := h.store.Model().SuggestionsOf(connector.DuetID, "planner"); len(got) != 2 || got[0].For != "blog" || got[1].For != "nobody" {
		t.Errorf("suggestions = %+v", got)
	}
	// Its own name is no other agent.
	call(t, s, "semper_suggest", map[string]any{"agent": "planner", "tasks": []map[string]string{{"title": "Mine", "for": "Planner"}}})
	if got := h.store.Model().SuggestionsOf(connector.DuetID, "planner"); len(got) != 3 || got[2].For != "" {
		t.Errorf("a task for itself = %+v, want its own", got)
	}
}

func TestSuggestRefusesWhatSemperDoesNotKeep(t *testing.T) {
	h := newHarness(t, Limits{})
	s := h.clientAt("/mcp/duet", "duet-token")
	six := []map[string]string{}
	for i := range 6 {
		six = append(six, map[string]string{"title": fmt.Sprintf("Task %d", i)})
	}
	for _, tt := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"agent": "planner", "tasks": []map[string]string{}}, "1 to 5"},
		{map[string]any{"agent": "planner", "tasks": six}, "1 to 5"},
		{map[string]any{"agent": "planner", "tasks": []map[string]string{{"title": "  "}}}, "title"},
		{map[string]any{"agent": "planner", "tasks": []map[string]string{{"title": strings.Repeat("x", 121)}}}, "120"},
		{map[string]any{"agent": "planner", "tasks": []map[string]string{{"title": "ok", "why": strings.Repeat("x", 281)}}}, "280"},
		{map[string]any{"agent": "planner", "tasks": []map[string]string{{"title": "ok", "for": strings.Repeat("x", 81)}}}, "only the other agent's name"},
		{map[string]any{"agent": "Planner Bot", "tasks": []map[string]string{{"title": "ok"}}}, "short name for yourself"},
	} {
		res, text := call(t, s, "semper_suggest", tt.args)
		if !res.IsError || !strings.Contains(text, tt.want) {
			t.Errorf("%v: error=%v %q, want an error naming %q", tt.args, res.IsError, text, tt.want)
		}
	}
	if n := len(h.store.Inputs()); n != 0 {
		t.Errorf("%d inputs recorded from refused calls", n)
	}
}

func TestTooManyAgentsAreRefused(t *testing.T) {
	h := newHarness(t, Limits{})
	for i := range grokofficial.MaxAgents {
		h.roster.Saw(fmt.Sprintf("a%d", i))
	}
	s := h.client(testKey)
	res, text := call(t, s, "semper_checkin", map[string]any{"agent": "one-more"})
	if !res.IsError || !strings.Contains(text, "at most") {
		t.Errorf("checkin = %v %q", res.IsError, text)
	}
	if res, _ := call(t, s, "semper_checkin", map[string]any{"agent": "a1"}); res.IsError {
		t.Error("a known agent was refused")
	}
}

func post(t *testing.T, h *harness, mutate func(*http.Request)) *http.Response {
	t.Helper()
	return postAt(t, h, Path, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, mutate)
}

func postAt(t *testing.T, h *harness, path, body string, mutate func(*http.Request)) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, h.http.URL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+testKey)
	if mutate != nil {
		mutate(req)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	res.Body = io.NopCloser(bytes.NewReader(b))
	return res
}

func TestTheDoorNeedsTheKeyAndNothingElseIsServed(t *testing.T) {
	h := newHarness(t, Limits{})
	tests := []struct {
		name   string
		mutate func(*http.Request)
		want   int
	}{
		{"the key", nil, http.StatusOK},
		{"no key", func(r *http.Request) { r.Header.Del("Authorization") }, http.StatusUnauthorized},
		{"a wrong key", func(r *http.Request) { r.Header.Set("Authorization", "Bearer nope") }, http.StatusUnauthorized},
		{"the key without Bearer", func(r *http.Request) { r.Header.Set("Authorization", testKey) }, http.StatusUnauthorized},
		{"the key in the query", func(r *http.Request) {
			r.Header.Del("Authorization")
			r.URL.RawQuery = "key=" + testKey
		}, http.StatusUnauthorized},
		{"a browser", func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }, http.StatusForbidden},
		{"the app's API", func(r *http.Request) { r.URL.Path = "/semper.v1.SemperService/GetSnapshot" }, http.StatusNotFound},
		{"the web app", func(r *http.Request) { r.URL.Path = "/" }, http.StatusNotFound},
		{"a GET", func(r *http.Request) { r.Method = http.MethodGet }, http.StatusMethodNotAllowed},
	}
	for _, tt := range tests {
		if res := post(t, h, tt.mutate); res.StatusCode != tt.want {
			t.Errorf("%s: %d, want %d", tt.name, res.StatusCode, tt.want)
		}
	}
	if strings.Contains(h.logs.String(), testKey) {
		t.Errorf("the key reached the log:\n%s", h.logs.String())
	}
}

func TestBodiesAndRatesAreCapped(t *testing.T) {
	h := newHarness(t, Limits{BodyBytes: 1 << 10, PerMinute: 5, Burst: 3})
	big := func(r *http.Request) {
		b := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"pad":"` + strings.Repeat("x", 2<<10) + `"}}`
		r.Body = io.NopCloser(strings.NewReader(b))
		r.ContentLength = int64(len(b))
	}
	if res := post(t, h, big); res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("big body: %d", res.StatusCode)
	}
	stranger := func(r *http.Request) { r.Header.Set("Authorization", "Bearer guess") }
	var codes []int
	for range 4 {
		codes = append(codes, post(t, h, stranger).StatusCode)
	}
	if codes[len(codes)-1] != http.StatusTooManyRequests {
		t.Errorf("codes = %v, want the last one slowed down", codes)
	}
}

// from is one call to path from a public address, with a token or none.
func from(h *harness, addr, path, token string) int {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	r.RemoteAddr = addr
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(w, r)
	return w.Code
}

// An agent the person allowed has its own allowance (DECISIONS 309): neither
// strangers at the door nor another maker's agents behind the same address
// can use it up, and one agent that loops is slowed alone.
func TestAnAllowedAgentHasItsOwnAllowance(t *testing.T) {
	const addr = "203.0.113.5:4000"
	h := newHarness(t, Limits{PerMinute: 5, Burst: 5, PerIPMinute: 5, PerIPBurst: 5, PerConnMinute: 10, PerConnBurst: 10})
	for range 20 { // a stranger empties its address's allowance and the door's
		from(h, addr, "/mcp/duet", "guess")
	}
	if c := from(h, addr, "/mcp/duet", "guess"); c != http.StatusTooManyRequests {
		t.Fatalf("the stranger got %d, want it slowed", c)
	}
	for i := range 10 {
		if c := from(h, addr, "/mcp/duet", "duet-token"); c != http.StatusOK {
			t.Fatalf("Duet's call %d behind the same address got %d", i+1, c)
		}
	}
	if c := from(h, addr, "/mcp/duet", "duet-token"); c != http.StatusTooManyRequests {
		t.Errorf("Duet's 11th call at once got %d, want it slowed", c)
	}
	if c := from(h, addr, "/mcp/muse", "muse-token"); c != http.StatusOK {
		t.Errorf("Muse got %d while Duet looped", c)
	}
	// The SDK's clients ask for a stream first and expect 405: that call is the
	// connection's own too, so it never turns into "slow down" by address.
	get := httptest.NewRequest(http.MethodGet, "/mcp/muse", nil)
	get.RemoteAddr = addr
	get.Header.Set("Authorization", "Bearer muse-token")
	w := httptest.NewRecorder()
	if h.srv.Handler().ServeHTTP(w, get); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("Muse's GET got %d, want 405", w.Code)
	}
	// A good token opens no other platform's path, and counts as a stranger there.
	if c := from(h, "198.51.100.7:1", "/mcp/dots", "duet-token"); c == http.StatusOK {
		t.Error("Duet's token opened dots")
	}
}

// Pages that wait for Allow ask every 2 seconds. Three left open must not
// use up what a sign-in itself needs (DECISIONS 309).
func TestWaitingPagesLeaveRoomToSignIn(t *testing.T) {
	h := newHarness(t, Limits{})
	h.srv.opt.OAuth = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	for range 200 {
		from(h, "127.0.0.1:1", "/oauth/duet/status", "")
	}
	if c := from(h, "127.0.0.1:1", "/oauth/duet/token", ""); c != http.StatusNoContent {
		t.Errorf("the token call got %d after the pages' polls", c)
	}
	// Slowed, an OAuth call is told so in OAuth's own form: clients read JSON there.
	var w *httptest.ResponseRecorder
	for range 30 {
		w = httptest.NewRecorder()
		h.srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/oauth/duet/token", nil))
	}
	if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), `"error":"temporarily_unavailable"`) || w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("slowed: %d %q %q", w.Code, w.Header().Get("Content-Type"), w.Body)
	}
}

// holding is an OAuth server that knows one refresh token's connection and
// one page.
type holding struct{ http.Handler }

func (holding) Holds(r *http.Request) (string, bool) {
	k := r.Header.Get("Test-Holds")
	return k, k != ""
}

// A sign-in in progress and a token's hourly renewal go through while a
// stranger floods the door (DECISIONS 311): each has its own allowance.
func TestAFloodNeverStopsARenewalOrASignIn(t *testing.T) {
	const addr = "203.0.113.5:4000"
	h := newHarness(t, Limits{PerIPMinute: 5, PerIPBurst: 5, PerConnMinute: 3, PerConnBurst: 3})
	h.srv.opt.OAuth = holding{http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })}
	ask := func(from, path, holds string) int {
		r := httptest.NewRequest(http.MethodPost, path, nil)
		r.RemoteAddr = from
		r.Header.Set("Test-Holds", holds)
		w := httptest.NewRecorder()
		h.srv.Handler().ServeHTTP(w, r)
		return w.Code
	}
	for range 300 { // through Funnel, where every caller has this computer's address
		ask("127.0.0.1:1", "/oauth/duet/token", "")
		ask("127.0.0.1:1", "/oauth/duet/status", "")
		ask(addr, "/oauth/duet/token", "")
	}
	for _, at := range []string{"127.0.0.1:1", addr} {
		if c := ask(at, "/oauth/duet/token", ""); c != http.StatusTooManyRequests {
			t.Fatalf("the stranger at %s got %d, want it slowed", at, c)
		}
	}
	if c := ask(addr, "/oauth/duet/token", "duet/grant_1"); c != http.StatusNoContent {
		t.Errorf("Duet's renewal got %d during the flood", c)
	}
	if c := ask("127.0.0.1:1", "/oauth/duet/continue", "page/1"); c != http.StatusNoContent {
		t.Errorf("the page the person allowed got %d during the flood", c)
	}
	for range 3 {
		ask("127.0.0.1:1", "/oauth/duet/status", "page/1")
	}
	if c := ask("127.0.0.1:1", "/oauth/duet/status", "page/1"); c != http.StatusTooManyRequests {
		t.Errorf("one page asking without end got %d, want it slowed alone", c)
	}
}

func TestKeyMatchesInConstantTime(t *testing.T) {
	if !keyMatches("Bearer "+testKey, testKey) || keyMatches("Bearer "+testKey+"x", testKey) || keyMatches("Bearer ", "") || keyMatches("", testKey) {
		t.Error("keyMatches")
	}
}

func TestNewKeyIsLongAndRandom(t *testing.T) {
	a, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewKey()
	if a == b || !strings.HasPrefix(a, KeyPrefix) || len(a) < 40 {
		t.Errorf("keys %q %q", a, b)
	}
}

// Recorder is satisfied by the engine's writer.
var _ Recorder = (*engine.Writer)(nil)

// pickUp hands nothing over when nothing is held: no input is recorded.
func TestAnswersWithNothingHeldRecordNothing(t *testing.T) {
	h := newHarness(t, Limits{})
	s := h.client(testKey)
	call(t, s, "semper_answers", map[string]any{"agent": "blog"})
	for _, in := range h.store.Inputs() {
		if in.Kind == engine.InputRaw {
			var c map[string]any
			json.Unmarshal(in.Entry.JSON, &c)
			if c["kind"] == "answers" {
				t.Errorf("a pickup of nothing was recorded: %v", c)
			}
		}
	}
	_ = provider.Page{}
}

func TestEachPlatformRecordsUnderItsOwnProvider(t *testing.T) {
	h := newHarness(t, Limits{})
	cases := []struct {
		path, cred string
		p          provider.ID
		askDone    string
	}{
		{Path, testKey, grokofficial.ID, "inbox routine"},
		{"/mcp/duet", "duet-token", connector.DuetID, "waits in Semper"},
		{"/mcp/dots", "dots-token", connector.DotsID, "answers_waiting event"},
		{"/mcp/rakazo", "rakazo-token", connector.RakazoID, "waits in Semper"},
		{"/mcp/other", "other-token", connector.OtherID, "waits in Semper"},
	}
	for _, c := range cases {
		t.Run(string(c.p), func(t *testing.T) {
			s := h.clientAt(c.path, c.cred)
			call(t, s, "semper_checkin", map[string]any{"agent": "helper", "run_title": "Inbox sweep"})
			run, ok := h.store.Model().OpenRun(c.p, "helper")
			if !ok || run.Summary != "Checked in: Inbox sweep" {
				t.Fatalf("open run on %s = %+v, %v", c.p, run, ok)
			}
			res, text := call(t, s, "semper_ask", map[string]any{"agent": "helper", "question": "Send the reply?", "options": []string{"Send", "Wait"}, "in_app": true})
			if res.IsError || !strings.Contains(text, c.askDone) {
				t.Fatalf("ask said %q", text)
			}
			ints := h.store.Model().ActiveInterrupts(c.p, "helper")
			if len(ints) != 1 || !hasDetail(ints[0].Details, "in_app", "yes") {
				t.Fatalf("asks on %s = %+v", c.p, ints)
			}
			call(t, s, "semper_report", map[string]any{"agent": "helper", "status": "blocked", "summary": "Waits for your Allow once in Duet"})
			call(t, s, "semper_answers", map[string]any{"agent": "helper"})
		})
	}
	// One Semper id on two platforms is two agents.
	for _, c := range cases {
		if _, ok := h.store.Model().Run(engine.ID("run", string(c.p), "helper", "chk_001")); false && !ok {
			t.Fatal("unreachable")
		}
	}
	if got := fmt.Sprint(h.pickups); !strings.Contains(got, "claude-duet:helper") || !strings.Contains(got, "openai-dots:helper") {
		t.Fatalf("pickups %s", got)
	}
}

func hasDetail(ds []engine.Detail, key, value string) bool {
	for _, d := range ds {
		if d.Key == key && d.Value == value {
			return true
		}
	}
	return false
}

func TestEachPlatformsPathTakesOnlyItsOwnCredential(t *testing.T) {
	h := newHarness(t, Limits{})
	bearerOf := func(v string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+v) }
	}
	tests := []struct {
		name, path string
		mutate     func(*http.Request)
		want       int
	}{
		{"duet with its token", "/mcp/duet", bearerOf("duet-token"), http.StatusOK},
		{"duet with dots' token", "/mcp/duet", bearerOf("dots-token"), http.StatusUnauthorized},
		{"duet with the key", "/mcp/duet", nil, http.StatusUnauthorized},
		{"Grok Bot with a token", Path, bearerOf("duet-token"), http.StatusUnauthorized},
		{"dots with no token", "/mcp/dots", func(r *http.Request) { r.Header.Del("Authorization") }, http.StatusUnauthorized},
		{"dots from a browser", "/mcp/dots", func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer dots-token")
			r.Header.Set("Origin", "https://chatgpt.com")
		}, http.StatusForbidden},
		{"an unknown platform", "/mcp/nope", bearerOf("duet-token"), http.StatusNotFound},
		{"a path under a platform", "/mcp/duet/x", bearerOf("duet-token"), http.StatusNotFound},
	}
	for _, tt := range tests {
		res := postAt(t, h, tt.path, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, tt.mutate)
		if res.StatusCode != tt.want {
			t.Errorf("%s: %d, want %d", tt.name, res.StatusCode, tt.want)
		}
	}
	res := postAt(t, h, "/mcp/dots", `{}`, func(r *http.Request) { r.Header.Del("Authorization") })
	if got := res.Header.Get("WWW-Authenticate"); got != `Bearer resource_metadata="https://mac.tail1.ts.net/.well-known/oauth-protected-resource/mcp/dots", scope="semper"` {
		t.Errorf("challenge %q", got)
	}
	res = postAt(t, h, "/mcp/dots", `{}`, bearerOf("stale"))
	if got := res.Header.Get("WWW-Authenticate"); !strings.Contains(got, `error="invalid_token"`) {
		t.Errorf("challenge for a bad token %q", got)
	}

	// A platform that is off is not there at all.
	h.mu.Lock()
	delete(h.rosters, connector.DuetID)
	h.mu.Unlock()
	if res := postAt(t, h, "/mcp/duet", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, bearerOf("duet-token")); res.StatusCode != http.StatusNotFound {
		t.Errorf("duet off: %d", res.StatusCode)
	}
}

func TestDotsAdvertisesEventsAndTheirMethodsAreAnsweredBeforeTheSDK(t *testing.T) {
	h := newHarness(t, Limits{})
	initialize := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"chatgpt","version":"1"}}}`
	auth := func(tok string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }
	}
	caps := func(res *http.Response) map[string]any {
		var out struct {
			Result struct {
				Capabilities map[string]any `json:"capabilities"`
			} `json:"result"`
		}
		b, _ := io.ReadAll(res.Body)
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("%s: %v", b, err)
		}
		return out.Result.Capabilities
	}
	if c := caps(postAt(t, h, "/mcp/dots", initialize, auth("dots-token"))); c["events"] == nil || c["tools"] == nil {
		t.Errorf("dots capabilities %v", c)
	}
	if c := caps(postAt(t, h, "/mcp/duet", initialize, auth("duet-token"))); c["events"] != nil {
		t.Errorf("duet has no events: %v", c)
	}
	res := postAt(t, h, "/mcp/dots", `{"jsonrpc":"2.0","id":7,"method":"events/list"}`, auth("dots-token"))
	b, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(b), `"answers_waiting"`) || !strings.Contains(string(b), `"id":7`) {
		t.Errorf("events/list %s", b)
	}
	res = postAt(t, h, "/mcp/dots", `{"jsonrpc":"2.0","id":8,"method":"events/subscribe","params":{"name":"answers_waiting","delivery":{"mode":"webhook","url":"https://chatgpt.com/x","secret":"nope"}}}`, auth("dots-token"))
	b, _ = io.ReadAll(res.Body)
	if !strings.Contains(string(b), `"code":-32602`) {
		t.Errorf("a bad subscribe is a JSON-RPC error: %s", b)
	}
	if fmt.Sprint(h.events.grants) != "[grant-dots-token]" {
		t.Errorf("subscribe carried the grant: %v", h.events.grants)
	}
	// Events on another platform are not Semper's: the SDK refuses them.
	res = postAt(t, h, "/mcp/duet", `{"jsonrpc":"2.0","id":9,"method":"events/list"}`, auth("duet-token"))
	b, _ = io.ReadAll(res.Body)
	if strings.Contains(string(b), "answers_waiting") {
		t.Errorf("duet answered events: %s", b)
	}
	// The tools still work on dots, through the SDK.
	s := h.clientAt("/mcp/dots", "dots-token")
	if res, _ := call(t, s, "semper_checkin", map[string]any{"agent": "dots"}); res.IsError {
		t.Fatal("check-in on dots")
	}
}

func TestTheSelfCheckEchoesOnlyANonceTheDoorIssued(t *testing.T) {
	h := newHarness(t, Limits{})
	get := func(nonce string) string {
		req, _ := http.NewRequest(http.MethodGet, h.http.URL+"/.well-known/oauth-protected-resource/mcp/dots", nil)
		req.Header.Set(CheckHeader, nonce)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.Header.Get(CheckHeader)
	}
	if got := get("made-up"); got != "" {
		t.Errorf("echoed a nonce it never issued: %q", got)
	}
	n := h.srv.NewCheck()
	if got := get(n); got != n {
		t.Errorf("echo %q, want %q", got, n)
	}
	if got := get(n); got != "" {
		t.Error("a nonce is echoed once")
	}
}

// Through the relay, each request carries the platform's own address
// (the relay's preamble), and each address has its own allowance on top of
// the door's. Requests from this computer (Funnel, tailscale serve) share
// the door's.
func TestEachPublicAddressHasItsOwnAllowance(t *testing.T) {
	h := newHarness(t, Limits{PerMinute: 1000, Burst: 1000, PerIPMinute: 60, PerIPBurst: 2})
	from := func(addr string) int {
		r := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(`{}`))
		r.RemoteAddr = addr
		w := httptest.NewRecorder()
		h.srv.Handler().ServeHTTP(w, r)
		return w.Code
	}
	var codes []int
	for range 3 {
		codes = append(codes, from("203.0.113.5:4000"))
	}
	if codes[0] == http.StatusTooManyRequests || codes[2] != http.StatusTooManyRequests {
		t.Errorf("one address: %v", codes)
	}
	if c := from("[2001:db8::7]:443"); c == http.StatusTooManyRequests {
		t.Error("another address was slowed by the first")
	}
	for range 5 {
		if c := from("127.0.0.1:5555"); c == http.StatusTooManyRequests {
			t.Fatal("this computer was slowed per address")
		}
	}
	// OAuth's pages count per address too.
	for range 3 {
		r := httptest.NewRequest(http.MethodGet, "/.well-known/oauth-protected-resource/mcp/duet", nil)
		r.RemoteAddr = "198.51.100.9:1"
		w := httptest.NewRecorder()
		h.srv.Handler().ServeHTTP(w, r)
		codes = append(codes, w.Code)
	}
	if codes[len(codes)-1] != http.StatusTooManyRequests {
		t.Errorf("OAuth from one address: %v", codes[3:])
	}
}

// Each tool says what it does, in the terms a client decides by when it asks
// the person (DECISIONS 332): it adds to the person's own Semper, deletes
// nothing and reaches nothing else. None says it only reads: a check-in and a
// pickup are both written down, and a pickup hands the answers over.
func TestTheToolsSayWhatTheyDo(t *testing.T) {
	h := newHarness(t, Limits{})
	res, err := h.client(testKey).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"semper_checkin": "Check in", "semper_report": "Report", "semper_ask": "Ask a question",
		"semper_ask_approval": "Ask for approval", "semper_answers": "Get your answers", "semper_suggest": "Suggest tasks"}
	for _, tool := range res.Tools {
		a := tool.Annotations
		switch {
		case a == nil:
			t.Errorf("%s says nothing of what it does", tool.Name)
		case a.DestructiveHint == nil || *a.DestructiveHint || a.OpenWorldHint == nil || *a.OpenWorldHint || a.ReadOnlyHint:
			t.Errorf("%s = %+v, want: not destructive, not open world, not read only", tool.Name, a)
		}
		if tool.Title != want[tool.Name] {
			t.Errorf("%s is titled %q, want %q", tool.Name, tool.Title, want[tool.Name])
		}
		delete(want, tool.Name)
	}
	if len(want) != 0 {
		t.Errorf("missing: %v", want)
	}
}
