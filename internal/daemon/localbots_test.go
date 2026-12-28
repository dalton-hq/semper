package daemon

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/localbot"
	"github.com/dalton-hq/semper/internal/official"
	"github.com/dalton-hq/semper/internal/suggest"
)

// The person's own bots on this computer (DECISIONS 353, 354), over the real
// control socket of a running Semper: nothing is stubbed but the bots.

type words struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *words) Write(p []byte) (int, error) { w.mu.Lock(); defer w.mu.Unlock(); return w.b.Write(p) }
func (w *words) String() string              { w.mu.Lock(); defer w.mu.Unlock(); return w.b.String() }

type mine struct {
	t      *testing.T
	r      *running
	c      *localbot.Client
	client semperv1connect.SemperServiceClient
}

func newMine(t *testing.T) *mine { t.Helper(); return mineIn(t, shortDir(t)) }

// mineIn opens Semper on a home, which may have been open before.
func mineIn(t *testing.T, dir string) *mine {
	t.Helper()
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("needs a shell")
	}
	r := start(t, dir, nil)
	return &mine{t: t, r: r, c: localbot.New(r.sock), client: apiClient(r, signIn(t, r))}
}

func (m *mine) runs(bot string) []*semperv1.Run {
	m.t.Helper()
	res, err := m.client.ListRuns(context.Background(), connect.NewRequest(&semperv1.ListRunsRequest{BotKey: "local:" + bot, Limit: 100}))
	if err != nil {
		m.t.Fatal(err)
	}
	return res.Msg.Runs
}

func (m *mine) chats(bot string) []*semperv1.Chat {
	m.t.Helper()
	res, err := m.client.ListChats(context.Background(), connect.NewRequest(&semperv1.ListChatsRequest{BotKey: "local:" + bot}))
	if err != nil {
		m.t.Fatal(err)
	}
	return res.Msg.Chats
}

// thread is everything said in a bot's runs, oldest first.
func (m *mine) thread(bot string) (texts []string) {
	m.t.Helper()
	runs := m.runs(bot)
	for i := len(runs) - 1; i >= 0; i-- {
		res, err := m.client.GetRun(context.Background(), connect.NewRequest(&semperv1.GetRunRequest{RunId: runs[i].Id}))
		if err != nil {
			m.t.Fatal(err)
		}
		for _, x := range res.Msg.Messages {
			texts = append(texts, x.Text)
		}
	}
	return texts
}

func (m *mine) send(bot, chat, text string) {
	m.t.Helper()
	if _, err := m.client.SendPrompt(context.Background(), connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "local:" + bot, ChatId: chat, Text: text, ClientRequestId: "r-" + text})); err != nil {
		m.t.Fatal(err)
	}
}

func (m *mine) ask() *semperv1.Interrupt {
	m.t.Helper()
	var got *semperv1.Interrupt
	waitFor(m.t, m.client, "a question", func(s *semperv1.GetSnapshotResponse) bool {
		for _, in := range s.Interrupts {
			if strings.HasPrefix(in.BotKey, "local:") {
				got = in
				return true
			}
		}
		return false
	})
	return got
}

func (m *mine) noAsk() {
	m.t.Helper()
	waitFor(m.t, m.client, "the question to end", func(s *semperv1.GetSnapshotResponse) bool {
		for _, in := range s.Interrupts {
			if strings.HasPrefix(in.BotKey, "local:") {
				return false
			}
		}
		return true
	})
}

func (m *mine) run(bot string, o localbot.RunOptions) (int, string, string) {
	m.t.Helper()
	var out, errs words
	o.Bot, o.Stdout, o.Stderr, o.Env = bot, &out, &errs, os.Environ()
	code, err := m.c.Script().Run(context.Background(), o)
	if err != nil {
		errs.Write([]byte(err.Error()))
	}
	return code.Code, out.String(), errs.String()
}

func TestAScriptOfYourOwnReports(t *testing.T) {
	m := newMine(t)
	code, out, errs := m.run("backup", localbot.RunOptions{Command: []string{"/bin/sh", "-c", "echo copying; echo '412 files copied'"}, Job: "Nightly backup"})
	if code != 0 || out != "copying\n412 files copied\n" || errs != "" {
		t.Fatalf("the command itself: %d, %q, %q", code, out, errs)
	}
	waitFor(t, m.client, "the bot", func(s *semperv1.GetSnapshotResponse) bool { return hasBot(s, "local:backup") })
	runs := m.runs("backup")
	if len(runs) != 1 || runs[0].State != semperv1.RunState_RUN_STATE_SUCCEEDED || runs[0].Summary != "412 files copied" || runs[0].Source != semperv1.RunSource_RUN_SOURCE_RECEIPT {
		t.Fatalf("runs = %v", runs)
	}
	if got := strings.Join(m.thread("backup"), "\n"); !strings.Contains(got, "copying\n412 files copied") {
		t.Errorf("the thread lacks the output: %q", got)
	}
	// Nobody reads what is written to a script, so its chat takes nothing.
	if c := m.chats("backup"); len(c) != 1 || c[0].Writable {
		t.Errorf("its chat takes messages: %v", c)
	}
	// It fails the next night: the same chat, its own exit code, and why.
	code, _, _ = m.run("backup", localbot.RunOptions{Command: []string{"/bin/sh", "-c", "echo 'disk full' >&2; exit 7"}, Job: "Nightly backup"})
	runs = m.runs("backup")
	if code != 7 || len(runs) != 2 || runs[0].State != semperv1.RunState_RUN_STATE_FAILED || runs[0].Summary != "disk full (exit code 7)" || runs[0].ChatId != runs[1].ChatId {
		t.Fatalf("code %d, runs = %v", code, runs)
	}
}

func TestWhatAScriptPrintsIsCleaned(t *testing.T) {
	m := newMine(t)
	m.run("deploy", localbot.RunOptions{Command: []string{"/bin/sh", "-c", `printf '\033[32mready\033[0m\n10%%\r100%%\n'; echo 'API_KEY=abcdef123'; echo shipped`}})
	got := strings.Join(m.thread("deploy"), "\n")
	if strings.Contains(got, "abcdef123") || strings.Contains(got, "\x1b") || strings.Contains(got, "10%\r") || !strings.Contains(got, "ready\n100%\n[left out: this line looks like a secret]\nshipped") {
		t.Errorf("the thread has %q", got)
	}
	// Its own report is the run's: no second one.
	m.run("deploy", localbot.RunOptions{Command: []string{"/bin/sh", "-c", `echo said >"$SEMPER_REPORTED"; test -n "$SEMPER_CHAT" && test "$SEMPER_BOT" = deploy`}, Job: "own"})
	for _, x := range m.runs("deploy") {
		if strings.Contains(x.Summary, "Done in") {
			t.Errorf("a second report: %v", x)
		}
	}
}

func TestACommandThatDoesNotStartSaysSo(t *testing.T) {
	m := newMine(t)
	code, _, errs := m.run("backup", localbot.RunOptions{Command: []string{"/nowhere/backup.sh"}})
	if runs := m.runs("backup"); code != 127 || !strings.Contains(errs, "could not start /nowhere/backup.sh") || len(runs) != 1 || !strings.HasPrefix(runs[0].Summary, "It did not start:") {
		t.Fatalf("code %d, %q, %v", code, errs, runs)
	}
}

func TestAScriptAsksAndWaits(t *testing.T) {
	m := newMine(t)
	type got struct {
		answer string
		err    error
	}
	res := make(chan got, 1)
	go func() {
		a, err := m.c.Script().Ask(context.Background(), localbot.AskOptions{Bot: "deploy", Question: "Ship version 12?", Options: []string{"Yes", "No"}, Within: time.Minute})
		res <- got{a, err}
	}()
	in := m.ask()
	if in.Title != "Ship version 12?" || in.DeadlineAt == nil {
		t.Errorf("the question = %v", in)
	}
	if _, err := m.client.AnswerAsk(context.Background(), connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: in.Id, ClientRequestId: "a1", Action: semperv1.AskAction_ASK_ACTION_CHOOSE, Values: []string{"Yes"}})); err != nil {
		t.Fatal(err)
	}
	select {
	case g := <-res:
		if g.err != nil || g.answer != "Yes" {
			t.Fatalf("answer = %q, %v", g.answer, g.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the answer never came")
	}
	if runs := m.runs("deploy"); len(runs) != 1 || runs[0].State != semperv1.RunState_RUN_STATE_SUCCEEDED {
		t.Errorf("runs = %v", runs)
	}
	// It read one answer, not what is written to it: its chat takes nothing.
	if c := m.chats("deploy"); len(c) != 1 || c[0].Writable {
		t.Errorf("its chat takes messages: %v", c)
	}
}

// An app asks, goes on, and picks the answer up later. Nothing of it runs
// between, or after, so nothing says "working" (DECISIONS 359).
func TestAnAppAsksAndComesBackLater(t *testing.T) {
	m := newMine(t)
	ctx := context.Background()
	over := func(when, words string) {
		t.Helper()
		eventually(t, "its run to be over "+when, func() bool {
			runs := m.runs("shop")
			return len(runs) > 0 && runs[0].State == semperv1.RunState_RUN_STATE_SUCCEEDED && strings.Contains(strings.Join(m.thread("shop"), "\n"), words)
		})
	}
	id, err := m.c.Script().Ask(ctx, localbot.AskOptions{Bot: "shop", Question: "Refund them?", Options: []string{"Yes", "No"}, NoWait: true})
	if err != nil {
		t.Fatal(err)
	}
	over("while the question waits", "Asked you, and went on.")
	m.answer(m.asking("Refund them?"), "Yes")
	items, err := m.c.WaitFor(ctx, "shop", "", 10*time.Second, io.Discard)
	if err != nil || len(items) != 1 || items[0].AskID != id || items[0].Text != "Yes" {
		t.Fatalf("items = %+v, %v", items, err)
	}
	over("once it has the answer", "Got your answer and went on.")

	// Decided in the app: the question goes, and nothing is left at work.
	if id, err = m.c.Script().Ask(ctx, localbot.AskOptions{Bot: "shop", Question: "Order boxes?", NoWait: true}); err != nil {
		t.Fatal(err)
	}
	m.asking("Order boxes?")
	if err := m.c.Close(ctx, "shop", id); err != nil {
		t.Fatal(err)
	}
	m.noAsk()
	over("after the take back", "Order boxes?")

	// Inside a run of its own the run says how it went, not this.
	chat, err := m.c.CheckIn(ctx, "shop", map[string]any{"job": "count"})
	if err != nil {
		t.Fatal(err)
	}
	m.send("shop", chat, "Count twice")
	if items, err := m.c.WaitFor(ctx, "shop", chat, 10*time.Second, io.Discard); err != nil || len(items) != 1 {
		t.Fatalf("items = %+v, %v", items, err)
	}
	if runs := m.runs("shop"); !slices.ContainsFunc(runs, func(r *semperv1.Run) bool { return r.State == semperv1.RunState_RUN_STATE_RUNNING }) {
		t.Errorf("the run it is in was ended: %v", runs)
	}
}

func TestAQuestionNobodyWaitsForEnds(t *testing.T) {
	m := newMine(t)
	if _, err := m.c.Script().Ask(context.Background(), localbot.AskOptions{Bot: "deploy", Question: "Ship it?", Within: time.Second}); !errors.Is(err, localbot.ErrNoAnswer) {
		t.Fatalf("err = %v", err)
	}
	m.noAsk()
	// Ctrl-C takes it back.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := m.c.Script().Ask(ctx, localbot.AskOptions{Bot: "deploy", Question: "Ship that?"})
		done <- err
	}()
	m.ask()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	m.noAsk()
}

func (m *mine) answer(in *semperv1.Interrupt, value string) {
	m.t.Helper()
	if _, err := m.client.AnswerAsk(context.Background(), connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: in.Id, ClientRequestId: "a-" + in.Id, Action: semperv1.AskAction_ASK_ACTION_CHOOSE, Values: []string{value}})); err != nil {
		m.t.Fatal(err)
	}
}

// asking is a question that waits, by its words.
func (m *mine) asking(question string) (got *semperv1.Interrupt) {
	m.t.Helper()
	waitFor(m.t, m.client, question, func(s *semperv1.GetSnapshotResponse) bool {
		i := slices.IndexFunc(s.Interrupts, func(in *semperv1.Interrupt) bool { return in.Title == question })
		if i >= 0 {
			got = s.Interrupts[i]
		}
		return i >= 0
	})
	return got
}

type asked struct {
	answer string
	err    error
}

func (m *mine) asks(ctx context.Context, o localbot.AskOptions) <-chan asked {
	res := make(chan asked, 1)
	go func() {
		a, err := m.c.Script().Ask(ctx, o)
		res <- asked{a, err}
	}()
	return res
}

func (m *mine) got(res <-chan asked, want string) {
	m.t.Helper()
	select {
	case g := <-res:
		if g.err != nil || g.answer != want {
			m.t.Fatalf("answer = %q, %v, want %q", g.answer, g.err, want)
		}
	case <-time.After(10 * time.Second):
		m.t.Fatalf("%q never came", want)
	}
}

// Two questions of one run each get their own answer (DECISIONS 357).
func TestTwoQuestionsAtOnce(t *testing.T) {
	m := newMine(t)
	chat, err := m.c.Script().CheckIn(context.Background(), "deploy", map[string]any{"job": "ship"})
	if err != nil {
		t.Fatal(err)
	}
	opts := []string{"Yes", "No"}
	one := m.asks(context.Background(), localbot.AskOptions{Bot: "deploy", Chat: chat, Question: "Ship the site?", Options: opts})
	two := m.asks(context.Background(), localbot.AskOptions{Bot: "deploy", Chat: chat, Question: "Ship the app?", Options: opts})
	site, app := m.asking("Ship the site?"), m.asking("Ship the app?")
	m.answer(app, "No")
	m.got(two, "No")
	m.answer(site, "Yes")
	m.got(one, "Yes")
}

// The connection breaks just as the answer goes out: who asks again has it.
func TestAnAnswerIsHeardAgain(t *testing.T) {
	m := newMine(t)
	ask, err := m.c.Script().Ask(context.Background(), localbot.AskOptions{Bot: "deploy", Question: "Ship it?", Options: []string{"Yes"}, NoWait: true})
	if err != nil {
		t.Fatal(err)
	}
	m.answer(m.ask(), "Yes")
	m.noAsk()
	for range 2 {
		if a, err := m.c.Script().Answer(context.Background(), "deploy", ask); err != nil || a.State != official.AskAnswered || a.Text != "Yes" {
			t.Fatalf("answer = %+v, %v", a, err)
		}
	}
	// Only its own question's, and only for the bot that asked.
	if _, err := m.c.Script().Answer(context.Background(), "other", ask); err == nil {
		t.Error("another bot read the answer")
	}
}

func TestAQuestionYouDismissEnds(t *testing.T) {
	m := newMine(t)
	res := m.asks(context.Background(), localbot.AskOptions{Bot: "deploy", Question: "Ship it?"})
	in := m.ask()
	if _, err := m.client.DismissInterrupt(context.Background(), connect.NewRequest(&semperv1.DismissInterruptRequest{InterruptId: in.Id})); err != nil {
		t.Fatal(err)
	}
	select {
	case g := <-res:
		if !errors.Is(g.err, localbot.ErrDismissed) {
			t.Errorf("%q, %v", g.answer, g.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("it waits for an answer that cannot come")
	}
}

// Semper restarts while a script waits: its question is still its own, to be
// answered or taken back.
func TestAQuestionOutlivesARestart(t *testing.T) {
	m := newMine(t)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	first := m.asks(context.Background(), localbot.AskOptions{Bot: "deploy", Question: "Ship the site?", Options: []string{"Yes"}})
	second := m.asks(ctx, localbot.AskOptions{Bot: "deploy", Question: "Ship the app?"})
	m.asking("Ship the site?")
	m.asking("Ship the app?")
	m.restart()
	m.answer(m.asking("Ship the site?"), "Yes")
	m.got(first, "Yes")
	stop()
	<-second
	m.noAsk()
}

// restart closes Semper and opens it again on the same data.
func (m *mine) restart() {
	m.t.Helper()
	at := time.Now()
	m.r.cancel()
	m.r.errc <- <-m.r.errc
	if took := time.Since(at); took >= shutTime { // a call hung, and held it back
		m.t.Errorf("Semper took %s to close", took)
	}
	m.r = start(m.t, filepath.Dir(m.r.db), nil)
	m.client = apiClient(m.r, signIn(m.t, m.r))
}

// A program that waits for words and is gone when they come loses nothing.
func TestWordsWaitForAProgramThatIsGone(t *testing.T) {
	m := newMine(t)
	chat, err := m.c.CheckIn(context.Background(), "triage", map[string]any{"run_title": "Sort"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, leave := context.WithCancel(context.Background())
	gone := make(chan error, 1)
	go func() {
		_, err := m.c.Call(ctx, "semper_answers", map[string]any{"agent": "triage", "chat": chat, "wait": 50})
		gone <- err
	}()
	time.Sleep(300 * time.Millisecond) // it waits now
	leave()
	if err := <-gone; err == nil {
		t.Fatal("the call went on")
	}
	time.Sleep(100 * time.Millisecond) // Semper hears of it
	m.send("triage", chat, "Close the old ones")
	eventually(t, "the words to wait", func() bool {
		w, err := m.c.Waits(context.Background(), "triage")
		return err == nil && len(w.Waiting) == 1
	})
	time.Sleep(200 * time.Millisecond)
	if items, err := m.c.Take(context.Background(), "triage", chat); err != nil || len(items) != 1 || items[0].Text != "Close the old ones" {
		t.Errorf("items = %v, %v", items, err)
	}
}

// A script and an agent share a name: what you write is for the agent.
func TestAScriptTakesNoWordsMeantForAnAgent(t *testing.T) {
	m := newMine(t)
	if _, err := m.c.CheckIn(context.Background(), "blog", map[string]any{"run_title": "Hello"}); err != nil {
		t.Fatal(err)
	}
	m.send("blog", "", "Write about spring")
	waits := func() []official.WaitingIn {
		w, err := m.c.Waits(context.Background(), "blog")
		if err != nil {
			t.Fatal(err)
		}
		return w.Waiting
	}
	eventually(t, "the words to wait", func() bool { return len(waits()) == 1 })
	m.run("blog", localbot.RunOptions{Command: []string{"/bin/sh", "-c", "echo built"}, Job: "build"})
	if w := waits(); len(w) != 1 || w[0].Chat != "" || w[0].Waiting != 1 {
		t.Fatalf("after the script ran = %+v", w)
	}
	items, err := m.c.Take(context.Background(), "blog", "")
	if err != nil || len(items) != 1 || items[0].Text != "Write about spring" {
		t.Errorf("the agent gets %v, %v", items, err)
	}
}

// A bot has one listener, and an answer a script comes back for is not its.
func TestOneListenerForABot(t *testing.T) {
	m := newMine(t)
	ctx, stop := context.WithCancel(context.Background())
	o := localbot.ListenOptions{Bot: "helper", Env: os.Environ(), Stderr: io.Discard, Command: []string{"/bin/cat"}}
	done := make(chan error, 1)
	go func() { done <- m.c.Listen(ctx, o) }()
	defer func() { stop(); <-done }()
	waitFor(t, m.client, "the bot to listen", func(s *semperv1.GetSnapshotResponse) bool {
		return slices.ContainsFunc(s.Bots, func(b *semperv1.Bot) bool { return b.BotKey == "local:helper" && b.Route == "listening" })
	})
	if err := m.c.Listen(context.Background(), o); err == nil || !strings.Contains(err.Error(), "helper listens already") {
		t.Fatalf("a second one: %v", err)
	}
	id, err := m.c.Script().Ask(context.Background(), localbot.AskOptions{Bot: "helper", Question: "Ship it?", Options: []string{"Yes"}, NoWait: true})
	if err != nil {
		t.Fatal(err)
	}
	m.answer(m.asking("Ship it?"), "Yes")
	eventually(t, "the answer to wait", func() bool {
		w, err := m.c.Waits(context.Background(), "helper")
		return err == nil && len(w.Waiting) == 1
	})
	time.Sleep(200 * time.Millisecond) // the listener heard the bell, and left it
	if a, err := m.c.Script().Answer(context.Background(), "helper", id); err != nil || a.State != official.AskAnswered || a.Text != "Yes" {
		t.Errorf("the script gets %+v, %v", a, err)
	}
	if runs := m.runs("helper"); slices.ContainsFunc(runs, func(r *semperv1.Run) bool { return r.Summary == "Nothing waited." }) {
		t.Errorf("runs = %v", runs)
	}
}

func TestACommandAnswersWhatYouWrite(t *testing.T) {
	m := newMine(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var errs words
	done := make(chan error, 1)
	go func() {
		done <- m.c.Listen(ctx, localbot.ListenOptions{Bot: "echo", Remember: true, Env: os.Environ(), Stderr: &errs,
			Command: []string{"/bin/sh", "-c", `echo "I read:"; echo; cat`}})
	}()
	var bot *semperv1.Bot
	waitFor(t, m.client, "the bot to listen", func(s *semperv1.GetSnapshotResponse) bool {
		for _, b := range s.Bots {
			if b.BotKey == "local:echo" && b.Route == "listening" {
				bot = b
				return true
			}
		}
		return false
	})
	if !strings.Contains(bot.Description, "at once") {
		t.Errorf("description = %q", bot.Description)
	}
	m.send("echo", "", "What is new?")
	answered := func(n int) *semperv1.Run {
		t.Helper()
		var got *semperv1.Run
		eventually(t, "an answer", func() bool {
			i := 0
			for _, x := range m.runs("echo") {
				if x.Summary == "I read:" && x.State == semperv1.RunState_RUN_STATE_SUCCEEDED {
					if i++; got == nil {
						got = x
					}
				}
			}
			return i == n
		})
		return got
	}
	first := answered(1)
	if c := m.chats("echo"); len(c) == 0 || !slices.ContainsFunc(c, func(c *semperv1.Chat) bool { return c.Id == first.ChatId && c.Writable }) {
		t.Errorf("its chat takes no messages: %v", c)
	}
	if first.ChatId == "" {
		t.Fatalf("no chat: %v", first)
	}
	// In the same chat, the command gets what was said before.
	m.send("echo", first.ChatId, "And now?")
	if second := answered(2); second.ChatId != first.ChatId {
		t.Errorf("another chat: %v", second)
	}
	got := strings.Join(m.thread("echo"), "\n---\n")
	for _, want := range []string{"I read:\n\nWhat is new?", "Our chat so far:\n\nMe: What is new?\n\nYou: I read:", "My new message:\n\nAnd now?"} {
		if !strings.Contains(got, want) {
			t.Errorf("the thread lacks %q:\n%s", want, got)
		}
	}
	cancel()
	<-done
	waitFor(t, m.client, "the bot to stop listening", func(s *semperv1.GetSnapshotResponse) bool {
		for _, b := range s.Bots {
			if b.BotKey == "local:echo" {
				return b.Route == "pickup"
			}
		}
		return false
	})
}

// agent is an MCP client on this computer, with `semper bot mcp` as its server.
func (m *mine) agent(c *localbot.Client, name string) *mcp.ClientSession {
	m.t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = c.ServeMCP(ctx, name, "test", inR, outW) }()
	s, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, &mcp.IOTransport{Reader: outR, Writer: inW}, nil)
	if err != nil {
		m.t.Fatal(err)
	}
	m.t.Cleanup(func() { s.Close(); cancel(); inW.Close(); outR.Close(); <-done })
	return s
}

func said(t *testing.T, s *mcp.ClientSession, tool string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

// Suggest tasks works for a command too: it has no tool to call, so it writes
// lines, and they land in Suggested.
func TestACommandSuggestsTasks(t *testing.T) {
	m := newMine(t)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- m.c.Listen(ctx, localbot.ListenOptions{Bot: "ideas", Env: os.Environ(), Stderr: io.Discard,
			Command: []string{"/bin/sh", "-c", `grep -q "on its own line as: Suggested:" && echo "Suggested: Fix the red tests - they hide new bugs"`}})
	}()
	defer func() { stop(); <-done }()
	waitFor(t, m.client, "the bot to listen", func(s *semperv1.GetSnapshotResponse) bool {
		return slices.ContainsFunc(s.Bots, func(b *semperv1.Bot) bool { return b.BotKey == "local:ideas" && b.Route == "listening" })
	})
	m.send("ideas", "", suggest.Prompt(true))
	waitFor(t, m.client, "its idea in Suggested", func(s *semperv1.GetSnapshotResponse) bool {
		return slices.ContainsFunc(s.Suggestions, func(x *semperv1.Suggestion) bool {
			return x.BotKey == "local:ideas" && x.Title == "Fix the red tests" && x.Why == "they hide new bugs"
		})
	})
}

func TestAnAgentOnThisComputerConnectsWithOneCommand(t *testing.T) {
	m := newMine(t)
	s := m.agent(m.c, "triage")
	if got := s.InitializeResult().Instructions; !strings.Contains(got, "You are triage in Semper.") || strings.Contains(got, "a short name for yourself") {
		t.Errorf("instructions: %s", got)
	}
	tools, err := s.ListTools(context.Background(), nil)
	if err != nil || len(tools.Tools) != 6 {
		t.Fatalf("tools = %v, %v", tools, err)
	}
	if got, bad := said(t, s, "semper_checkin", map[string]any{"run_title": "Sort the issues", "asked": "Sort them please"}); bad || !strings.Contains(got, "Checked in as triage") {
		t.Fatalf("check-in: %q", got)
	}
	// It names no chat: the one it checked in from.
	if got, bad := said(t, s, "semper_ask", map[string]any{"question": "Close the old ones?", "options": []string{"Yes", "No"}}); bad || !strings.Contains(got, "wait") || strings.Contains(got, "under Other") {
		t.Fatalf("ask: %q", got)
	}
	in := m.ask()
	waited := make(chan string, 1)
	go func() { got, _ := said(t, s, "semper_answers", map[string]any{"wait": 20}); waited <- got }()
	if _, err := m.client.AnswerAsk(context.Background(), connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: in.Id, ClientRequestId: "a1", Action: semperv1.AskAction_ASK_ACTION_CHOOSE, Values: []string{"No"}})); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-waited:
		if !strings.Contains(got, `("Close the old ones?"): No`) {
			t.Errorf("answers: %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the answer never came")
	}
	if got, bad := said(t, s, "semper_report", map[string]any{"status": "done", "summary": "Sorted 12 issues"}); bad || strings.Contains(got, "under Other") {
		t.Fatalf("report: %q", got)
	}
	if runs := m.runs("triage"); len(runs) != 1 || runs[0].Summary != "Sorted 12 issues" {
		t.Errorf("runs = %v", runs)
	}
	// An agent that sends null for its arguments is told, and goes on.
	if got, bad := said(t, s, "semper_answers", nil); bad || !strings.Contains(got, "Nothing waits for you") {
		t.Errorf("no arguments: %q", got)
	}
	// Semper is closed: the agent starts all the same, and is told to go on.
	closed := m.agent(localbot.New(filepath.Join(shortDir(t), "none.sock")), "")
	if tools, err := closed.ListTools(context.Background(), nil); err != nil || len(tools.Tools) != 6 {
		t.Fatalf("tools while closed = %v, %v", tools, err)
	}
	if got, bad := said(t, closed, "semper_checkin", map[string]any{"agent": "blog"}); !bad || !strings.Contains(got, "Go on with your work") {
		t.Errorf("closed: %q", got)
	}
}
