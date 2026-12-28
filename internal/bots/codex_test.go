package bots

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/askmodel/askmock"
	"github.com/dalton-hq/semper/internal/attach"
	"github.com/dalton-hq/semper/internal/codexapp/codexmock"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/semperbot/normalize"
)

// A bot that thinks with the Codex on this computer (DECISIONS 395 to 397),
// against a stand-in for it. What must hold: nothing of Codex runs while a bot
// waits, a call is made once whatever happens, and it has Semper's tools only.

var codexSet = askmodel.Setup{Where: askmodel.Codex, Model: "stand-in-1", Effort: "medium"}

// script is a brain that gives these answers, one a request, and keeps what it
// was asked.
type script struct {
	mu      sync.Mutex
	answers []codexmock.Answer
	reqs    []codexmock.Request
}

func (s *script) brain(req codexmock.Request) codexmock.Answer {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = append(s.reqs, req)
	if len(s.answers) == 0 {
		return codexmock.Answer{Text: "Nothing more to say.", In: 10, Out: 5}
	}
	a := s.answers[0]
	s.answers = s.answers[1:]
	return a
}

func (s *script) requests() []codexmock.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]codexmock.Request(nil), s.reqs...)
}

// told is the newest request's conversation, one line an item.
func (s *script) told() string {
	reqs := s.requests()
	if len(reqs) == 0 {
		return ""
	}
	var out []string
	for _, it := range reqs[len(reqs)-1].Items {
		line := it.Type + " " + it.Role + it.Name + ": " + it.Words() + it.Arguments
		for range it.Images() {
			line += " [picture]"
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

type codexRig struct {
	*rig
	codex *codexmock.Server
	*script
}

func newCodexRig(t *testing.T, answers ...codexmock.Answer) *codexRig {
	t.Helper()
	s := &script{answers: answers}
	c := codexmock.New(codexmock.Options{Account: codexmock.ChatGPT, Brain: s.brain})
	r := newRig(t)
	r.models.codex = c
	r.models.set(codexSet)
	b := r.bot.Bot
	var err error
	if r.bot, err = r.rt.Save(context.Background(), b, b.Version); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		r.halt()
		if n := c.Running(); n != 0 {
			t.Errorf("%d Codex left running", n)
		}
		if got := len(r.srv.Requests()); got != 0 && !strings.Contains(t.Name(), "Claude") {
			t.Errorf("Anthropic was asked %d times", got)
		}
		r.start() // for the rig's own end
	})
	return &codexRig{rig: r, codex: c, script: s}
}

func uses(tool string, input any) codexmock.Answer {
	return codexmock.Answer{Calls: []codexmock.Call{{ID: "call_" + tool, Tool: tool, Input: input}}, In: 100, Out: 10}
}

// rests fails when a Codex runs.
func (r *codexRig) rests() {
	r.Helper()
	if n := r.codex.Running(); n != 0 {
		r.Errorf("%d Codex run while the bot does nothing", n)
	}
}

func (r *codexRig) tokens() int64 {
	r.Helper()
	list, err := r.rt.List(context.Background())
	if err != nil {
		r.Fatal(err)
	}
	return list[0].TokensToday
}

func TestABotThinksWithCodex(t *testing.T) {
	t.Parallel()
	r := newCodexRig(t, uses("tracker__list_issues", map[string]any{"state": "open"}), codexmock.Answer{Text: "One is open.", In: 200, Cached: 100, Out: 20},
		codexmock.Answer{Text: "Still one.", In: 300, Out: 30})
	r.say("", "What is open?")
	r.rests()
	r.tells("person: What is open?", "step (Tracker: list issues calls)", "step (Tracker: list issues ok)", "bot: One is open. END done")
	if n := r.codex.Starts(); n != 1 {
		t.Errorf("%d Codex for one run", n)
	}
	req := r.requests()[0]
	if !strings.Contains(req.System, "Keep the issues tidy.") || req.Model != "stand-in-1" || req.Effort != "medium" {
		t.Errorf("Codex was started with %+v", req)
	}
	if got := strings.Join(req.Tools, " "); !strings.Contains(got, "tracker__create_issue") || !strings.Contains(got, "ask") || strings.Contains(got, "shell") {
		t.Errorf("tools = %s", got)
	}
	// What OpenAI read again from its cache does not count (DECISIONS 340).
	if got := r.tokens(); got != 230 {
		t.Errorf("tokens today = %d, want 230", got)
	}
	// The chat goes on later, in a Codex of its own that is told all of it.
	r.say(r.chat(), "And now?")
	r.rests()
	if h := r.told(); !strings.Contains(h, "What is open?") || !strings.Contains(h, "function_call tracker__list_issues") || !strings.Contains(h, "done: list_issues") || !strings.Contains(h, "One is open.") {
		t.Errorf("the second Codex heard %s", h)
	}
	if got := r.tokens(); got != 560 {
		t.Errorf("tokens today = %d, want 560", got)
	}
}

// A yes can take days, and a restart comes in between. No Codex waits for it,
// and the call is made once, after the yes.
func TestAnApprovalNeedsNoCodex(t *testing.T) {
	t.Parallel()
	for name, between := range map[string]func(*codexRig){
		"days": func(r *codexRig) { r.clock.add(72 * time.Hour) },
		"a restart": func(r *codexRig) {
			r.halt()
			r.start()
			r.settle()
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newCodexRig(t, uses("tracker__create_issue", map[string]any{"title": "Fix login"}), codexmock.Answer{Text: "Made it.", In: 200, Out: 20})
			r.say("", "Tidy up")
			r.rests()
			if got := r.conns.made(); len(got) != 0 {
				t.Fatalf("calls before the approval = %v", got)
			}
			if got := r.tokens(); got != 110 {
				t.Errorf("tokens while it waits = %d, want 110", got)
			}
			between(r)
			r.rests()
			r.answer(r.ask(), provider.AnswerApprove)
			r.rests()
			r.tells("person: Tidy up", "step (Tracker: create issue calls)", "ask: Use “create issue” in Tracker? [{title Fix login}] [approved ]",
				"step (Tracker: create issue ok)", "bot: Made it. END done")
			if got := r.conns.made(); len(got) != 1 {
				t.Errorf("calls = %v, want one", got)
			}
			if h := r.told(); !strings.Contains(h, "Tidy up") || !strings.Contains(h, "function_call tracker__create_issue") || !strings.Contains(h, "done: create_issue") {
				t.Errorf("the second Codex heard %s", h)
			}
			if n := r.codex.Starts(); n != 2 {
				t.Errorf("%d Codex started, want 2", n)
			}
		})
	}
}

func TestAnotherCodexHearsANo(t *testing.T) {
	t.Parallel()
	r := newCodexRig(t, uses("tracker__create_issue", map[string]any{"title": "x"}), codexmock.Answer{Text: "Left it."})
	r.say("", "Go")
	r.answer(r.ask(), provider.AnswerDeny)
	if got := r.conns.made(); len(got) != 0 {
		t.Errorf("calls = %v", got)
	}
	if h := r.told(); !strings.Contains(h, "did not approve this call") {
		t.Errorf("it heard %s", h)
	}
}

func TestAQuestionNeedsNoCodex(t *testing.T) {
	t.Parallel()
	r := newCodexRig(t, uses(toolAsk, map[string]any{"question": "Which one?", "options": []string{"Red", "Blue"}}), codexmock.Answer{Text: "Red it is."})
	r.say("", "Paint it")
	r.rests()
	r.halt()
	r.start()
	r.settle()
	r.answer(r.ask(), provider.AnswerChoose, "Red")
	r.rests()
	if h := r.told(); !strings.Contains(h, "function_call "+toolAsk) || !strings.Contains(h, "Red") || !strings.HasSuffix(r.story(), "bot: Red it is. END done") {
		t.Errorf("it heard %s\nand the chat is\n%s", h, r.story())
	}
}

// Semper stops while an approved call is out. It is not made again, and the
// next Codex is told that nobody knows.
func TestACallOfCodexCutOffByARestartIsNotMadeAgain(t *testing.T) {
	t.Parallel()
	r := newCodexRig(t, uses("tracker__create_issue", map[string]any{"title": "x"}), codexmock.Answer{Text: "I will check."})
	r.conns.block = make(chan struct{})
	r.say("", "Go")
	if err := r.rt.Answer(context.Background(), provider.AnswerRequest{BotID: r.bot.ID, EntryID: r.ask().ID, Action: provider.AnswerApprove}); err != nil {
		t.Fatal(err)
	}
	r.wait(func() bool { return len(r.conns.made()) == 1 })
	r.rests()
	r.halt()
	r.start()
	r.settle()
	if got := r.conns.made(); len(got) != 1 {
		t.Errorf("calls = %v, want one", got)
	}
	if h := r.told(); !strings.Contains(h, "may have gone through") || !strings.HasSuffix(r.story(), "bot: I will check. END done") {
		t.Errorf("it heard %s\nand the chat is\n%s", h, r.story())
	}
}

// Semper stops while a Codex waits for a call that only reads: that Codex
// ends, and another one gets the result, once.
func TestARestartWhileCodexWaitsForItsCall(t *testing.T) {
	t.Parallel()
	r := newCodexRig(t, uses("tracker__list_issues", map[string]any{}), codexmock.Answer{Text: "One is open."})
	r.conns.block = make(chan struct{})
	if err := r.rt.Say(context.Background(), r.bot.ID, "", "Go", "", "n1"); err != nil {
		t.Fatal(err)
	}
	r.wait(func() bool { return len(r.conns.made()) == 1 })
	if r.codex.Running() != 1 {
		t.Error("the Codex that waits for its call is gone")
	}
	r.halt()
	r.rests()
	r.conns.block = nil
	r.start()
	r.settle()
	if h := r.told(); strings.Count(h, "function_call_output") != 1 || !strings.Contains(h, "done: list_issues") || !strings.HasSuffix(r.story(), "bot: One is open. END done") {
		t.Errorf("it heard %s\nand the chat is\n%s", h, r.story())
	}
}

// Codex dies while Semper runs its call: the result goes to a new one.
func TestACodexThatDiesLosesNoResult(t *testing.T) {
	t.Parallel()
	r := newCodexRig(t, uses("tracker__list_issues", map[string]any{}), codexmock.Answer{Die: true}, codexmock.Answer{Text: "One is open."})
	r.say("", "Go")
	r.rests()
	r.tells("person: Go", "step (Tracker: list issues calls)", "step (Tracker: list issues ok)", "bot: One is open. END done")
	if got := r.conns.made(); len(got) != 1 {
		t.Errorf("calls = %v, want one", got)
	}
}

func TestStopEndsABotsCodexAtOnce(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		answer codexmock.Answer
		block  bool
	}{
		"while it thinks":     {answer: codexmock.Answer{Text: "Too late.", Delay: time.Minute}},
		"while its call runs": {answer: uses("tracker__list_issues", map[string]any{}), block: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newCodexRig(t, c.answer, codexmock.Answer{Text: "Here."})
			if c.block {
				r.conns.block = make(chan struct{})
			}
			if err := r.rt.Say(context.Background(), r.bot.ID, "", "Go", "", "n1"); err != nil {
				t.Fatal(err)
			}
			r.wait(func() bool { return len(r.requests()) == 1 && (!c.block || len(r.conns.made()) == 1) })
			began := time.Now()
			if had, err := r.rt.Stop(context.Background(), r.bot.ID); err != nil || !had {
				t.Fatalf("stopped: %v (%v)", had, err)
			}
			r.settle()
			r.wait(func() bool { return r.codex.Running() == 0 })
			if took := time.Since(began); took > 2*time.Second {
				t.Errorf("it took %s", took)
			}
			if strings.Contains(r.story(), "Too late") {
				t.Errorf("the chat is\n%s", r.story())
			}
			r.say(r.chat(), "Go on")
			if !strings.HasSuffix(r.story(), "bot: Here. END done") {
				t.Errorf("after the stop the chat is\n%s", r.story())
			}
		})
	}
}

// Something of Codex's own shows up: the run ends there, in words, and
// nothing of it was allowed.
func TestCodexsOwnToolsEndTheRun(t *testing.T) {
	t.Parallel()
	for name, a := range map[string]codexmock.Answer{
		"a command":           {Rogue: "commandExecution", Text: "Done."},
		"a request for a yes": {Asks: "item/commandExecution/requestApproval", Text: "Done."},
		"a tool nobody gave":  uses("browser", map[string]any{}),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newCodexRig(t, a)
			r.say("", "Go")
			r.rests()
			got := r.story()
			if strings.Contains(got, "Done.") || !strings.Contains(got, "END failed") || !strings.Contains(got, "Codex") {
				t.Errorf("the chat is\n%s", got)
			}
			if n := r.codex.Starts(); n != 1 {
				t.Errorf("it was tried %d times", n)
			}
		})
	}
}

func TestWhyABotsCodexDoesNotAnswer(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change func(*codexmock.Options)
		answer codexmock.Answer
		want   string
	}{
		"signed out": {func(o *codexmock.Options) { o.Account = codexmock.SignedOut }, codexmock.Answer{}, "codex login"},
		"too old":    {func(o *codexmock.Options) { o.Old = true }, codexmock.Answer{}, "too old"},
		"the plan's limit": {func(*codexmock.Options) {}, codexmock.Answer{Fail: "usageLimitExceeded", FailSays: "You've hit your usage limit."},
			"limit"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newCodexRig(t, c.answer)
			r.codex.Set(c.change)
			r.say("", "Go")
			r.rests()
			got := r.story()
			if !strings.Contains(got, "END failed") || !strings.Contains(got, c.want) || strings.Contains(got, codexmock.Address) || strings.Contains(got, "Anthropic") {
				t.Errorf("the chat is\n%s", got)
			}
			// What the person said is not lost.
			r.codex.Set(func(o *codexmock.Options) { o.Account, o.Old = codexmock.ChatGPT, false })
			r.say(r.chat(), "Again")
			if h := r.told(); !strings.Contains(h, "Go") || !strings.Contains(h, "Again") {
				t.Errorf("then it heard %s", h)
			}
		})
	}
}

func TestTheDailyLimitCountsCodex(t *testing.T) {
	t.Parallel()
	r := newCodexRig(t, codexmock.Answer{Text: "Big.", In: 600_000, Out: 100}, codexmock.Answer{Text: "More."})
	b := r.bot.Bot
	b.DailyTokens = 500_000
	var err error
	if r.bot, err = r.rt.Save(context.Background(), b, b.Version); err != nil {
		t.Fatal(err)
	}
	r.say("", "Go")
	_ = r.rt.Say(context.Background(), r.bot.ID, r.chat(), "And more", "", "n2")
	r.settle()
	if n := len(r.requests()); n != 1 {
		t.Errorf("Codex was asked %d times over the limit", n)
	}
}

// What a call's turn used comes when Codex ends, and stands in the chat's
// usage too, once.
func TestLateTokensAreInTheUsage(t *testing.T) {
	t.Parallel()
	r := newCodexRig(t, uses("tracker__create_issue", map[string]any{"title": "x"}), codexmock.Answer{Text: "Made it.", In: 200, Out: 20})
	r.say("", "Go")
	r.answer(r.ask(), provider.AnswerApprove)
	var sum int64
	for _, e := range r.entries() {
		if e.Kind == normalize.KindUsage {
			if e.Tokens.Zero() {
				t.Error("an empty usage entry")
			}
			sum += e.Tokens.Total()
		}
	}
	if sum != 330 || r.tokens() != 330 {
		t.Errorf("the entries say %d, today %d, want 330", sum, r.tokens())
	}
}

// The person picks another of Codex's models: the chat goes on with that one,
// in a new conversation.
func TestAnotherModelOfCodexs(t *testing.T) {
	t.Parallel()
	r := newCodexRig(t, codexmock.Answer{Text: "Hello."}, codexmock.Answer{Text: "Hello again."})
	r.say("", "Hi")
	other := codexSet
	other.Model, other.Blind = "stand-in-1-mini", true
	r.models.set(other)
	r.say(r.chat(), "And now?")
	reqs := r.requests()
	if len(reqs) != 2 || reqs[1].Model != "stand-in-1-mini" || !strings.Contains(r.told(), "Hello.") {
		t.Errorf("it heard %s", r.told())
	}
}

func TestWhatABotTakesWithCodex(t *testing.T) {
	t.Parallel()
	r := newCodexRig(t, codexmock.Answer{Text: "A square."})
	got := r.rt.Takes()
	if !got.Takes(attach.PNG) || !got.Takes(attach.CSV) || got.Takes(attach.PDF) || got.Name != askmodel.CodexName {
		t.Errorf("it takes %+v", got)
	}
	r.sends("", "What is this?", r.keep("shot.png", png(1)))
	if h := r.told(); !strings.Contains(h, "[picture]") || !strings.Contains(h, "What is this?") {
		t.Errorf("it heard %s", h)
	}
	if err := r.send("", "Read", r.keep("bill.pdf", []byte("%PDF-1.7 made up"))); !errors.Is(err, provider.ErrRefused) || !strings.Contains(err.Error(), "bill.pdf") {
		t.Errorf("a PDF: %v", err)
	}
	blind := codexSet
	blind.Blind = true
	r.models.set(blind)
	if got := r.rt.Takes(); got.Takes(attach.PNG) || got.WhyNot == "" {
		t.Errorf("a model that sees nothing takes %+v", got)
	}
}

// A file goes only to the kind of model it was sent to (DECISIONS 393): with
// Codex there are three kinds.
func TestAFileStaysWithItsModelWithClaudeCodexAndHere(t *testing.T) {
	t.Parallel()
	const notHad = `You do not have`
	t.Run("from here to Codex", func(t *testing.T) {
		t.Parallel()
		r := newCodexRig(t, codexmock.Answer{Text: "I do not have it."})
		small := newHere(t)
		r.models.set(small.Setup)
		r.sends("", "Private, what is it?", r.keep("passport.png", png(7)))
		r.models.set(codexSet)
		r.say(r.chat(), "And now?")
		h := r.told()
		if !strings.Contains(h, "And now?") || strings.Contains(h, "[picture]") {
			t.Errorf("Codex heard %s", h)
		}
	})
	t.Run("from here to Codex, not read yet", func(t *testing.T) {
		t.Parallel()
		r := newCodexRig(t, codexmock.Answer{Text: "I do not have it."})
		small := newHere(t)
		small.fail(true)
		r.models.set(small.Setup)
		r.sends("", "Private, what is it?", r.keep("passport.png", png(7)), r.keep("notes.txt", []byte("a private line")))
		r.models.set(codexSet)
		r.say(r.chat(), "And now?")
		h := r.told()
		if !strings.Contains(h, "Private, what is it?") || strings.Contains(h, "[picture]") || strings.Contains(h, "a private line") || !strings.Contains(h, notHad) {
			t.Errorf("Codex heard %s", h)
		}
	})
	t.Run("from Claude to Codex", func(t *testing.T) {
		t.Parallel()
		r := newCodexRig(t, codexmock.Answer{Text: "I do not have it."})
		r.models.set(claude)
		r.srv.Fail(500, `{"type":"error","error":{"type":"api_error","message":"no"}}`)
		r.sends("", "What is it?", r.keep("shot.png", png(7)))
		r.models.set(codexSet)
		r.say(r.chat(), "And now?")
		h := r.told()
		if !strings.Contains(h, "What is it?") || strings.Contains(h, "[picture]") || !strings.Contains(h, "sent to Claude") {
			t.Errorf("Codex heard %s", h)
		}
	})
	t.Run("from Codex to Claude", func(t *testing.T) {
		t.Parallel()
		r := newCodexRig(t, codexmock.Answer{Fail: "usageLimitExceeded", FailSays: "Limit."})
		r.sends("", "What is it?", r.keep("shot.png", png(7)))
		r.models.set(claude)
		r.say(r.chat(), "And now?")
		r.noFileAtClaude()
		if h := r.toClaude(); !strings.Contains(h, "What is it?") || !strings.Contains(h, "sent to Codex") {
			t.Errorf("Claude heard %s", h)
		}
	})
	t.Run("from Codex to here", func(t *testing.T) {
		t.Parallel()
		r := newCodexRig(t, codexmock.Answer{Fail: "usageLimitExceeded", FailSays: "Limit."})
		small := newHere(t)
		r.sends("", "What is it?", r.keep("shot.png", png(7)))
		r.models.set(small.Setup)
		r.say(r.chat(), "And now?")
		if h := small.sent(); !strings.Contains(h, "What is it?") || !strings.Contains(h, pixel[:40]) {
			t.Errorf("the model here heard %.600s", h)
		}
	})
}

// A yes given to a bot whose model is Codex by now: what the call returned
// goes to Codex, in a conversation of its own.
func TestAnApprovalAskedByClaudeAnsweredWithCodex(t *testing.T) {
	t.Parallel()
	r := newCodexRig(t, codexmock.Answer{Text: "It is made."})
	r.models.set(claude)
	b := r.bot.Bot
	var err error
	if r.bot, err = r.rt.Save(context.Background(), b, b.Version); err != nil {
		t.Fatal(err)
	}
	r.srv.Close()
	r.srv = askmock.New(calls("tracker__create_issue", `{"title":"x"}`))
	r.models.url = r.srv.URL()
	r.say("", "Go")
	e := r.ask()
	r.models.set(codexSet)
	r.answer(e, provider.AnswerApprove)
	r.rests()
	if got := r.conns.made(); len(got) != 1 {
		t.Errorf("calls = %v", got)
	}
	if h := r.told(); !strings.Contains(h, "Go") || !strings.Contains(h, "done: create_issue") || !strings.HasSuffix(r.story(), "bot: It is made. END done") {
		t.Errorf("Codex heard %s\nand the chat is\n%s", h, r.story())
	}
}

func TestTheWebNeedsClaudeNotCodex(t *testing.T) {
	t.Parallel()
	r := newCodexRig(t)
	b := r.bot.Bot
	b.Web = true
	if _, err := r.rt.Save(context.Background(), b, b.Version); !errors.Is(err, provider.ErrRefused) || !strings.Contains(err.Error(), "Codex") {
		t.Errorf("web with Codex: %v", err)
	}
}

// Nothing Codex says of the account is in Semper's database.
func TestTheAccountIsNotKept(t *testing.T) {
	t.Parallel()
	r := newCodexRig(t, codexmock.Answer{Text: "Hello."})
	r.say("", "Hi")
	for _, q := range []string{"SELECT body FROM semper_bot_entries", "SELECT body FROM semper_bot_messages", "SELECT setup FROM semper_bot_sessions"} {
		rows, err := r.db.Reader().QueryContext(context.Background(), q)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var b string
			if err := rows.Scan(&b); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(b, codexmock.Address) || strings.Contains(b, "user-private") {
				t.Errorf("%s has the account: %s", q, b)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
	}
}
