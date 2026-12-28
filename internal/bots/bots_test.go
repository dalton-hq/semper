package bots

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/askmodel/askmock"
	"github.com/dalton-hq/semper/internal/attach"
	"github.com/dalton-hq/semper/internal/botconn"
	"github.com/dalton-hq/semper/internal/codexapp/codexmock"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	"github.com/dalton-hq/semper/internal/provider/semperbot/normalize"
	semperstore "github.com/dalton-hq/semper/internal/store"
)

// clockAt is a clock the test moves.
type clockAt struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clockAt) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clockAt) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type fakeModels struct {
	url     string
	mu      sync.Mutex
	setup   askmodel.Setup
	opening func()            // just before a model opens for a turn
	codex   *codexmock.Server // the stand-in, when the setup is Codex
}

func (f *fakeModels) Setup() askmodel.Setup {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.setup
}

// set is the person changing the model while a bot works.
func (f *fakeModels) set(s askmodel.Setup) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.setup = s
}

func (f *fakeModels) OpenBot(_ context.Context, claude string) (askmodel.Resumer, error) {
	if f.opening != nil && claude != "" { // not only to ask if it sees
		f.opening()
	}
	if setup := f.Setup(); setup.Where == askmodel.Codex {
		return askmodel.NewCodex(askmodel.CodexOptions{Launch: f.codex.Launch, Version: "test", Setup: setup}), nil
	} else if setup.Where == askmodel.Local && setup.BaseURL != "" {
		m, err := askmodel.NewLocal(setup, 0)
		if err != nil {
			return nil, err
		}
		return m.(askmodel.Resumer), nil
	}
	m, err := askmodel.NewAnthropic(askmodel.AnthropicOptions{Key: askmock.Key, Model: claude, BaseURL: f.url, Policy: claudeapi.Policy{AllowLoopback: true}})
	if err != nil {
		return nil, err
	}
	if f.Setup().Where == askmodel.Local {
		return playsLocal{m.(askmodel.Resumer)}, nil
	}
	return m.(askmodel.Resumer), nil
}

// playsLocal is the fake Claude in the place of a model on this computer.
type playsLocal struct{ askmodel.Resumer }

func (playsLocal) Where() string { return askmodel.Local }

// fakeConns is one connector, Tracker, with a tool that reads and one that writes.
type fakeConns struct {
	mu    sync.Mutex
	con   botconn.Connector
	gone  bool
	err   error
	block chan struct{} // a call waits for it
	deaf  bool          // a blocked call does not hear that it was stopped
	says  string        // what a call returns; "" names the tool
	calls []string
}

func (f *fakeConns) Get(_ context.Context, ids []string) ([]botconn.Connector, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, id := range ids {
		if id == f.con.ID && !f.gone {
			return []botconn.Connector{f.con}, nil
		}
	}
	return nil, nil
}

func (f *fakeConns) Call(ctx context.Context, id, tool string, input json.RawMessage) (botconn.Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, tool+string(input))
	block, err, says := f.block, f.err, f.says
	f.mu.Unlock()
	if says == "" {
		says = "done: " + tool
	}
	if f.deaf && block != nil {
		<-block
	} else if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return botconn.Result{}, ctx.Err()
		}
	}
	return botconn.Result{Text: says}, err
}

func (f *fakeConns) made() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

type rig struct {
	*testing.T
	db     *semperstore.DB
	rt     *Runtime
	srv    *askmock.Server
	conns  *fakeConns
	models *fakeModels
	clock  *clockAt
	bot    Status
	stop   context.CancelFunc
	ran    chan struct{}
	opt    Options
	files  *attach.Store
}

// at is a Monday, 07:00 in London.
var at = time.Date(2026, 12, 28, 7, 0, 0, 0, time.UTC)

// emptyDB is a database with every migration, made once: each test starts
// from a copy.
var emptyDB = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "bots")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "semper.db")
	db, err := semperstore.Open(context.Background(), path, semperstore.Options{NormalizeVersion: 1})
	if err != nil {
		return nil, err
	}
	if err := db.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
})

// newRig has one bot that may use Tracker, and a model that gives these turns.
func newRig(t *testing.T, turns ...askmock.Turn) *rig {
	t.Helper()
	path := filepath.Join(t.TempDir(), "semper.db")
	empty, err := emptyDB()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, empty, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := semperstore.Open(context.Background(), path, semperstore.Options{NormalizeVersion: 1})
	if err != nil {
		t.Fatal(err)
	}
	files, err := attach.Open(filepath.Join(t.TempDir(), "attachments"))
	if err != nil {
		t.Fatal(err)
	}
	srv := askmock.New(turns...)
	r := &rig{T: t, db: db, files: files, srv: srv, clock: &clockAt{t: at}, models: &fakeModels{url: srv.URL(), setup: askmodel.Setup{Where: askmodel.Anthropic, Model: askmodel.ModelSonnet}},
		conns: &fakeConns{con: botconn.Connector{ID: "tr", Name: "Tracker", State: botconn.Ready, Tools: []botconn.Tool{
			{Name: "list_issues", Schema: json.RawMessage(`{"type":"object"}`), Reads: true},
			{Name: "create_issue", Schema: json.RawMessage(`{"type":"object"}`)}}}}}
	r.opt = Options{Writer: db.Writer(), Reader: db.Reader(), Models: r.models, Connectors: r.conns, Now: r.clock.now, Zone: time.UTC, Files: files,
		Sleep: func(context.Context, time.Duration) error { return nil }}
	r.start()
	t.Cleanup(func() { r.halt(); srv.Close(); db.Close() })
	if r.bot, err = r.rt.Save(context.Background(), Bot{Name: "triage", Job: "Keep the issues tidy.", Connectors: []string{"tr"}}, 0); err != nil {
		t.Fatal(err)
	}
	return r
}

// start runs the bots, as Semper does when it starts.
func (r *rig) start() {
	ctx, cancel := context.WithCancel(context.Background())
	r.rt, r.stop, r.ran = New(r.opt), cancel, make(chan struct{})
	ran, rt := r.ran, r.rt
	go func() { defer close(ran); rt.Run(ctx) }()
	r.wait(func() bool { rt.mu.Lock(); defer rt.mu.Unlock(); return rt.ctx != nil })
}

func (r *rig) halt() { r.stop(); <-r.ran }

func (r *rig) wait(ok func() bool) {
	r.Helper()
	// It ends as soon as it happens. The minute is for a slow machine with other tests running.
	for end := time.Now().Add(time.Minute); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			r.Fatalf("it never happened; entries:\n%s", r.story())
		}
	}
}

// settle waits until nothing runs and nothing is left to go on with.
func (r *rig) settle() {
	r.Helper()
	r.wait(func() bool {
		open, err := openSessions(context.Background(), r.db.Reader(), working, "")
		return err == nil && len(open) == 0 && !r.rt.Working()
	})
}

func (r *rig) say(chat, text string) {
	r.Helper()
	if err := r.rt.Say(context.Background(), r.bot.ID, chat, text, "", "n-"+text); err != nil {
		r.Fatal(err)
	}
	r.settle()
}

func (r *rig) answer(e normalize.Entry, action string, words ...string) {
	r.Helper()
	req := provider.AnswerRequest{BotID: r.bot.ID, EntryID: e.ID, Action: action}
	if len(words) > 0 {
		req.Values, req.Text = words, words[0]
	}
	if err := r.rt.Answer(context.Background(), req); err != nil {
		r.Fatal(err)
	}
	r.settle()
}

func (r *rig) entries() []normalize.Entry {
	r.Helper()
	raw, err := r.rt.Entries(context.Background(), r.bot.ID, 0, 1000, nil)
	if err != nil {
		r.Fatal(err)
	}
	out := make([]normalize.Entry, len(raw))
	for i, e := range raw {
		if err := json.Unmarshal(e.Body, &out[i]); err != nil {
			r.Fatal(err)
		}
	}
	return out
}

// story is what the person sees, one line an entry, without the usage.
func (r *rig) story() string {
	var out []string
	for _, e := range r.entries() {
		s := e.Kind
		switch e.Kind {
		case normalize.KindUsage:
			continue
		case normalize.KindMessage:
			s = e.From + ": " + e.Text
		case normalize.KindNote:
			s = "note: " + e.Text
		case normalize.KindAsk:
			s = fmt.Sprintf("ask: %s %v [%s %s]", e.Ask.Title, e.Ask.Fields, e.Ask.State, e.Ask.Answer)
		case normalize.KindSuggest:
			s = fmt.Sprintf("suggest: %v", e.Tasks)
		}
		for _, st := range e.Steps {
			how := "calls"
			if st.Failed {
				how = "failed"
			} else if st.Result {
				how = "ok"
			}
			s += fmt.Sprintf(" (%s %s)", st.Tool, how)
		}
		if e.End != "" {
			s += " END " + e.End
		}
		out = append(out, s)
	}
	return strings.Join(out, "\n")
}

func (r *rig) tells(want ...string) {
	r.Helper()
	if got := r.story(); got != strings.Join(want, "\n") {
		r.Errorf("the chat is\n%s\n\nwant\n%s", got, strings.Join(want, "\n"))
	}
}

func (r *rig) ask() normalize.Entry {
	r.Helper()
	for _, e := range r.entries() {
		if e.Kind == normalize.KindAsk && e.Ask.State == "" {
			return e
		}
	}
	r.Fatalf("nothing waits; entries:\n%s", r.story())
	return normalize.Entry{}
}

// lastResults are the tool results in the newest request to the model.
func (r *rig) heard() string {
	reqs := r.srv.Requests()
	msgs := reqs[len(reqs)-1]["messages"].([]any)
	b, _ := json.Marshal(msgs[len(msgs)-1])
	if len(msgs) > 1 {
		if prev := msgs[len(msgs)-2].(map[string]any); prev["role"] == "user" {
			p, _ := json.Marshal(prev)
			b = append(p, b...)
		}
	}
	return string(b)
}

func calls(name, input string) askmock.Turn {
	return askmock.Turn{Calls: []askmock.Call{{ID: "toolu_" + name, Name: name, Input: input}}}
}

func TestABotAnswersInItsChat(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "Hello."}, askmock.Turn{Text: "Still here."})
	r.say("", "Say hello, please")
	r.tells("person: Say hello, please", "bot: Hello. END done")
	first := r.entries()[0]
	if first.Chat.Title != "Say hello, please" || first.Chat.Job || first.Nonce == "" {
		t.Errorf("chat = %+v", first)
	}
	r.say(first.Chat.ID, "And now?")
	if n := len(r.srv.Requests()[1]["messages"].([]any)); n != 3 {
		t.Errorf("the second turn sent %d messages, want the whole chat", n)
	}
	// The same send twice, as after a lost answer, is one message.
	if err := r.rt.Say(context.Background(), r.bot.ID, first.Chat.ID, "And now?", "", "n-And now?"); err != nil {
		t.Fatal(err)
	}
	r.settle()
	r.tells("person: Say hello, please", "bot: Hello. END done", "person: And now?", "bot: Still here. END done")
	list, err := r.rt.List(context.Background())
	if err != nil || list[0].TokensToday == 0 {
		t.Errorf("tokens today = %d (%v)", list[0].TokensToday, err)
	}
}

func TestAToolThatOnlyReadsRunsAndOneThatWritesWaits(t *testing.T) {
	t.Parallel()
	r := newRig(t, calls("tracker__list_issues", `{"state":"open"}`), calls("tracker__create_issue", `{"title":"Fix login","body":"Two\nlines"}`), askmock.Turn{Text: "Made it."})
	r.say("", "Tidy up")
	if got := r.conns.made(); len(got) != 1 || got[0] != `list_issues{"state":"open"}` {
		t.Fatalf("calls before the approval = %v", got)
	}
	e := r.ask()
	if e.Ask.Kind != normalize.AskPermission || e.Ask.Title != "Use “create issue” in Tracker?" {
		t.Errorf("ask = %+v", e.Ask)
	}
	st, _ := r.rt.List(context.Background())
	if !st[0].Waiting || st[0].Working {
		t.Errorf("status = %+v", st[0])
	}
	r.answer(e, provider.AnswerApprove)
	if got := r.conns.made(); len(got) != 2 || got[1] != `create_issue{"body":"Two\nlines","title":"Fix login"}` {
		t.Errorf("calls = %v", got)
	}
	r.tells("person: Tidy up", "step (Tracker: list issues calls)", "step (Tracker: list issues ok)", "step (Tracker: create issue calls)",
		"ask: Use “create issue” in Tracker? [{body Two\nlines} {title Fix login}] [approved ]", "step (Tracker: create issue ok)", "bot: Made it. END done")
	// A second click changes nothing.
	err := r.rt.Answer(context.Background(), provider.AnswerRequest{BotID: r.bot.ID, EntryID: e.ID, Action: provider.AnswerApprove})
	if !errors.Is(err, provider.ErrAskGone) || len(r.conns.made()) != 2 {
		t.Errorf("a second approval: %v, calls %v", err, r.conns.made())
	}
}

func TestNoMeansTheCallIsNotMade(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ action, words, told string }{
		{provider.AnswerDeny, "", "did not approve this call"},
		{provider.AnswerChange, "Not before Friday", "They said: Not before Friday"},
	} {
		r := newRig(t, calls("tracker__create_issue", `{"title":"x"}`), askmock.Turn{Text: "Left it."})
		r.say("", "Go")
		if c.words != "" {
			r.answer(r.ask(), c.action, c.words)
		} else {
			r.answer(r.ask(), c.action)
		}
		if got := r.conns.made(); len(got) != 0 {
			t.Errorf("%s: calls = %v", c.action, got)
		}
		if !strings.Contains(r.heard(), c.told) {
			t.Errorf("%s: the bot heard %s", c.action, r.heard())
		}
	}
}

// Words written instead of a click are a no, and the bot gets them.
func TestAMessageWhileACallWaitsIsANo(t *testing.T) {
	t.Parallel()
	r := newRig(t, calls("tracker__create_issue", `{"title":"x"}`), askmock.Turn{Text: "All right."})
	r.say("", "Go")
	r.say(r.ask().Chat.ID, "Wait, use the other project")
	if len(r.conns.made()) != 0 || !strings.Contains(r.heard(), "did not approve") || !strings.Contains(r.heard(), "use the other project") {
		t.Errorf("calls %v, heard %s", r.conns.made(), r.heard())
	}
	r.tells("person: Go", "step (Tracker: create issue calls)", "person: Wait, use the other project",
		"step (Tracker: create issue failed)", "ask: Use “create issue” in Tracker? [{title x}] [denied Wait, use the other project]", "bot: All right. END done")
}

func TestAQuestionWaitsForAnAnswer(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		action string
		words  []string
		told   string
	}{
		{provider.AnswerChoose, []string{"Friday"}, "The person answered: Friday"},
		{provider.AnswerCustom, []string{"Next month"}, "The person answered: Next month"},
		{provider.AnswerSkip, nil, "skipped this question"},
	} {
		r := newRig(t, calls("ask_person", `{"question":"Which day?","options":["Monday","Friday"]}`), askmock.Turn{Text: "Noted."})
		r.say("", "Plan it")
		e := r.ask()
		if e.Ask.Kind != normalize.AskQuestion || len(e.Ask.Options) != 2 {
			t.Fatalf("ask = %+v", e.Ask)
		}
		r.answer(e, c.action, c.words...)
		if !strings.Contains(r.heard(), c.told) {
			t.Errorf("%s: the bot heard %s", c.action, r.heard())
		}
	}
}

// Small models now and then ask again what was just answered. The person is
// not asked twice: the bot is told the answer once more.
func TestAQuestionJustAnsweredIsNotAskedAgain(t *testing.T) {
	t.Parallel()
	const which = `{"question":"Which day?","options":["Monday","Friday"]}`
	r := newRig(t, calls("ask_person", which), calls("ask_person", `{"options":["Monday","Friday"],"question":"Which day?"}`), askmock.Turn{Text: "Noted."})
	r.say("", "Plan it")
	r.answer(r.ask(), provider.AnswerChoose, "Friday")
	r.tells("person: Plan it", "ask: Which day? [] [answered Friday]", "bot: Noted. END done")
	if !strings.Contains(r.heard(), "You just asked this. The person answered: Friday") {
		t.Errorf("the bot heard %s", r.heard())
	}

	// Reminded once: after that the person is asked, who can say it another way.
	r = newRig(t, calls("ask_person", which), calls("ask_person", which), calls("ask_person", which), askmock.Turn{Text: "Noted."})
	r.say("", "Plan it")
	r.answer(r.ask(), provider.AnswerSkip)
	r.answer(r.ask(), provider.AnswerChoose, "Monday")
	r.tells("person: Plan it", "ask: Which day? [] [skipped ]", "ask: Which day? [] [answered Monday]", "bot: Noted. END done")

	// Suggesting tasks in between is not work: nothing changed.
	idea := calls("suggest_tasks", `{"tasks":[{"title":"Write tests"}]}`)
	r = newRig(t, calls("ask_person", which), idea, calls("ask_person", which), idea, calls("ask_person", which), askmock.Turn{Text: "Noted."})
	r.say("", "Plan it")
	r.answer(r.ask(), provider.AnswerChoose, "Friday")
	r.answer(r.ask(), provider.AnswerChoose, "Monday")
	r.tells("person: Plan it", "ask: Which day? [] [answered Friday]", "suggest: [{Write tests  }]", "suggest: [{Write tests  }]",
		"ask: Which day? [] [answered Monday]", "bot: Noted. END done")

	// Other choices make it another question, and so does work in between.
	for _, between := range [][]askmock.Turn{
		{calls("ask_person", `{"question":"Which day?","options":["May 3","May 4"]}`)},
		{calls("tracker__list_issues", `{}`), calls("ask_person", which)},
	} {
		r = newRig(t, append(append([]askmock.Turn{calls("ask_person", which)}, between...), askmock.Turn{Text: "Noted."})...)
		r.say("", "Plan it")
		r.answer(r.ask(), provider.AnswerChoose, "Friday")
		if e := r.ask(); e.Ask.Title != "Which day?" {
			t.Errorf("asked %+v", e.Ask)
		}
	}
}

func TestSuggestionsShowAndTheRunGoesOn(t *testing.T) {
	t.Parallel()
	r := newRig(t, calls("suggest_tasks", `{"tasks":[{"title":"Write tests","for":"scout"}]}`), askmock.Turn{Text: "Done."})
	r.say("", "Look around")
	r.tells("person: Look around", "suggest: [{Write tests  scout}]", "bot: Done. END done")
}

// What the person takes away counts at once, in chats that began with it too.
func TestWhatThePersonTakesAwayIsGoneAtOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "Hi."}, calls("tracker__list_issues", `{}`), askmock.Turn{Text: "I cannot."})
	r.say("", "Hi")
	b := r.bot.Bot
	b.Connectors = nil
	if _, err := r.rt.Save(context.Background(), b, b.Version); err != nil {
		t.Fatal(err)
	}
	r.say(r.entries()[0].Chat.ID, "List them")
	if len(r.conns.made()) != 0 || !strings.Contains(r.heard(), "took this connector away") {
		t.Errorf("calls %v, heard %s", r.conns.made(), r.heard())
	}
	if _, err := r.rt.Save(context.Background(), b, b.Version); !errors.Is(err, ErrChanged) {
		t.Errorf("a save from an old version: %v", err)
	}
}

func TestAConnectorSetToAlwaysAskAsksForReadsToo(t *testing.T) {
	t.Parallel()
	r := newRig(t, calls("tracker__list_issues", `{}`), askmock.Turn{Text: "Ok."})
	r.conns.con.AskAll = true
	r.say("", "List them")
	if len(r.conns.made()) != 0 {
		t.Fatalf("calls = %v", r.conns.made())
	}
	r.answer(r.ask(), provider.AnswerApprove)
	if len(r.conns.made()) != 1 {
		t.Errorf("calls = %v", r.conns.made())
	}
}

// What nobody can see is not put in front of the person to approve.
func TestHiddenCharactersAreRefused(t *testing.T) {
	t.Parallel()
	r := newRig(t, calls("tracker__create_issue", `{"title":"safe\u202egnp.exe"}`), askmock.Turn{Text: "Ok."})
	r.say("", "Go")
	if len(r.conns.made()) != 0 || !strings.Contains(r.heard(), "nobody can see") {
		t.Errorf("calls %v, heard %s", r.conns.made(), r.heard())
	}
}

// Semper stops while an approved call is out: it is never made again.
func TestACallCutOffByARestartIsNotMadeAgain(t *testing.T) {
	t.Parallel()
	r := newRig(t, calls("tracker__create_issue", `{"title":"x"}`), askmock.Turn{Text: "I will check first."})
	r.conns.block = make(chan struct{})
	r.say("", "Go")
	if err := r.rt.Answer(context.Background(), provider.AnswerRequest{BotID: r.bot.ID, EntryID: r.ask().ID, Action: provider.AnswerApprove}); err != nil {
		t.Fatal(err)
	}
	r.wait(func() bool { return len(r.conns.made()) == 1 })
	r.halt()
	r.start()
	r.settle()
	if got := r.conns.made(); len(got) != 1 {
		t.Errorf("calls = %v", got)
	}
	if !strings.Contains(r.heard(), "may have gone through") {
		t.Errorf("the bot heard %s", r.heard())
	}
	if s := r.story(); !strings.HasSuffix(s, "bot: I will check first. END done") {
		t.Errorf("the chat is\n%s", s)
	}
}

func TestAnUnclearCallIsSaidToBeUnclear(t *testing.T) {
	t.Parallel()
	r := newRig(t, calls("tracker__create_issue", `{"title":"x"}`), askmock.Turn{Text: "Ok."})
	r.conns.err = errors.New("the connection broke")
	r.say("", "Go")
	r.answer(r.ask(), provider.AnswerApprove)
	if !strings.Contains(r.heard(), "It may have") || len(r.conns.made()) != 1 {
		t.Errorf("calls %v, heard %s", r.conns.made(), r.heard())
	}
}

func TestStopEndsTheRunAndTheChatGoesOn(t *testing.T) {
	t.Parallel()
	r := newRig(t, calls("tracker__list_issues", `{}`), askmock.Turn{Text: "Starting over."})
	r.conns.block = make(chan struct{})
	if err := r.rt.Say(context.Background(), r.bot.ID, "", "Go", "", "n1"); err != nil {
		t.Fatal(err)
	}
	r.wait(func() bool { return len(r.conns.made()) == 1 })
	did, err := r.rt.Stop(context.Background(), r.bot.ID)
	if err != nil || !did {
		t.Fatalf("stop = %v, %v", did, err)
	}
	r.settle()
	if s := r.story(); !strings.HasSuffix(s, "note: You stopped this run. END stopped") {
		t.Errorf("the chat is\n%s", s)
	}
	if did, _ := r.rt.Stop(context.Background(), r.bot.ID); did {
		t.Error("stopped a bot that does nothing")
	}
	r.say(r.entries()[0].Chat.ID, "Again")
	if s := r.story(); !strings.HasSuffix(s, "bot: Starting over. END done") {
		t.Errorf("the chat is\n%s", s)
	}
}

// Models do stop without a word now and then, small ones most of all. A run
// with nothing to read is no use, so Semper asks for the report, once (DECISIONS 364).
func TestABotThatStopsWithoutAWordIsAskedForItsReport(t *testing.T) {
	t.Parallel()
	r := newRig(t, calls("tracker__list_issues", `{}`), askmock.Turn{}, askmock.Turn{Text: "Two issues are open."})
	r.say("", "Go")
	r.tells("person: Go", "step (Tracker: list issues calls)", "step (Tracker: list issues ok)", "bot: Two issues are open. END done")
	reqs := r.srv.Requests()
	if len(reqs) != 3 {
		t.Fatalf("%d requests, want 3", len(reqs))
	}
	sent := reqs[len(reqs)-1]["messages"].([]any)
	for i, m := range sent {
		if b, _ := json.Marshal(m.(map[string]any)["content"]); string(b) == "[]" || string(b) == `""` {
			t.Errorf("message %d of %d is empty: %s", i, len(sent), b)
		}
	}
	if last, _ := json.Marshal(sent[len(sent)-1]); !strings.Contains(string(last), "Your last message was empty") {
		t.Errorf("it was told %s", last)
	}

	r = newRig(t, askmock.Turn{}, askmock.Turn{}, askmock.Turn{Text: "Now I do."})
	r.say("", "Go")
	r.tells("person: Go", "note: It finished and wrote nothing. END done")
	r.say(r.entries()[0].Chat.ID, "Say something")
	r.tells("person: Go", "note: It finished and wrote nothing. END done", "person: Say something", "bot: Now I do. END done")
}

// Older small models now and then write a call down instead of making it.
func TestACallWrittenAsTextIsAskedForAgain(t *testing.T) {
	t.Parallel()
	const written = "First, I need to ask.\n\n{\"name\": \"ask_person\", \"parameters\": {\"question\": \"Which day?\"}}"
	r := newRig(t, askmock.Turn{Text: written}, calls("ask_person", `{"question":"Which day?"}`), askmock.Turn{Text: "Noted."})
	r.say("", "Plan it")
	r.answer(r.ask(), provider.AnswerCustom, "Friday")
	r.tells("person: Plan it", "ask: Which day? [] [answered Friday]", "bot: Noted. END done")

	// A report that only shows some JSON is a report.
	r = newRig(t, askmock.Turn{Text: `The settings are {"name": "launch", "day": "Friday"}.`})
	r.say("", "Show me")
	r.tells("person: Show me", `bot: The settings are {"name": "launch", "day": "Friday"}. END done`)

	// Asked once: what it writes then is shown as it is.
	r = newRig(t, askmock.Turn{Text: written}, askmock.Turn{Text: written})
	r.say("", "Plan it")
	r.tells("person: Plan it", "bot: "+written+" END done")
}

// A small model can think itself in circles until it is cut off. On this
// computer another go costs nothing, so it gets one. Anthropic's costs money:
// there the run ends, and the person decides.
func TestAModelHereThatWasCutOffGetsAnotherGo(t *testing.T) {
	t.Parallel()
	const over = "note: The model's answer was too long and was cut off, so Semper stopped the run. Ask for less at once. END failed"
	long := askmock.Turn{Text: "And then, and then", Stop: "max_tokens", In: 10, Out: 5}
	for _, c := range []struct {
		where string
		turns []askmock.Turn
		ends  string
		used  int64 // 10 a turn: half of what it reads is from the cache
	}{
		{askmodel.Local, []askmock.Turn{long, {Text: "Done.", In: 10, Out: 5}}, "bot: Done. END done", 20},
		{askmodel.Local, []askmock.Turn{long, long, {Text: "Done."}}, over, 20},
		{askmodel.Anthropic, []askmock.Turn{long, {Text: "Done."}}, over, 10},
	} {
		r := newRig(t, c.turns...)
		r.models.setup.Where = c.where
		r.say("", "Go")
		r.tells("person: Go", c.ends)
		if used, err := usedOn(context.Background(), r.db.Reader(), r.bot.ID, day(at)); err != nil || used != c.used {
			t.Errorf("%s: %d tokens counted, %v; want %d", c.where, used, err, c.used)
		}
	}
}

func TestTheCaps(t *testing.T) {
	t.Parallel()
	r := newRig(t, calls("tracker__list_issues", `{}`), calls("tracker__list_issues", `{}`), askmock.Turn{Text: "Done."})
	r.halt()
	r.opt.MaxTurns = 2
	r.start()
	r.say("", "Go")
	if s := r.story(); !strings.HasSuffix(s, "note: It took 2 turns and was not done, so Semper stopped it. Write to it to let it go on. END failed") {
		t.Errorf("the chat is\n%s", s)
	}
	r.say(r.entries()[0].Chat.ID, "Go on")
	if s := r.story(); !strings.HasSuffix(s, "bot: Done. END done") {
		t.Errorf("after going on, the chat is\n%s", s)
	}

	r = newRig(t, askmock.Turn{Text: "One.", In: 20000}, askmock.Turn{Text: "Two."})
	b := r.bot.Bot
	b.DailyTokens = minDailyTokens
	if _, err := r.rt.Save(context.Background(), b, b.Version); err != nil {
		t.Fatal(err)
	}
	r.say("", "First")
	r.say("", "Second")
	if s := r.story(); !strings.Contains(s, "note: It reached its limit of 10,000 tokens for today.") {
		t.Errorf("the chat is\n%s", s)
	}
	r.clock.add(24 * time.Hour)
	r.say(r.entries()[0].Chat.ID, "Good morning")
	if s := r.story(); !strings.HasSuffix(s, "bot: Two. END done") {
		t.Errorf("the next day, the chat is\n%s", s)
	}
}

func TestAFailureSaysWhatToDoAndKeepsTheWords(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "Done."})
	r.srv.Fail(401, `{"type":"error","error":{"type":"authentication_error","message":"no"}}`)
	r.say("", "Do the thing")
	if s := r.story(); !strings.Contains(s, "Anthropic refused the API key. Check it in Settings, Ask Semper") || !strings.HasSuffix(s, "END failed") {
		t.Errorf("the chat is\n%s", s)
	}
	r.srv.Fail(0, "")
	r.say(r.entries()[0].Chat.ID, "Try again")
	if h := r.heard(); !strings.Contains(h, "Do the thing") || !strings.Contains(h, "Try again") {
		t.Errorf("the bot heard %s", h)
	}
}

// One tool that Claude does not take must not keep a bot from answering at
// all: the bot goes on without it, and the chat says so (DECISIONS 350).
func TestAToolTheModelRefusesIsLeftOut(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "Hello."})
	r.conns.con.Tools = append(r.conns.con.Tools,
		botconn.Tool{Name: "odd_one", Schema: json.RawMessage(`{"type":"object","anyOf":[]}`)},
		botconn.Tool{Name: "odd_two", Schema: json.RawMessage(`{"type":"object","oneOf":[]}`)})
	r.say("", "Say hello, please")
	r.tells("person: Say hello, please",
		"note: Claude does not take Tracker: odd one, so this chat goes on without that tool.",
		"note: Claude does not take Tracker: odd two, so this chat goes on without that tool.",
		"bot: Hello. END done")
	reqs := r.srv.Requests()
	if n := len(reqs); n != 3 {
		t.Fatalf("%d requests, want one for each refused tool and the answer", n)
	}
	b, _ := json.Marshal(reqs[2]["tools"])
	if s := string(b); strings.Contains(s, "odd") || !strings.Contains(s, "tracker__create_issue") {
		t.Errorf("tools = %s", s)
	}
}

// The chat stays as it was when the account runs out of credit, and says so.
func TestNoCreditIsSaidAndTheChatGoesOn(t *testing.T) {
	t.Parallel()
	r := newRig(t, askmock.Turn{Text: "First."}, askmock.Turn{Text: "Second."})
	r.say("", "One")
	r.srv.FailOnce(400, `{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API."}}`)
	chat := r.entries()[0].Chat.ID
	r.say(chat, "Two")
	if s := r.story(); !strings.HasSuffix(s, "note: Your Anthropic account is out of credit, or reached its spend limit. Fix that in the Claude Console, under Billing, then write to the bot to go on. END failed") {
		t.Errorf("the chat is\n%s", s)
	}
	r.say(chat, "Three")
	if n := len(r.srv.Requests()[2]["messages"].([]any)); n != 3 {
		t.Errorf("%d messages, want the same conversation gone on with", n)
	}
}

func TestWithNoModelNothingStarts(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.models.setup = askmodel.Setup{}
	err := r.rt.Say(context.Background(), r.bot.ID, "", "Hi", "", "n")
	if !errors.Is(err, provider.ErrRefused) || !strings.Contains(err.Error(), "Settings, Ask Semper") || len(r.entries()) != 0 {
		t.Errorf("err = %v, entries %v", err, r.entries())
	}
}
