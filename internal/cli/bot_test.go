package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/kept"
	"github.com/dalton-hq/semper/internal/localbot"
	"github.com/dalton-hq/semper/internal/official"
)

// runBot runs semper bot as a person types it, or as a script with env.
func runBot(t *testing.T, home, stdin string, env map[string]string, args ...string) (out, errs string, err error) {
	t.Helper()
	return runBotUntil(t, home, stdin, "", env, args...)
}

// openUntil is an input that ends once out has the words, as an agent keeps
// its end open until it has its answer.
type openUntil struct {
	out  *syncBuffer
	want string
}

func (o openUntil) Read([]byte) (int, error) {
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end) && !strings.Contains(o.out.String(), o.want); {
		time.Sleep(5 * time.Millisecond)
	}
	return 0, io.EOF
}

// runBotUntil is runBot whose stdin ends once it said want.
func runBotUntil(t *testing.T, home, stdin, want string, env map[string]string, args ...string) (out, errs string, err error) {
	t.Helper()
	r := newCLIRun()
	d := r.deps(home)
	if stdin != "" {
		d.Stdin = io.MultiReader(strings.NewReader(stdin), openUntil{r.out, want})
	}
	get := d.Getenv
	d.Getenv = func(k string) string {
		if v, ok := env[k]; ok {
			return v
		}
		return get(k)
	}
	err = Execute(context.Background(), append([]string{"bot"}, args...), d)
	return r.out.String(), r.errOut.String(), err
}

func TestBotFromTheTerminal(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("needs a shell")
	}
	home := shortHome(t)
	serveMock(t, home)

	out, errs, err := runBot(t, home, "", nil, "run", "Backup", "--job", "Nightly", "--", "/bin/sh", "-c", "echo 'All 12 files'")
	if err != nil || out != "All 12 files\n" || errs != "" {
		t.Fatalf("run = %q, %q, %v", out, errs, err)
	}
	var exit Exit
	if _, _, err := runBot(t, home, "", nil, "run", "backup", "--", "/bin/sh", "-c", "exit 4"); !errors.As(err, &exit) || exit != 4 {
		t.Fatalf("its exit code: %v", err)
	}
	var ended Ended
	if _, _, err := runBot(t, home, "", nil, "run", "backup", "--", "/bin/sh", "-c", "kill -TERM $$"); !errors.As(err, &ended) || ended.ExitCode() != 143 {
		t.Fatalf("the signal that ended it: %v", err)
	}
	if out, errs, err := runBot(t, home, "Two lines\nof them", nil, "report", "blog", "Posted it", "--link", "https://example.com/a", "--details", "-"); err != nil || out+errs != "" {
		t.Fatalf("report = %q, %q, %v", out, errs, err)
	}
	if _, _, err := runBot(t, home, "", nil, "report", "blog", "Posted it", "--link", "ftp://example.com"); err == nil || !strings.Contains(err.Error(), "http or https") {
		t.Errorf("a bad link: %v", err)
	}
	if _, errs, err := runBot(t, home, "", nil, "ask", "blog", "Post it?", "--within", "1s"); !errors.As(err, &exit) || exit != ExitNoAnswer || !strings.Contains(errs, "nobody answered in time") {
		t.Errorf("no answer: %q, %v", errs, err)
	}
	out, _, err = runBot(t, home, "", nil, "ask", "blog", "Post it?", "--no-wait")
	if err != nil || !strings.HasPrefix(out, "ask_") {
		t.Errorf("--no-wait = %q, %v", out, err)
	}
	// An app that asked and went on takes it back, once it is decided elsewhere.
	id := strings.TrimSpace(out)
	for range 2 { // twice is as good as once
		if out, _, err := runBot(t, home, "", nil, "take-back", "blog", id); err != nil || out != "" {
			t.Errorf("take-back = %q, %v", out, err)
		}
	}
	if _, _, err := runBot(t, home, "", nil, "take-back", "blog", "ask_made_up"); err == nil || !strings.Contains(err.Error(), "ask_made_up") {
		t.Errorf("take-back of nothing: %v", err)
	}
	if out, _, err := runBot(t, home, "", nil, "answers", "blog", "--json"); err != nil || strings.TrimSpace(out) != "[]" {
		t.Errorf("answers = %q, %v", out, err)
	}
	// Inside semper bot run nothing needs the name, and the run says itself how it went.
	said := t.TempDir() + "/said"
	chat, err := localbot.New(home+"/semper.sock").CheckIn(context.Background(), "blog", map[string]any{"job": "write"})
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{localbot.EnvBot: "blog", localbot.EnvChat: chat, localbot.EnvReported: said}
	if _, _, err := runBot(t, home, "", env, "report", "Wrote two posts"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(said); string(b) != "done" {
		t.Errorf("the run was not told: %q", b)
	}
	// A report for another bot, or for a job of its own, is not that run's.
	said = t.TempDir() + "/said"
	env = map[string]string{localbot.EnvBot: "blog", localbot.EnvChat: chat, localbot.EnvReported: said}
	for _, args := range [][]string{{"report", "news", "Sent it"}, {"report", "Counted", "--job", "Count"}} {
		if _, _, err := runBot(t, home, "", env, args...); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(said); err == nil {
			t.Errorf("%q ended the run it was in", args)
		}
	}
	// An agent starts it and speaks MCP over stdin and stdout.
	out, _, err = runBotUntil(t, home, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/list"}
`, `"id":2`, nil, "mcp", "triage")
	if err != nil || !strings.Contains(out, "You are triage in Semper") || !strings.Contains(out, "semper_report") {
		t.Errorf("mcp = %q, %v", out, err)
	}
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if !json.Valid([]byte(l)) {
			t.Errorf("not a message: %q", l)
		}
	}
}

// An app that waited for answers and died takes none with it: the next one
// that asks gets them.
func TestAnswersStopWaitingForAnAppThatIsGone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not tell who still reads")
	}
	home := shortHome(t)
	serveMock(t, home)
	if _, _, err := runBot(t, home, "", nil, "report", "shop", "Opened"); err != nil {
		t.Fatal(err)
	}
	app, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	d := newCLIRun().deps(home)
	d.Stdout = out
	ended := make(chan error, 1)
	go func() {
		ended <- Execute(context.Background(), []string{"bot", "answers", "shop", "--json", "--wait", "1m"}, d)
	}()
	select {
	case err := <-ended:
		t.Fatalf("it did not wait: %v", err)
	case <-time.After(1500 * time.Millisecond): // the app still reads
	}
	app.Close()
	select {
	case err := <-ended:
		var e Ended
		if !errors.As(err, &e) {
			t.Errorf("it ended with %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("it waits on, and would take the next answer with it")
	}
}

// Printed as plain text, an approval's answer still says what it was for.
func TestAnswersPrintWhatWasApproved(t *testing.T) {
	var out strings.Builder
	printAnswers(&out, []localbot.Item{
		{Item: official.Item{Kind: "message", Text: "Start with GitHub"}},
		{Item: official.Item{Kind: "answer", Decision: "approved", Question: "Send the invoice", Details: "To: dana@example.com\nHi Dana", Text: "I approved this in Semper: “Send the invoice”."}},
	})
	if want := "Start with GitHub\nI approved this in Semper: “Send the invoice”.\nDetails:\n> To: dana@example.com\n> Hi Dana\n"; out.String() != want {
		t.Errorf("printed %q, want %q", out.String(), want)
	}
}

func TestBotSaysWhatToType(t *testing.T) {
	home := shortHome(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"run", "backup", "./backup.sh"}, "put the command after two dashes: semper bot run blog -- ./blog.sh"},
		{[]string{"listen", "--", "cat"}, "semper bot listen blog -- ./blog.sh"},
		{[]string{"run", "My Bot", "--", "true"}, `"My Bot" cannot be a bot's name`},
		{[]string{"ask", "Ship it?"}, "Give the bot's name and the question"},
		{[]string{"report", "blog", " "}, "Say what happened."},
		{[]string{"report", "blog", "x", "--failed", "--blocked"}, "Say one of"},
		{[]string{"report", "blog", "x", "--link", "ftp://example.com"}, "http or https"}, // said now, not when Semper opens
		{[]string{"ask", "blog", "x"}, "Semper is not running."},
		{[]string{"mcp", "a b"}, "cannot be a bot's name"},
	} {
		if _, _, err := runBot(t, home, "", nil, c.args...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("semper bot %q: %v, want %q", c.args, err, c.want)
		}
	}
	began := time.Now()
	out, errs, err := runBot(t, home, "", nil, "run", "backup", "--", "/bin/sh", "-c", "echo ok")
	if err != nil || out != "ok\n" || errs != "" || time.Since(began) > 5*time.Second {
		t.Errorf("with Semper closed: %q, %q, %v", out, errs, err)
	}
}

// keptIn is what waits in a home for Semper, oldest first.
func keptIn(t *testing.T, home string) (reps []kept.Report) {
	t.Helper()
	dir := filepath.Join(home, kept.Dir)
	entries, _, err := kept.List(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		r, err := kept.Read(dir, e)
		if err != nil {
			t.Fatal(err)
		}
		reps = append(reps, r)
	}
	return reps
}

// With Semper closed a report waits: a script that stops at the first error
// goes on, and nothing is lost.
func TestReportsWaitWhileSemperIsClosed(t *testing.T) {
	home := shortHome(t)
	if out, errs, err := runBot(t, home, "one\ntwo", nil, "report", "Blog", "Posted it", "--link", "https://example.com/a", "--details", "-"); err != nil || out+errs != "" {
		t.Fatalf("%q, %q, %v", out, errs, err)
	}
	got := keptIn(t, home)
	if len(got) != 1 || got[0].Bot != "blog" || got[0].Job != "Reports" || got[0].Run != "" || got[0].Status != "done" || got[0].Details != "one\ntwo" || len(got[0].Links) != 1 {
		t.Fatalf("%+v", got)
	}

	// Inside semper bot run it is that run's, and the run adds no second one.
	said := filepath.Join(t.TempDir(), "said")
	run := kept.Report{Run: kept.NewID(), Bot: "backup", Job: "Nightly", StartedMS: 5}
	self, _ := json.Marshal(run)
	env := map[string]string{localbot.EnvBot: "backup", localbot.EnvChat: "", localbot.EnvRun: string(self), localbot.EnvReported: said}
	if _, _, err := runBot(t, home, "", env, "report", "Disk is full", "--failed"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(said); string(b) != "failed" {
		t.Errorf("the run was not told: %q", b)
	}
	// One for another bot or another job is not.
	for _, args := range [][]string{{"report", "news", "Sent it"}, {"report", "Counted", "--job", "Count"}} {
		if _, _, err := runBot(t, home, "", env, args...); err != nil {
			t.Fatal(err)
		}
	}
	runs := map[string]kept.Report{}
	for _, r := range keptIn(t, home) {
		runs[r.Summary] = r
	}
	if r := runs["Disk is full"]; r.Run != run.Run || r.ID == run.Run || r.Job != "Nightly" || r.StartedMS != 5 || r.Status != "failed" {
		t.Errorf("%+v", r)
	}
	if r := runs["Sent it"]; r.Run != "" || r.Bot != "news" {
		t.Errorf("%+v", r)
	}
	if r := runs["Counted"]; r.Run != "" || r.Job != "Count" || r.Bot != "backup" {
		t.Errorf("%+v", r)
	}
}

// A home nobody can write to: the report says that it is lost, and why.
func TestAReportThatCannotWaitSaysSo(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs a folder this user cannot write to")
	}
	home := shortHome(t)
	if err := os.Mkdir(home, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(home, 0o700) })
	_, _, err := runBot(t, home, "", nil, "report", "blog", "Posted it")
	if want := "Semper is closed. This could not be kept for later: permission denied. Open Semper, then try again."; err == nil || err.Error() != want {
		t.Errorf("%v", err)
	}
}
