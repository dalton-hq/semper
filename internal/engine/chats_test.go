package engine

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// chatsOf are an agent's chats by id.
func chatsOf(s *sim, p provider.ID) map[string]ChatRow {
	out := map[string]ChatRow{}
	for _, c := range s.m.chats {
		if c.Provider == p && c.BotID == bot {
			out[c.ChatID] = c
		}
	}
	return out
}

// runIn are the runs of one chat, oldest first.
func runIn(s *sim, p provider.ID, chat string) (out []RunRow) {
	for _, r := range runsOf(s, p) {
		if r.ChatID == chat {
			out = append(out, r)
		}
	}
	return out
}

func sec(n int) time.Time { return t0.Add(time.Duration(n) * time.Second) }

func inChat(id string) func(*CommandInput) { return func(c *CommandInput) { c.ChatID = id } }

func checkin(id, chat, title string) map[string]any {
	c := map[string]any{"kind": "checkin", "id": id, "run_title": title}
	if chat != "" {
		c["chat"], c["chat_title"] = chat, title
	}
	return c
}

// A job's failure waits for that job to work again: another job's success
// says nothing about it (DECISIONS 353). A conversation's goes as before.
func TestAnotherJobDoesNotClearAFailure(t *testing.T) {
	s := newSim(t)
	run := func(n int, chat, status string, job bool) {
		c := checkin("c"+strconv.Itoa(n), chat, chat)
		c["job"] = job
		s.call2(duetID, sec(n*10), c)
		s.call2(duetID, sec(n*10+1), map[string]any{"kind": "report", "id": "r" + strconv.Itoa(n), "chat": chat, "status": status, "summary": status})
	}
	open := func() (n int) {
		for _, in := range s.interrupts(KindFailedRun) {
			if in.State != IntResolved {
				n++
			}
		}
		return n
	}
	run(1, "backup", "failed", true)
	run(2, "clean", "done", true)
	if open() != 1 {
		t.Errorf("the backup's failure was cleared by the clean-up")
	}
	run(3, "backup", "done", true)
	if open() != 0 {
		t.Errorf("the backup works again, and its failure still waits")
	}
	run(4, "talk", "failed", false)
	run(5, "clean", "done", true)
	if open() != 0 {
		t.Errorf("a conversation's failure outlived the next good run")
	}
}

// Two conversations with one agent work at the same time, and each report
// ends its own (DECISIONS 334).
func TestTwoChatsOfOneAgentStayApart(t *testing.T) {
	s := newSim(t)
	s.call2(duetID, sec(0), checkin("c1", "aaaa", "Launch plan"))
	s.call2(duetID, sec(10), checkin("c2", "bbbb", "Inbox cleanup"))
	s.call2(duetID, sec(20), map[string]any{"kind": "report", "id": "r1", "chat": "aaaa", "status": "done", "summary": "Plan written."})

	a, b := runIn(s, duetID, "aaaa"), runIn(s, duetID, "bbbb")
	if len(a) != 1 || a[0].State != RunSucceeded || a[0].Summary != "Plan written." || a[0].MessageCount != 2 {
		t.Errorf("the plan's runs = %+v", a)
	}
	if len(b) != 1 || b[0].State != RunRunning || b[0].MessageCount != 1 {
		t.Errorf("the cleanup's runs = %+v, want one still working", b)
	}
	got := chatsOf(s, duetID)
	if c := got["aaaa"]; c.Title != "Launch plan" || c.Kind != ChatKindChat || !c.Writable || !c.OpenedAt.Equal(sec(0)) || !c.LastActivityAt.Equal(sec(20)) {
		t.Errorf("chat a = %+v", c)
	}
	if row, _ := s.m.Bot(duetID, bot); row.Health != HealthWorking || row.OpenRunID != b[0].ID {
		t.Errorf("agent = %s, open run %q; want working on the cleanup", row.Health, row.OpenRunID)
	}
}

// A chat keeps the words it started with: a later run's title is the run's.
func TestAChatKeepsItsTitle(t *testing.T) {
	s := newSim(t)
	s.call2(duetID, sec(0), checkin("c1", "aaaa", "Launch plan"))
	s.call2(duetID, sec(5), map[string]any{"kind": "report", "id": "r1", "chat": "aaaa", "status": "done", "summary": "Done."})
	s.call2(duetID, sec(60), map[string]any{"kind": "checkin", "id": "c2", "chat": "aaaa", "run_title": "Pick up the answer"})
	if c := chatsOf(s, duetID); len(c) != 1 || c["aaaa"].Title != "Launch plan" {
		t.Errorf("chats = %+v", c)
	}
	if r := runIn(s, duetID, "aaaa"); len(r) != 2 {
		t.Errorf("runs = %+v, want two in one chat", r)
	}
}

// A job's runs are all in its one chat.
func TestAJobIsOneChat(t *testing.T) {
	s := newSim(t)
	for i := range 3 {
		at := t0.Add(time.Duration(i) * 24 * time.Hour)
		c := checkin("c"+string(rune('1'+i)), "jjjj", "Daily post")
		c["job"] = true
		s.call2(duetID, at, c)
		s.call2(duetID, at.Add(time.Minute), map[string]any{"kind": "report", "id": "r" + string(rune('1'+i)), "chat": "jjjj", "status": "done", "summary": "Posted."})
	}
	if c := chatsOf(s, duetID); len(c) != 1 || c["jjjj"].Kind != ChatKindJob {
		t.Errorf("chats = %+v", c)
	}
	if r := runIn(s, duetID, "jjjj"); len(r) != 3 {
		t.Errorf("%d runs, want 3", len(r))
	}
}

// A call that names no chat is kept, in none: Semper does not guess.
func TestACallWithNoChatIsInNone(t *testing.T) {
	s := newSim(t)
	s.call2(duetID, sec(0), checkin("c1", "aaaa", "Launch plan"))
	s.call2(duetID, sec(10), map[string]any{"kind": "report", "id": "r1", "status": "done", "summary": "Something."})
	if a := runIn(s, duetID, "aaaa"); len(a) != 1 || a[0].State != RunRunning {
		t.Errorf("the plan = %+v, want it untouched", a)
	}
	if none := runIn(s, duetID, ""); len(none) != 1 || none[0].State != RunSucceeded {
		t.Errorf("in no chat = %+v", none)
	}
}

// An answer belongs to the chat that asked, whoever checks in meanwhile.
func TestAnAnswerWaitsInTheChatThatAsked(t *testing.T) {
	s := newSim(t)
	s.call2(duetID, sec(0), checkin("c1", "aaaa", "Launch plan"))
	s.call2(duetID, sec(10), map[string]any{"kind": "ask", "id": "q1", "chat": "aaaa", "question": "Publish it?", "options": []any{"Yes", "No"}})
	ask := s.interrupts(KindApproval)[0]
	s.feed(Input{At: sec(20), Kind: InputCommand, Provider: duetID, BotID: bot, Command: &CommandInput{Kind: CommandAnswer,
		Nonce: "n1", InterruptID: ask.ID, EntryID: "q1", AskKind: "choice", Action: "choose", Values: []string{"Yes"}}})
	s.feed(Input{At: sec(21), Kind: InputOutbox, Provider: duetID, BotID: bot, Outbox: &OutboxInput{Kind: CommandAnswer,
		Nonce: "n1", Result: SendAccepted, InterruptID: ask.ID, Action: "choose", Settles: true, Note: NoteHeld, Text: "Yes"}})
	s.call2(duetID, sec(30), checkin("c2", "bbbb", "Inbox cleanup"))

	if got := HeldFor(s.m, duetID, bot, Taker{Chat: "bbbb"}); len(got) != 0 {
		t.Errorf("the other chat gets %+v, want nothing", got)
	}
	got := HeldFor(s.m, duetID, bot, Taker{Chat: "aaaa"})
	if len(got) != 1 || got[0].Text != "Yes" {
		t.Fatalf("the asking chat gets %+v, want the answer", got)
	}
	pick := map[string]any{"kind": "answers", "id": "a1", "chat": "aaaa", "delivered": []any{got[0].EntryID}}
	s.call2(duetID, sec(40), pick)
	if a := runIn(s, duetID, "aaaa"); len(a) != 1 || a[0].State != RunRunning {
		t.Errorf("the plan after the pickup = %+v, want it to go on", a)
	}
	if b := runIn(s, duetID, "bbbb"); len(b) != 1 || b[0].MessageCount != 1 {
		t.Errorf("the cleanup = %+v, want it untouched", b)
	}
}

// A message for one chat waits there; one for no chat goes to the next that
// checks in, with the run it opened.
func TestWhoTakesAMessage(t *testing.T) {
	held := func(s *sim, at int, nonce string, extra ...func(*CommandInput)) {
		s.sendTo(duetID, bot, sec(at), nonce, "Message "+nonce, extra...)
		s.delivered(duetID, bot, sec(at), nonce, SendHeld)
	}
	t.Run("the chat it is for", func(t *testing.T) {
		s := newSim(t)
		s.call2(duetID, sec(0), checkin("c1", "aaaa", "Launch plan"))
		s.call2(duetID, sec(5), map[string]any{"kind": "report", "id": "r1", "chat": "aaaa", "status": "done", "summary": "Done."})
		held(s, 10, "n1", inChat("aaaa"))
		s.call2(duetID, sec(20), checkin("c2", "bbbb", "Inbox cleanup"))
		if got := HeldFor(s.m, duetID, bot, Taker{Chat: "bbbb"}); len(got) != 0 {
			t.Errorf("another chat gets %+v", got)
		}
		if a := runIn(s, duetID, "aaaa"); len(a) != 2 || a[1].State != RunSending || a[1].Trigger != RunTriggerSent {
			t.Errorf("the plan = %+v, want a second run that waits", a)
		}
		if s.sendRow("n1").ChatID != "aaaa" {
			t.Errorf("send = %+v", s.sendRow("n1"))
		}
	})
	t.Run("the next that checks in", func(t *testing.T) {
		s := newSim(t)
		held(s, 0, "n1")
		if r := runIn(s, duetID, ""); len(r) != 1 || r[0].State != RunSending {
			t.Fatalf("waiting = %+v", r)
		}
		s.call2(duetID, sec(60), checkin("c1", "aaaa", "Launch plan"))
		a := runIn(s, duetID, "aaaa")
		if len(a) != 1 || a[0].MessageCount != 2 || a[0].State != RunRunning || len(runIn(s, duetID, "")) != 0 {
			t.Errorf("runs = %+v, want the waiting one to become the chat's", runsOf(s, duetID))
		}
		if got := HeldFor(s.m, duetID, bot, Taker{Chat: "bbbb"}); len(got) != 0 {
			t.Errorf("another chat still gets %+v", got)
		}
	})
	t.Run("one already at work", func(t *testing.T) {
		s := newSim(t)
		s.call2(duetID, sec(0), checkin("c1", "aaaa", "Launch plan"))
		held(s, 10, "n1")
		s.call2(duetID, sec(20), map[string]any{"kind": "answers", "id": "a1", "chat": "aaaa", "delivered": []any{"n1:sent"}})
		s.call2(duetID, sec(30), map[string]any{"kind": "report", "id": "r1", "chat": "aaaa", "status": "done", "summary": "Done, with your message."})
		a := runIn(s, duetID, "aaaa")
		if len(a) != 1 || a[0].MessageCount != 3 || a[0].State != RunSucceeded {
			t.Errorf("the plan = %+v, want the message in its run", a)
		}
		if msg, _ := s.m.Message(duetID, bot, "n1:sent"); msg.RunID != a[0].ID || s.sendRow("n1").RunID != a[0].ID {
			t.Errorf("message in %q, send in %q, want %q", msg.RunID, s.sendRow("n1").RunID, a[0].ID)
		}
		for _, r := range runIn(s, duetID, "") {
			if r.Open() || r.MessageCount != 0 {
				t.Errorf("the run it waited in = %+v, want it over and empty", r)
			}
		}
	})
}

// A reply in one chat answers that chat's question, not another's.
func TestAReplyClearsItsOwnChatsQuestion(t *testing.T) {
	s := newSim(t)
	for _, c := range []string{"aaaa", "bbbb"} {
		s.call2(duetID, sec(0), checkin("c"+c, c, "Chat "+c))
		s.call2(duetID, sec(5), map[string]any{"kind": "report", "id": "r" + c, "chat": c, "status": "blocked", "summary": "I need a date for " + c})
	}
	s.sendTo(duetID, bot, sec(10), "n1", "Friday", inChat("aaaa"))
	s.delivered(duetID, bot, sec(10), "n1", SendHeld)
	var open []string
	for _, in := range s.interrupts(KindQuestion) {
		if in.Active() {
			run, _ := s.m.Run(in.RunID)
			open = append(open, run.ChatID)
		}
	}
	if len(open) != 1 || open[0] != "bbbb" {
		t.Errorf("open questions in %v, want only the other chat's", open)
	}
}

// What the person asked for in the agent's own app is kept as the agent
// told it, and a fuller report shows whole (DECISIONS 335).
func TestTheAgentsAccountIsKept(t *testing.T) {
	s := newSim(t)
	c := checkin("c1", "aaaa", "Launch plan")
	c["asked"] = "Write the launch plan.\nKeep it short."
	s.call2(duetID, sec(0), c)
	s.call2(duetID, sec(5), map[string]any{"kind": "report", "id": "r1", "chat": "aaaa", "status": "done", "summary": "Plan written.",
		"details": "- Three steps\n- One open point"})
	if m, _ := s.m.Message(duetID, bot, "c1"); m.Asked != "Write the launch plan.\nKeep it short." {
		t.Errorf("asked = %q", m.Asked)
	}
	if m, _ := s.m.Message(duetID, bot, "r1"); m.Text != "Plan written.\n\n- Three steps\n- One open point" {
		t.Errorf("report = %q", m.Text)
	}
	if r := runIn(s, duetID, "aaaa"); r[0].Summary != "Plan written." {
		t.Errorf("summary = %q, want the one line", r[0].Summary)
	}
}

// Hermes keeps a session per run of a job. The job is one chat; Semper's own
// conversation is another, and the only one the person can write in.
func TestHermesJobsAndChats(t *testing.T) {
	s := newSim(t)
	row := func(id, session, source, title, role, text string, at time.Time, via string) map[string]any {
		m := map[string]any{"kind": "message", "id": session + ":" + id,
			"session": map[string]any{"id": session, "source": source, "title": title},
			"message": map[string]any{"role": role, "content": text, "timestamp": float64(at.Unix()), "finish_reason": "stop"}}
		if via != "" {
			m["via"] = via
		}
		return m
	}
	s.hermes(sec(0), row("1", "cron_1", "cron", "Morning report · Dec 24 07:33", "assistant", "All quiet.", sec(0), ""))
	s.hermes(sec(60), row("2", "cron_2", "cron", "Morning report · Dec 25 07:33", "assistant", "One reply.", sec(60), ""))
	s.hermes(sec(70), row("3", "tg_1", "telegram", "", "user", "What is new?\nTell me all.", sec(70), ""))
	s.hermes(sec(80), row("4", "own_1", "api_server", "Semper", "user", "Hello", sec(80), "semper"))

	var job, tg, own ChatRow
	for _, c := range s.m.chats {
		switch {
		case c.Kind == ChatKindJob:
			job = c
		case c.Writable:
			own = c
		default:
			tg = c
		}
	}
	if len(s.m.chats) != 3 || job.Title != "Morning report" || job.Writable {
		t.Errorf("chats = %+v", s.m.chats)
	}
	if tg.Title != "What is new?" || tg.Kind != ChatKindChat {
		t.Errorf("telegram = %+v, want the person's first line as its title", tg)
	}
	if own.ChatID == "" || own.Kind != ChatKindChat {
		t.Errorf("Semper's own = %+v", own)
	}
	n := 0
	for _, r := range s.runs() {
		if r.ChatID == job.ChatID {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d runs in the job's chat, want its 2", n)
	}
}

// Hermes names a job's session after it ran. A run read before that moves to
// its job's chat when the name arrives, and the nameless chat is left empty.
func TestAHermesRunMovesToItsJobOnceNamed(t *testing.T) {
	s := newSim(t)
	row := func(id, title string, text string) map[string]any {
		session := map[string]any{"id": "local-1", "source": "cron"}
		if title != "" {
			session["title"] = title
		}
		return map[string]any{"kind": "message", "id": id, "session": session,
			"message": map[string]any{"role": "assistant", "content": text, "timestamp": float64(t0.Unix()), "finish_reason": "stop"}}
	}
	s.hermes(sec(0), row("m1", "", "All quiet."))
	if len(s.m.chats) != 1 {
		t.Fatalf("chats = %+v", s.m.chats)
	}
	for _, c := range s.m.chats {
		if c.Kind != ChatKindJob || c.Title != "" {
			t.Errorf("before its name = %+v, want a job with none", c)
		}
	}
	s.hermes(sec(60), row("m1", "Morning report · Nov 13 07:33", "All quiet."))
	runs := s.runs()
	if len(runs) != 1 || runs[0].ChatID != "job:morning report" {
		t.Fatalf("runs = %+v, want its one run in the job's chat", runs)
	}
	c, _ := s.m.Chat("hermes", "hermes-agent", "job:morning report")
	if c.Title != "Morning report" || !c.OpenedAt.Equal(runs[0].OpenedAt) {
		t.Errorf("the job's chat = %+v", c)
	}
}

// The store keeps what the model does, and a rebuild from the inputs gives
// the same rows. A chat its runs left is not listed.
func TestChatsInTheStore(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	w, now := sqlWriter(t, db)
	*now = t0
	page := func(id string, c map[string]any) {
		t.Helper()
		c["agent"], c["at_ms"] = bot, now.UnixMilli()
		raw, _ := json.Marshal(c)
		if err := w.RecordPage(ctx, duetID, bot, provider.Page{Entries: []provider.RawEntry{{Provider: duetID, BotID: bot, EntryID: id, JSON: raw}}}); err != nil {
			t.Fatal(err)
		}
		*now = now.Add(time.Minute)
	}
	page("c1", checkin("c1", "aaaa", "Launch plan"))
	page("r1", map[string]any{"kind": "report", "id": "r1", "chat": "aaaa", "status": "done", "summary": "Done."})
	page("c2", checkin("c2", "bbbb", "Inbox cleanup"))
	page("r0", map[string]any{"kind": "report", "id": "r0", "status": "done", "summary": "From nowhere."})

	chats, err := Chats(ctx, db.Reader(), duetID, bot, "", 10)
	if err != nil || len(chats) != 2 || chats[0].ChatID != "bbbb" || chats[1].Title != "Launch plan" || !chats[1].Writable {
		t.Fatalf("chats = %+v, %v", chats, err)
	}
	if next, err := Chats(ctx, db.Reader(), duetID, bot, "bbbb", 10); err != nil || len(next) != 1 || next[0].ChatID != "aaaa" {
		t.Errorf("the next page = %+v, %v", next, err)
	}
	if recent, err := RecentChats(ctx, db.Reader(), 1); err != nil || len(recent) != 1 || recent[0].ChatID != "bbbb" {
		t.Errorf("one per agent = %+v, %v", recent, err)
	}
	if n, last, ok, err := ChatRuns(ctx, db.Reader(), chats[1]); err != nil || !ok || n != 1 || last.Summary != "Done." {
		t.Errorf("the plan's runs = %d, %+v, %v, %v", n, last, ok, err)
	}
	if other, err := HasOther(ctx, db.Reader(), duetID, bot); err != nil || !other {
		t.Errorf("other = %v, %v; want the report that named no chat", other, err)
	}
	none, plan := "", "aaaa"
	for chat, want := range map[*string]int{nil: 3, &none: 1, &plan: 1} {
		if runs, _, err := RunsPage(ctx, db.Reader(), duetID, bot, chat, "", 10); err != nil || len(runs) != want {
			t.Errorf("runs of %v = %d, %v, want %d", chat, len(runs), err, want)
		}
	}

	before, err := LoadModel(ctx, db.Reader())
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	after, err := LoadModel(ctx, db.Reader())
	if err != nil {
		t.Fatal(err)
	}
	one, _ := before.Dump()
	two, _ := after.Dump()
	if string(one) != string(two) || !strings.Contains(string(two), `"title": "Launch plan"`) {
		t.Errorf("a rebuild gives other rows:\n%s\nwant\n%s", two, one)
	}
}

// The last message Semper holds for an agent says where a watch of it stands
// (DECISIONS 337): only what still waits counts, and only that agent's.
func TestNewestHeld(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	w, now := sqlWriter(t, db)
	*now = t0
	hold := func(agent, nonce string) {
		t.Helper()
		row, err := w.RecordSend(ctx, duetID, agent, CommandInput{Kind: CommandSend, Nonce: nonce, ClientRequestID: "r-" + nonce, Text: nonce})
		if err != nil {
			t.Fatal(err)
		}
		row.State = OutboxDone
		if err := w.UpdateOutbox(ctx, row, SendHeld); err != nil {
			t.Fatal(err)
		}
		*now = now.Add(time.Minute)
	}
	newest := func() (string, time.Time, bool) {
		t.Helper()
		id, at, ok, err := NewestHeld(ctx, db.Reader(), duetID, bot)
		if err != nil {
			t.Fatal(err)
		}
		return id, at, ok
	}
	if _, _, ok := newest(); ok {
		t.Fatal("something waits before you wrote")
	}
	hold(bot, "one")
	hold(bot, "two")
	hold("another", "three")
	held, err := HeldMessages(ctx, db.Reader(), duetID, bot)
	if err != nil || len(held) != 2 {
		t.Fatalf("held = %+v, %v", held, err)
	}
	if id, at, ok := newest(); !ok || id != held[1].EntryID || !at.Equal(t0.Add(time.Minute)) {
		t.Errorf("newest = %q at %v, %v; want %q", id, at, ok, held[1].EntryID)
	}
}
