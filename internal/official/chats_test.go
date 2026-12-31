package official

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/provider/grokofficial"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
)

// storeChats answers Chats from a test's store.
type storeChats struct{ s *engine.MemStore }

func (c storeChats) Chat(_ context.Context, p provider.ID, agent, id string) (engine.ChatRow, bool, error) {
	row, ok := c.s.Model().Chat(p, agent, id)
	return row, ok, nil
}

func (c storeChats) Job(_ context.Context, p provider.ID, agent, name string) (engine.ChatRow, bool, error) {
	for _, call := range callsOf(c.s, p, agent) {
		if row, ok := c.s.Model().Chat(p, agent, call.Chat); ok && row.Kind == engine.ChatKindJob && strings.EqualFold(row.Title, name) {
			return row, true, nil
		}
	}
	return engine.ChatRow{}, false, nil
}

func (c storeChats) Waiting(_ context.Context, p provider.ID, agent string) (out []engine.Waiting, _ error) {
	m := c.s.Model()
	for _, held := range m.HeldMessages(p, agent) {
		run, _ := m.Run(held.RunID)
		i := slices.IndexFunc(out, func(w engine.Waiting) bool { return w.ChatID == run.ChatID })
		if i < 0 {
			row, _ := m.Chat(p, agent, run.ChatID)
			out, i = append(out, engine.Waiting{ChatID: run.ChatID, Title: row.Title}), len(out)
		}
		out[i].N++
	}
	return out, nil
}

func (c storeChats) Newest(_ context.Context, p provider.ID, agent string) (string, time.Time, bool, error) {
	held := c.s.Model().HeldMessages(p, agent)
	if len(held) == 0 {
		return "", time.Time{}, false, nil
	}
	last := held[len(held)-1]
	return last.EntryID, last.At, true, nil
}

// callsOf are an agent's calls as recorded, oldest first.
func callsOf(s *engine.MemStore, p provider.ID, agent string) (out []normalize.Call) {
	for _, in := range s.Inputs() {
		if in.Provider != p || in.BotID != agent {
			continue
		}
		var c normalize.Call
		if in.Entry != nil && json.Unmarshal(in.Entry.JSON, &c) == nil && c.Kind != "" {
			out = append(out, c)
		}
	}
	return out
}

// hold is the person sending words in a chat, "" for none, as Semper holds
// them for the agent.
func (h *harness) hold(p provider.ID, agent, chat, text string) {
	h.t.Helper()
	ctx, nonce := context.Background(), "n-"+text
	row, err := h.w.RecordSend(ctx, p, agent, engine.CommandInput{Kind: engine.CommandSend, Nonce: nonce, ClientRequestID: "r-" + nonce, ChatID: chat, Text: text})
	if err != nil {
		h.t.Fatal(err)
	}
	row.State = engine.OutboxDone
	if err := h.w.UpdateOutbox(ctx, row, engine.SendHeld); err != nil {
		h.t.Fatal(err)
	}
}

func chatIDOf(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	b, _ := json.Marshal(res.StructuredContent)
	var out struct {
		Chat string `json:"chat"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out.Chat
}

func TestACheckInStartsAChat(t *testing.T) {
	h := newHarness(t, Limits{})
	s := h.clientAt("/mcp/duet", "duet-token")
	res, text := call(t, s, "semper_checkin", map[string]any{"agent": "blog", "run_title": "Launch plan", "asked": "Write the launch plan.\nKeep it short."})
	id := chatIDOf(t, res)
	if id != "chat1" || !strings.Contains(text, "This conversation is chat chat1: give chat chat1 in every Semper call from here") {
		t.Fatalf("check-in = %q %q", id, text)
	}
	m := h.store.Model()
	c, ok := m.Chat(connector.DuetID, "blog", id)
	if !ok || c.Title != "Launch plan" || c.Kind != engine.ChatKindChat || !c.Writable {
		t.Errorf("chat = %+v, %v", c, ok)
	}
	run, _ := m.OpenRun(connector.DuetID, "blog")
	if msg, _ := m.Message(connector.DuetID, "blog", run.FirstEntryID); run.ChatID != id || msg.Asked != "Write the launch plan.\nKeep it short." {
		t.Errorf("run = %+v, asked %q", run, msg.Asked)
	}

	// The report names the chat, so it ends that chat's run and no other's.
	call(t, s, "semper_checkin", map[string]any{"agent": "blog", "run_title": "Inbox cleanup"})
	_, text = call(t, s, "semper_report", map[string]any{"agent": "blog", "chat": id, "status": "done", "summary": "Plan written.", "details": "I read the notes.\n\nThen I wrote it."})
	if text != "Reported. The person sees this in Semper." {
		t.Errorf("report said %q", text)
	}
	m = h.store.Model()
	if got, _ := m.Run(run.ID); got.State != engine.RunSucceeded || got.Summary != "Plan written." {
		t.Errorf("the plan's run = %+v", got)
	}
	if open := m.OpenRuns(connector.DuetID, "blog"); len(open) != 1 || open[0].ChatID != "chat2" {
		t.Errorf("open runs = %+v, want the cleanup's", open)
	}

	// The next check-in in the conversation goes on in its chat.
	res, text = call(t, s, "semper_checkin", map[string]any{"agent": "blog", "chat": " CHAT1 ", "run_title": "Fix a typo"})
	if chatIDOf(t, res) != id || text != "Checked in as blog. This is chat chat1 again. Nothing waits for you. Call semper_report when this run ends." {
		t.Errorf("second check-in = %q", text)
	}
	if c, _ := h.store.Model().Chat(connector.DuetID, "blog", id); c.Title != "Launch plan" {
		t.Errorf("the chat is now %q", c.Title)
	}
}

func TestAChatWithNoTitleTakesWhatWasAsked(t *testing.T) {
	h := newHarness(t, Limits{})
	s := h.clientAt("/mcp/duet", "duet-token")
	call(t, s, "semper_checkin", map[string]any{"agent": "blog", "asked": "Write the launch plan.\nKeep it short."})
	if c, _ := h.store.Model().Chat(connector.DuetID, "blog", "chat1"); c.Title != "Write the launch plan." {
		t.Errorf("title = %q", c.Title)
	}
}

func TestAJobKeepsItsChat(t *testing.T) {
	h := newHarness(t, Limits{})
	s := h.clientAt("/mcp/duet", "duet-token")
	res, text := call(t, s, "semper_checkin", map[string]any{"agent": "blog", "job": "Daily post", "run_title": "Monday's post"})
	if chatIDOf(t, res) != "chat1" || !strings.Contains(text, "Daily post is chat chat1") || !strings.Contains(text, `job "Daily post" each time it runs`) {
		t.Errorf("first run = %q", text)
	}
	call(t, s, "semper_report", map[string]any{"agent": "blog", "chat": "chat1", "status": "done", "summary": "Posted."})
	res, text = call(t, s, "semper_checkin", map[string]any{"agent": "blog", "job": " daily  post ", "run_title": "Tuesday's post"})
	if chatIDOf(t, res) != "chat1" || !strings.Contains(text, "daily post is chat chat1") {
		t.Errorf("second run = %q", text)
	}
	if c, _ := h.store.Model().Chat(connector.DuetID, "blog", "chat1"); c.Kind != engine.ChatKindJob || c.Title != "Daily post" {
		t.Errorf("chat = %+v", c)
	}
}

// Semper never guesses which chat a call is from, and refuses none.
func TestACallWithoutItsChatIsKeptAndSaysSo(t *testing.T) {
	h := newHarness(t, Limits{})
	s := h.clientAt("/mcp/muse", "muse-token")
	call(t, s, "semper_checkin", map[string]any{"agent": "scout", "run_title": "Find venues"})
	for tool, args := range map[string]map[string]any{
		"semper_report":       {"status": "done", "summary": "Found three."},
		"semper_ask":          {"question": "Which one?"},
		"semper_ask_approval": {"action": "Book it"},
		"semper_suggest":      {"tasks": []map[string]string{{"title": "Book it"}}},
	} {
		args["agent"] = "scout"
		res, text := call(t, s, tool, args)
		if res.IsError || !strings.Contains(text, "This call named no chat, so Semper keeps it under Other") {
			t.Errorf("%s with no chat = %v %q", tool, res.IsError, text)
		}
		args["chat"] = "zzzzzz"
		res, text = call(t, s, tool, args)
		if res.IsError || !strings.Contains(text, `Semper knows no chat "zzzzzz" of yours`) {
			t.Errorf("%s with a wrong chat = %v %q", tool, res.IsError, text)
		}
	}
	m := h.store.Model()
	if run, _ := m.OpenRun(connector.MuseID, "scout"); run.State == "" {
		t.Error("nothing is open")
	}
	for _, c := range callsOf(h.store, connector.MuseID, "scout")[1:] {
		if c.Chat != "" {
			t.Errorf("%s went to chat %q", c.Kind, c.Chat)
		}
	}
	// A check-in with an id Semper does not know starts a chat, and says so.
	res, text := call(t, s, "semper_checkin", map[string]any{"agent": "scout", "chat": "zzzzzz", "run_title": "Go on"})
	if chatIDOf(t, res) != "chat2" || !strings.Contains(text, `knows no chat "zzzzzz" of yours, so it made one`) {
		t.Errorf("check-in with a wrong chat = %q", text)
	}
	// Another agent's chat is not this one's.
	res, text = call(t, s, "semper_checkin", map[string]any{"agent": "other", "chat": "chat1"})
	if chatIDOf(t, res) != "chat3" || strings.Contains(text, "Find venues") {
		t.Errorf("another agent's chat = %q", text)
	}
}

func TestAnAnswerGoesToTheChatThatAsked(t *testing.T) {
	h := newHarness(t, Limits{})
	s := h.clientAt("/mcp/duet", "duet-token")
	call(t, s, "semper_checkin", map[string]any{"agent": "blog", "run_title": "Launch plan"})
	call(t, s, "semper_ask", map[string]any{"agent": "blog", "chat": "chat1", "question": "Publish it?", "options": []string{"Yes", "No"}})
	h.hold(connector.DuetID, "blog", "chat1", "Make it shorter.")

	// Another conversation hears that something waits elsewhere, and gets nothing.
	_, text := call(t, s, "semper_checkin", map[string]any{"agent": "blog", "run_title": "Check Semper"})
	if !strings.Contains(text, "1 answer or message waits in another chat of yours: chat1 (Launch plan)") || strings.Contains(text, "waits for you: call") {
		t.Errorf("the other conversation's check-in = %q", text)
	}
	res, text := call(t, s, "semper_answers", map[string]any{"agent": "blog", "chat": "chat2"})
	if !strings.HasPrefix(text, "Nothing waits for you here.") || !strings.Contains(text, "chat1 (Launch plan)") {
		t.Errorf("the other conversation's answers = %q", text)
	}
	b, _ := json.Marshal(res.StructuredContent)
	if want := `"elsewhere":[{"chat":"chat1","title":"Launch plan","waiting":1}]`; !strings.Contains(string(b), want) {
		t.Errorf("as data = %s, want %s", b, want)
	}

	_, text = call(t, s, "semper_answers", map[string]any{"agent": "blog", "chat": "chat1"})
	if !strings.Contains(text, "Make it shorter.") || strings.Contains(text, "another chat") {
		t.Errorf("its own chat's answers = %q", text)
	}
	if _, text = call(t, s, "semper_answers", map[string]any{"agent": "blog", "chat": "chat1"}); text != "Nothing waits for you." {
		t.Errorf("handed twice: %q", text)
	}
}

// Words for no chat in particular go to the chat that takes them.
func TestNewWorkGoesToTheChatThatTakesIt(t *testing.T) {
	h := newHarness(t, Limits{})
	h.rosters[connector.DuetID].Saw("blog")
	h.hold(connector.DuetID, "blog", "", "Write about the launch.")
	s := h.clientAt("/mcp/duet", "duet-token")
	_, text := call(t, s, "semper_checkin", map[string]any{"agent": "blog", "run_title": "New work"})
	if !strings.Contains(text, "1 answer or message waits for you") {
		t.Errorf("check-in = %q", text)
	}
	_, text = call(t, s, "semper_answers", map[string]any{"agent": "blog", "chat": "chat1"})
	if !strings.Contains(text, "Write about the launch.") {
		t.Errorf("answers = %q", text)
	}
	for _, run := range h.store.Model().OpenRuns(connector.DuetID, "blog") {
		if run.ChatID != "chat1" {
			t.Errorf("open run in chat %q: %+v", run.ChatID, run)
		}
	}
}

// Grok Bot's official mode has one inbox for each agent: no chats, and a
// report of one line. Only an approval has details: the person decides by them.
func TestGrokBotHasNoChats(t *testing.T) {
	h := newHarness(t, Limits{})
	for name, tool := range listTools(t, h.client(testKey)) {
		b, _ := json.Marshal(tool.InputSchema)
		for _, arg := range []string{`"chat"`, `"job"`, `"asked"`, `"details"`} {
			if want := name == "semper_ask_approval" && arg == `"details"`; strings.Contains(string(b), arg) != want {
				t.Errorf("%s on Grok Bot takes %s: %v, want %v: %s", name, arg, !want, want, b)
			}
		}
	}
	for name, tool := range listTools(t, h.clientAt("/mcp/duet", "duet-token")) {
		if b, _ := json.Marshal(tool.InputSchema); !strings.Contains(string(b), `"chat"`) {
			t.Errorf("%s on Claude Duet takes no chat: %s", name, b)
		}
	}
}

type brokenCount struct{ Chats }

func (brokenCount) Waiting(context.Context, provider.ID, string) ([]engine.Waiting, error) {
	return nil, errors.New("disk gone")
}

func TestCheckInAsksForPickupWhenTheCountFails(t *testing.T) {
	h := newHarness(t, Limits{})
	h.srv.opt.Chats = brokenCount{h.srv.opt.Chats}
	h.roster.Saw("blog")
	h.hold(grokofficial.ID, "blog", "", "Use the short title.")
	s := h.client(testKey)
	args := map[string]any{"agent": "blog"}
	res, text := call(t, s, "semper_checkin", args)
	if res.IsError || strings.Contains(text, "Nothing waits") || strings.Contains(text, "disk") || !strings.Contains(text, "semper_answers") {
		t.Errorf("check-in = %v %q", res.IsError, text)
	}
	// The count is only a hint. The writer can still hand over the message.
	res, text = call(t, s, "semper_answers", args)
	if res.IsError || !strings.Contains(text, "Use the short title.") {
		t.Fatalf("pickup = %v %q", res.IsError, text)
	}
	if _, text := call(t, s, "semper_answers", args); text != "Nothing waits for you." {
		t.Errorf("second pickup = %q", text)
	}
}

func TestEmptyPickupOnlySpeaksForThisChatWhenTheCountFails(t *testing.T) {
	h := newHarness(t, Limits{})
	h.srv.opt.Chats = brokenCount{h.srv.opt.Chats}
	s := h.clientAt("/mcp/duet", "duet-token")
	call(t, s, "semper_checkin", map[string]any{"agent": "blog"})
	h.hold(connector.DuetID, "blog", "chat1", "Use the short title.")
	res, _ := call(t, s, "semper_checkin", map[string]any{"agent": "blog"})
	_, text := call(t, s, "semper_answers", map[string]any{"agent": "blog", "chat": chatIDOf(t, res)})
	if text != "Nothing waits for you here." {
		t.Errorf("pickup in another chat = %q", text)
	}
}

// brokenChats cannot be read.
type brokenChats struct{ noChats }

func (brokenChats) Chat(context.Context, provider.ID, string, string) (engine.ChatRow, bool, error) {
	return engine.ChatRow{}, false, errors.New("disk gone")
}

func TestAChatThatCannotBeReadIsRefusedInWords(t *testing.T) {
	h := newHarness(t, Limits{})
	h.srv.opt.Chats = brokenChats{}
	s := h.clientAt("/mcp/duet", "duet-token")
	for tool, args := range map[string]map[string]any{
		"semper_checkin": {"agent": "blog"},
		"semper_report":  {"agent": "blog", "chat": "abcdef", "status": "done", "summary": "x"},
	} {
		res, text := call(t, s, tool, args)
		if !res.IsError || !strings.Contains(text, "Try once more in a minute") || strings.Contains(text, "disk") {
			t.Errorf("%s = %v %q", tool, res.IsError, text)
		}
	}
	if n := len(h.store.Inputs()); n != 0 {
		t.Errorf("%d inputs recorded", n)
	}
}

func TestChatIDs(t *testing.T) {
	seen := map[string]bool{}
	for range 200 {
		id := newChatID()
		if len(id) != chatIDLen || !normalize.ChatID(id) || strings.ContainsAny(id, "l1o0") {
			t.Fatalf("id = %q", id)
		}
		seen[id] = true
	}
	if len(seen) < 199 {
		t.Errorf("only %d different ids in 200", len(seen))
	}
}
