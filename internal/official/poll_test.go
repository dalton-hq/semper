package official

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider/connector"
)

// rakazoAsks plays Rakazo's side of MCP Events (DECISIONS 337), from its
// public docs and source: a request of its own for each method, with the
// protocol of 2026-07-28 in the headers and in _meta. Never the real Rakazo.
func rakazoAsks(t *testing.T, h *harness, path, token, method string, params map[string]any) (map[string]any, *RPCError) {
	t.Helper()
	p := map[string]any{"_meta": map[string]any{
		"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
		"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "Rakazo", "version": "1.0.0"},
		"io.modelcontextprotocol/clientCapabilities": map[string]any{"extensions": map[string]any{EventsExtension: map[string]any{}}},
	}}
	for k, v := range params {
		p[k] = v
	}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": p})
	req, _ := http.NewRequest(http.MethodPost, h.http.URL+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", "2026-07-28")
	req.Header.Set("Mcp-Method", method)
	if name, ok := params["name"].(string); ok {
		req.Header.Set("Mcp-Name", name)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	var out struct {
		JSONRPC string         `json:"jsonrpc"`
		ID      int            `json:"id"`
		Result  map[string]any `json:"result"`
		Error   *RPCError      `json:"error"`
	}
	if err := json.Unmarshal(b, &out); err != nil || out.JSONRPC != "2.0" || out.ID != 1 {
		t.Fatalf("%s: %d %s", method, res.StatusCode, b)
	}
	return out.Result, out.Error
}

func pollFor(agent string, cursor any) map[string]any {
	return map[string]any{"name": EventAnswersWaiting, "arguments": map[string]any{"agent": agent}, "cursor": cursor, "maxEvents": 10, "maxAgeMs": 86_400_000}
}

// A Rakazo bot can watch Semper: it asks now and then whether something new
// waits for it, and runs only when it does. It hears that, never the words.
func TestARakazoBotWatchesForItsAnswers(t *testing.T) {
	h := newHarness(t, Limits{})
	ask := func(method string, params map[string]any) map[string]any {
		t.Helper()
		res, rerr := rakazoAsks(t, h, "/mcp/rakazo", "rakazo-token", method, params)
		if rerr != nil {
			t.Fatalf("%s: %v", method, rerr)
		}
		return res
	}
	caps, _ := ask("server/discover", nil)["capabilities"].(map[string]any)
	ext, _ := caps["extensions"].(map[string]any)
	if _, ok := ext[EventsExtension].(map[string]any); !ok || caps["tools"] == nil {
		t.Fatalf("capabilities = %v, want the events extension beside the tools", caps)
	}
	list := ask(MethodEventsList, nil)
	events, _ := list["events"].([]any)
	if list["resultType"] != "complete" || len(events) != 1 {
		t.Fatalf("events/list = %v", list)
	}
	ev, _ := events[0].(map[string]any)
	schema, _ := json.Marshal(ev["inputSchema"])
	if d, _ := ev["delivery"].([]any); ev["name"] != "answers_waiting" || len(d) != 1 || d[0] != "poll" || !strings.Contains(string(schema), `"required":["agent"]`) {
		t.Errorf("the event = %v", ev)
	}

	s := h.clientAt("/mcp/rakazo", "rakazo-token")
	call(t, s, "semper_checkin", map[string]any{"agent": "mailroom", "run_title": "Sort the mail"})
	h.hold(connector.RakazoID, "mailroom", "", "Before the watch began.")

	poll := func(cursor any) (string, []any) {
		t.Helper()
		res := ask(MethodEventsPoll, pollFor("mailroom", cursor))
		evs, ok := res["events"].([]any)
		next, _ := res["cursor"].(string)
		if more, isBool := res["hasMore"].(bool); !ok || res["resultType"] != "complete" || next == "" || !isBool || more || res["truncated"] == true {
			t.Fatalf("events/poll = %v", res)
		}
		return next, evs
	}
	// The first look only says where the watch begins.
	cursor, evs := poll(nil)
	if len(evs) != 0 {
		t.Fatalf("the first look gave %v", evs)
	}
	if next, evs := poll(cursor); len(evs) != 0 || next != cursor {
		t.Fatalf("nothing new gave %v, cursor %q then %q", evs, cursor, next)
	}
	// Two new messages are one event: one run picks both up.
	h.tick(time.Second)
	h.hold(connector.RakazoID, "mailroom", "", "Answer the venue: yes.")
	h.tick(time.Second)
	h.hold(connector.RakazoID, "mailroom", "", "And thank them.")
	next, evs := poll(cursor)
	if len(evs) != 1 || next == cursor {
		t.Fatalf("two new messages gave %v", evs)
	}
	got, _ := evs[0].(map[string]any)
	at, err := time.Parse(time.RFC3339, got["timestamp"].(string))
	if err != nil || !at.Equal(t0.Add(2*time.Second)) || got["name"] != "answers_waiting" || got["eventId"] == "" {
		t.Errorf("the event = %v, %v", got, err)
	}
	if data, _ := got["data"].(map[string]any); len(data) != 1 || data["agent"] != "mailroom" {
		t.Errorf("its data = %v, want the agent's name and nothing else", got["data"])
	}
	whole, _ := json.Marshal(evs)
	if strings.Contains(string(whole), "venue") || strings.Contains(next, "venue") {
		t.Errorf("the event carries your words: %s", whole)
	}
	// The same look again gives the same event, so a repeat starts nothing new.
	if _, again := poll(cursor); len(again) != 1 || again[0].(map[string]any)["eventId"] != got["eventId"] {
		t.Errorf("the same look gave %v", again)
	}
	if _, evs := poll(next); len(evs) != 0 {
		t.Errorf("an event given comes again: %v", evs)
	}
	// Looking hands nothing over and adds nothing to the agent's thread.
	if res, text := call(t, s, "semper_answers", map[string]any{"agent": "mailroom"}); res.IsError || !strings.Contains(text, "Answer the venue") || !strings.Contains(text, "thank them") {
		t.Errorf("the words after the looks: %q", text)
	}
	h.tick(time.Second)
	h.hold(connector.RakazoID, "mailroom", "", "One more.")
	call(t, s, "semper_answers", map[string]any{"agent": "mailroom"})
	if _, evs := poll(next); len(evs) != 0 {
		t.Errorf("words it has already are still an event: %v", evs)
	}
	if strings.Contains(h.logs.String(), "rakazo-token") {
		t.Error("the log keeps a token")
	}
}

// Words you write in one of the bot's chats reach a run its watch started,
// which knows no chat id: semper_answers names the chat, as the message the
// setup gives the bot tells it to expect.
func TestARunAWatchStartedFindsTheChatYouWroteIn(t *testing.T) {
	h := newHarness(t, Limits{})
	s := h.clientAt("/mcp/rakazo", "rakazo-token")
	res, _ := call(t, s, "semper_checkin", map[string]any{"agent": "mailroom", "run_title": "Lisbon trip"})
	chat := chatIDOf(t, res)
	first, _ := rakazoAsks(t, h, "/mcp/rakazo", "rakazo-token", MethodEventsPoll, pollFor("mailroom", nil))
	h.tick(time.Second)
	h.hold(connector.RakazoID, "mailroom", chat, "Book the early flight.")
	if res, rerr := rakazoAsks(t, h, "/mcp/rakazo", "rakazo-token", MethodEventsPoll, pollFor("mailroom", first["cursor"])); rerr != nil || len(res["events"].([]any)) != 1 {
		t.Fatalf("words in a chat gave %v %v", res, rerr)
	}
	_, text := call(t, s, "semper_answers", map[string]any{"agent": "mailroom"})
	if strings.Contains(text, "early flight") || !strings.Contains(text, chat) {
		t.Fatalf("a run with no chat hears %q, want the chat's id and not its words", text)
	}
	if _, text = call(t, s, "semper_answers", map[string]any{"agent": "mailroom", "chat": chat}); !strings.Contains(text, "early flight") {
		t.Errorf("the chat's words: %q", text)
	}
}

func TestAWatchSaysWhatItCannotDo(t *testing.T) {
	h := newHarness(t, Limits{})
	h.connections(connector.Rakazo, map[string]string{"tok-home": "home", "tok-work": "work"})
	call(t, h.clientAt("/mcp/rakazo", "tok-home"), "semper_checkin", map[string]any{"agent": "mailroom"})
	h.hold(connector.RakazoID, "mailroom", "", "Hello.")
	inputs := len(h.store.Inputs())
	for name, c := range map[string]struct {
		params map[string]any
		want   string
	}{
		"another event":         {map[string]any{"name": "mail", "arguments": map[string]any{"agent": "mailroom"}}, "one event"},
		"no agent":              {map[string]any{"name": EventAnswersWaiting}, "short name"},
		"a name it cannot keep": {pollFor("Mail Room!", nil), "short name"},
		"a cursor of its own":   {pollFor("mailroom", "yesterday"), "cursor"},
		"no shape":              {map[string]any{"name": EventAnswersWaiting, "arguments": "mailroom"}, "shape"},
	} {
		if _, rerr := rakazoAsks(t, h, "/mcp/rakazo", "tok-home", MethodEventsPoll, c.params); rerr == nil || rerr.Code != CodeInvalidParams || !strings.Contains(rerr.Message, c.want) {
			t.Errorf("%s: %+v, want %q", name, rerr, c.want)
		}
	}
	// Another Rakazo does not hear whether something waits for this one's bot.
	if _, rerr := rakazoAsks(t, h, "/mcp/rakazo", "tok-work", MethodEventsPoll, pollFor("mailroom", nil)); rerr == nil || rerr.Code != CodeInvalidParams || !strings.Contains(rerr.Message, "Another connection") {
		t.Errorf("another connection's bot: %+v", rerr)
	}
	// A name nobody checked in under: nothing waits, and it adds no agent.
	if res, rerr := rakazoAsks(t, h, "/mcp/rakazo", "tok-home", MethodEventsPoll, pollFor("nobody", nil)); rerr != nil || len(res["events"].([]any)) != 0 {
		t.Errorf("an unknown name: %v %v", res, rerr)
	}
	if n := len(h.store.Inputs()) - inputs; n != 0 {
		t.Errorf("looking wrote %d inputs", n)
	}
	// Only a platform that watches has the method, and nobody subscribes there.
	if _, rerr := rakazoAsks(t, h, "/mcp/rakazo", "tok-home", MethodEventsSubscribe, map[string]any{"name": EventAnswersWaiting}); rerr == nil || rerr.Code != CodeMethodNotFound {
		t.Errorf("subscribe: %+v", rerr)
	}
}

// Words older than what Rakazo asks for are said to be missed, so its watch
// still runs the bot, and Semper never says they are new.
func TestAWatchThatWasAwayTooLongHearsThatItMissedSome(t *testing.T) {
	h := newHarness(t, Limits{})
	p := pollFor("mailroom", nil)
	first, _ := rakazoAsks(t, h, "/mcp/rakazo", "rakazo-token", MethodEventsPoll, p)
	h.tick(time.Second)
	h.hold(connector.RakazoID, "mailroom", "", "Hello.")
	h.tick(48 * time.Hour)
	p["cursor"] = first["cursor"]
	res, rerr := rakazoAsks(t, h, "/mcp/rakazo", "rakazo-token", MethodEventsPoll, p)
	if rerr != nil || res["truncated"] != true || len(res["events"].([]any)) != 0 || res["cursor"] == first["cursor"] {
		t.Errorf("%v %v, want truncated and no event", res, rerr)
	}
}

// The other platforms' answers are what they were.
func TestOnlyRakazoWatches(t *testing.T) {
	h := newHarness(t, Limits{})
	for path, token := range map[string]string{"/mcp/duet": "duet-token", "/mcp/muse": "muse-token", "/mcp/other": "other-token", "/mcp/dots": "dots-token"} {
		res, rerr := rakazoAsks(t, h, path, token, "server/discover", nil)
		if rerr != nil {
			t.Fatalf("%s: %v", path, rerr)
		}
		if b, _ := json.Marshal(res["capabilities"]); strings.Contains(string(b), EventsExtension) {
			t.Errorf("%s says it can be watched: %s", path, b)
		}
	}
	if id := eventID(connector.RakazoID, "mailroom", "e1"); !regexp.MustCompile(`^evt_[0-9a-f]{24}$`).MatchString(id) || id == eventID(connector.RakazoID, "mailroom", "e2") {
		t.Errorf("event id %q", id)
	}
}
