package bots

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/askmodel/askmock"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/semperbot/normalize"
)

// daily puts the rig's bot on a schedule: weekdays at 08:00 in London.
func (r *rig) daily() {
	r.Helper()
	b := r.bot.Bot
	b.Schedule, b.TimeZone = "0 8 * * 1-5", "Europe/London"
	var err error
	if r.bot, err = r.rt.Save(context.Background(), b, b.Version); err != nil {
		r.Fatal(err)
	}
}

func (r *rig) tick() {
	r.Helper()
	if err := r.rt.Tick(context.Background()); err != nil {
		r.Fatal(err)
	}
	r.settle()
}

func TestAScheduleRunsTheJobInOneChatAndGivesTheLastReport(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "Three issues are open."}, askmock.Turn{Text: "One is new."}, askmock.Turn{Text: "It is SEM-4."})
	r.daily()
	if got := r.bot.NextRunAt; !got.Equal(at.Add(time.Hour)) {
		t.Errorf("next run = %v", got)
	}
	r.tick()
	if r.story() != "" {
		t.Fatalf("it ran before its time:\n%s", r.story())
	}
	r.clock.add(time.Hour)
	r.tick()
	r.tick() // the same minute again
	r.tells("schedule: Its schedule started this run.", "bot: Three issues are open. END done")
	r.clock.add(24 * time.Hour)
	r.tick()
	if h := r.heard(); !strings.Contains(h, "Three issues are open.") || !strings.Contains(h, "Tuesday 29 December 2026, 08:00 (Europe/London)") {
		t.Errorf("the second run heard %s", h)
	}
	if n := len(r.srv.Requests()[1]["messages"].([]any)); n != 1 {
		t.Errorf("the second run began with %d messages, want a fresh conversation", n)
	}
	chats := map[string]bool{}
	for _, e := range r.entries() {
		chats[e.Chat.ID] = e.Chat.Job
		if e.Chat.Title != ScheduleName || e.Routine != ScheduleName {
			t.Errorf("entry %s is in %q, of %q", e.ID, e.Chat.Title, e.Routine)
		}
	}
	if len(chats) != 1 || !chats[jobChat] {
		t.Errorf("chats = %v", chats)
	}
	// The person answers the report: the run's own conversation goes on.
	r.say(jobChat, "Which one?")
	if n := len(r.srv.Requests()[2]["messages"].([]any)); n != 3 {
		t.Errorf("the answer to the report sent %d messages", n)
	}
	st, _ := r.rt.List(context.Background())
	if len(st[0].Runs) != 2 {
		t.Errorf("runs = %+v", st[0].Runs)
	}
}

func TestALateRunSaysSoAndAnOldOneIsSkipped(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "Here."}, askmock.Turn{Text: "Here again."})
	r.daily()
	r.clock.add(4 * time.Hour) // asleep from 07:00 to 11:00
	r.tick()
	if s := r.story(); !strings.Contains(s, "It is late: this computer was asleep") {
		t.Errorf("the chat is\n%s", s)
	}
	r.clock.add(34 * time.Hour) // Tuesday's was due 13 hours ago
	r.tick()
	if got := len(r.srv.Requests()); got != 1 {
		t.Errorf("%d runs, want the old one skipped", got)
	}
	r.clock.add(11 * time.Hour) // Wednesday, 08:00
	r.tick()
	if got := len(r.srv.Requests()); got != 2 {
		t.Errorf("%d runs, want Wednesday's", got)
	}
}

func TestNoNewRunWhileTheLastOneWaits(t *testing.T) {
	t.Parallel()
	r := newRig(t, calls("ask_person", `{"question":"Which?"}`))
	r.daily()
	r.clock.add(time.Hour)
	r.tick()
	r.clock.add(24 * time.Hour)
	r.tick()
	if s := r.story(); !strings.HasSuffix(s, "note: The run due Tuesday 29 December 2026, 08:00 (Europe/London) did not start: the last one waits for you.") {
		t.Errorf("the chat is\n%s", s)
	}
	err := r.rt.ActOnRoutine(context.Background(), provider.RoutineRequest{BotID: r.bot.ID, RoutineID: ScheduleID, Action: provider.RoutineRunNow})
	if !errors.Is(err, provider.ErrRefused) {
		t.Errorf("run now: %v", err)
	}
}

func TestPauseResumeAndRunNow(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "By hand."}, askmock.Turn{Text: "On time."})
	r.daily()
	act := func(a string) {
		t.Helper()
		if err := r.rt.ActOnRoutine(context.Background(), provider.RoutineRequest{BotID: r.bot.ID, RoutineID: ScheduleID, Action: a}); err != nil {
			t.Fatal(err)
		}
		r.settle()
	}
	act(provider.RoutinePause)
	r.clock.add(2 * time.Hour)
	r.tick()
	act(provider.RoutineResume)
	r.tick() // 08:00 came due while it was paused
	if s := r.story(); s != "" {
		t.Fatalf("it ran:\n%s", s)
	}
	act(provider.RoutineRunNow)
	r.tells("schedule: You started this run.", "bot: By hand. END done")
	r.clock.add(23 * time.Hour)
	r.tick()
	if s := r.story(); !strings.HasSuffix(s, "bot: On time. END done") {
		t.Errorf("the chat is\n%s", s)
	}
}

// The button's words are not a new chat each time: the job is one piece of
// work, by hand or by schedule, and each run knows the last report.
func TestDoYourJobNowIsARunOfItsRegularWork(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "One name."}, calls("ask_person", `{"question":"Which?"}`), askmock.Turn{Text: "Hello."})
	press := func(nonce string) error {
		err := r.rt.Say(context.Background(), r.bot.ID, "", DoJob, "", nonce)
		r.settle()
		return err
	}
	for _, nonce := range []string{"n-1", "n-1", "n-2"} { // n-1 is sent twice, and runs once
		if err := press(nonce); err != nil {
			t.Fatal(err)
		}
	}
	r.tells("person: Do your job now.", "bot: One name. END done", "person: Do your job now.", "ask: Which? [] [ ]")
	for _, e := range r.entries() {
		if e.Chat.ID != jobChat || e.Chat.Title != ScheduleName {
			t.Errorf("entry %s is in %+v", e.ID, e.Chat)
		}
	}
	if e := r.entries()[0]; e.Nonce != "n-1" {
		t.Errorf("the send cannot be found again: %+v", e)
	}
	msgs := r.srv.Requests()[1]["messages"].([]any)
	raw, _ := json.Marshal(msgs)
	if len(msgs) != 1 || !strings.Contains(string(raw), "One name.") || strings.Contains(string(raw), "is not here") {
		t.Errorf("the second run began with %s", raw)
	}
	if err := press("n-3"); !errors.Is(err, provider.ErrRefused) || !strings.Contains(err.Error(), "waits for you") {
		t.Errorf("while it waits: %v", err)
	}
	// Other words are a chat of their own, as before.
	r.say("", "Hi")
	if list := r.entries(); list[len(list)-1].Chat.ID == jobChat {
		t.Errorf("a message went to the regular work")
	}
}

func TestAScheduleWithNoModelFailsInWords(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.daily()
	r.models.setup = askmodel.Setup{}
	r.clock.add(time.Hour)
	r.tick()
	if s := r.story(); !strings.Contains(s, "note: Your bots have no model to think with.") || !strings.HasSuffix(s, "END failed") {
		t.Errorf("the chat is\n%s", s)
	}
}

func TestAnArchivedBotRunsNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t, calls("tracker__create_issue", `{"title":"x"}`))
	r.daily()
	r.say("", "Go")
	e := r.ask()
	st, err := r.rt.Archive(context.Background(), r.bot.ID, true)
	if err != nil || !st.Archived || st.Waiting {
		t.Fatalf("archived = %+v, %v", st, err)
	}
	r.clock.add(time.Hour)
	r.tick()
	if err := r.rt.Say(context.Background(), r.bot.ID, "", "Hi", "", "n2"); !errors.Is(err, provider.ErrRefused) {
		t.Errorf("wrote to an archived bot: %v", err)
	}
	if err := r.rt.Answer(context.Background(), provider.AnswerRequest{BotID: r.bot.ID, EntryID: e.ID, Action: provider.AnswerApprove}); !errors.Is(err, provider.ErrAskGone) {
		t.Errorf("approved for an archived bot: %v", err)
	}
	if len(r.conns.made()) != 0 {
		t.Errorf("calls = %v", r.conns.made())
	}
}

func TestWhatASaveRefuses(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ok := Bot{Name: "scout", Job: "Look."}
	for what, c := range map[string]struct {
		change func(b *Bot)
		says   string
	}{
		"no name":         {func(b *Bot) { b.Name = " " }, "Give the bot a name"},
		"no job":          {func(b *Bot) { b.Job = "" }, "Say what the bot is for"},
		"a name twice":    {func(b *Bot) { b.Name = "triage" }, "a bot with this name already"},
		"a bad schedule":  {func(b *Bot) { b.Schedule, b.TimeZone = "nope", "Europe/London" }, ""},
		"too often":       {func(b *Bot) { b.Schedule, b.TimeZone = "*/5 * * * *", "Europe/London" }, "15 minutes apart"},
		"no such model":   {func(b *Bot) { b.Model = "gpt" }, "does not know that model"},
		"a tiny limit":    {func(b *Bot) { b.DailyTokens = 5 }, "daily limit"},
		"no such app":     {func(b *Bot) { b.Connectors = []string{"zz"} }, "connectors is gone"},
		"a hidden letter": {func(b *Bot) { b.Job = "a\u200bb" }, "nobody can see"},
	} {
		b := ok
		c.change(&b)
		if _, err := r.rt.Save(context.Background(), b, 0); !errors.Is(err, provider.ErrRefused) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", what, err)
		}
	}
	st, err := r.rt.Save(context.Background(), ok, 0)
	if err != nil || st.Model != askmodel.ModelOpus || st.DailyTokens != DefaultDailyTokens || st.Version != 1 {
		t.Errorf("saved = %+v, %v", st, err)
	}
	r.models.setup = askmodel.Setup{Where: askmodel.Local, Model: "llama", BaseURL: "http://127.0.0.1:11434/v1"}
	ok.Name, ok.Web = "local", true
	if _, err := r.rt.Save(context.Background(), ok, 0); !errors.Is(err, provider.ErrRefused) {
		t.Errorf("web with a model on this computer: %v", err)
	}
}

// A chat whose conversation the model cannot go on with starts a new one
// that knows the last messages.
func TestAChatGoesOnAfterItsConversationCannot(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "The answer is 42."}, askmock.Turn{Text: "As I said: 42."})
	b := r.bot.Bot
	b.Web = true
	st, err := r.rt.Save(context.Background(), b, b.Version)
	if err != nil {
		t.Fatal(err)
	}
	r.say("", "What is it?")
	b = st.Bot
	b.Web = false // the web is taken back: Semper cannot refuse it call by call
	if _, err := r.rt.Save(context.Background(), b, b.Version); err != nil {
		t.Fatal(err)
	}
	r.say(r.entries()[0].Chat.ID, "Again?")
	req := r.srv.Requests()[1]
	raw, _ := json.Marshal(req)
	if strings.Contains(string(raw), "web_search") || !strings.Contains(string(raw), "The answer is 42.") || len(req["messages"].([]any)) != 1 {
		t.Errorf("the second request = %s", raw)
	}
	r.tells("person: What is it?", "bot: The answer is 42. END done", "person: Again?", "bot: As I said: 42. END done")
}

func TestARefusedConversationStartsAnewOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "First."}, askmock.Turn{Text: "Second."})
	r.say("", "One")
	r.srv.FailOnce(400, `{"type":"error","error":{"type":"invalid_request_error","message":"thinking blocks cannot be read"}}`)
	r.say(r.entries()[0].Chat.ID, "Two")
	r.tells("person: One", "bot: First. END done", "person: Two", "bot: Second. END done")
	if h := r.heard(); !strings.Contains(h, "First.") || !strings.Contains(h, "Two") {
		t.Errorf("the bot heard %s", h)
	}
}

func TestABotThatSeesTheOthersReadsAndNoMore(t *testing.T) {
	t.Parallel()
	r := newRig(t, calls("list_agents", `{}`), askmock.Turn{Text: "None yet."})
	r.halt()
	r.opt.Read = func(ctx context.Context, fn func(q engine.Queryer) error) error { return fn(r.db.Reader()) }
	r.start()
	b := r.bot.Bot
	b.SeesBots = true
	if _, err := r.rt.Save(context.Background(), b, b.Version); err != nil {
		t.Fatal(err)
	}
	r.say("", "Who works?")
	r.tells("person: Who works?", "step (Semper: list agents calls)", "step (Semper: list agents ok)", "bot: None yet. END done")
}

func TestTwoCallsWaitAndEachIsAnsweredOnItsOwn(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Calls: []askmock.Call{
		{ID: "t1", Name: "tracker__create_issue", Input: `{"title":"a"}`}, {ID: "t2", Name: "tracker__create_issue", Input: `{"title":"b"}`}}}, askmock.Turn{Text: "One of two."})
	r.say("", "Go")
	var asks []normalize.Entry
	for _, e := range r.entries() {
		if e.Kind == normalize.KindAsk {
			asks = append(asks, e)
		}
	}
	if len(asks) != 2 {
		t.Fatalf("asks = %v", asks)
	}
	// Words on the first are for the first alone.
	if err := r.rt.Say(context.Background(), r.bot.ID, "", "Not this one", asks[0].ID, "n9"); err != nil {
		t.Fatal(err)
	}
	r.settle()
	if len(r.srv.Requests()) != 1 {
		t.Fatal("it went on while a call still waits")
	}
	r.answer(asks[1], provider.AnswerApprove)
	if got := r.conns.made(); len(got) != 1 || got[0] != `create_issue{"title":"b"}` {
		t.Errorf("calls = %v", got)
	}
	if h := r.heard(); !strings.Contains(h, "They said: Not this one") {
		t.Errorf("the bot heard %s", h)
	}
}

func TestWhatIsWrittenWhileItThinksIsHeardNext(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "Working.", Delay: 300 * time.Millisecond}, askmock.Turn{Text: "Both done."})
	if err := r.rt.Say(context.Background(), r.bot.ID, "", "One", "", "n1"); err != nil {
		t.Fatal(err)
	}
	r.wait(func() bool { return len(r.srv.Requests()) == 1 })
	r.say(r.entries()[0].Chat.ID, "And two")
	r.tells("person: One", "person: And two", "bot: Working.", "bot: Both done. END done")
}

func TestARestartGoesOnWithWhatWasOpen(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "Late.", Delay: 5 * time.Second}, askmock.Turn{Text: "Back."})
	if err := r.rt.Say(context.Background(), r.bot.ID, "", "One", "", "n1"); err != nil {
		t.Fatal(err)
	}
	r.wait(func() bool { return len(r.srv.Requests()) == 1 })
	r.halt()
	r.start()
	r.settle()
	r.tells("person: One", "bot: Back. END done")
}
