package cli

import (
	"context"
	"strings"
	"testing"
	"time"
)

func runAsk(t *testing.T, home string, args ...string) (string, error) {
	t.Helper()
	r := newCLIRun()
	err := Execute(context.Background(), append([]string{"ask"}, args...), r.deps(home))
	return r.out.String(), err
}

func TestAskAnswersFromWhatSemperHasSeen(t *testing.T) {
	home := shortHome(t)
	serveMock(t, home)
	// The demo night arrives with the first reads: about 3 s alone, longer
	// beside every other package under -race, so the wait is generous.
	var out string
	var err error
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		out, err = runAsk(t, home, "what", "needs", "me?")
		if err != nil || strings.Contains(out, "planner") {
			break
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Needs you now", "planner: Waits for you: The design review and the call with Dana overlap at 15:00.", "From ",
		"Answers in words need a model: set one up in Settings, Ask Semper."} {
		if !strings.Contains(out, want) {
			t.Errorf("ask said %q, want %q in it", out, want)
		}
	}
	if out, err = runAsk(t, home, "tell me a joke"); err != nil || !strings.Contains(out, "It cannot answer this from what it has seen.") {
		t.Errorf("a joke = %q, %v", out, err)
	}
}

func TestAskNeedsAQuestionAndADaemon(t *testing.T) {
	home := shortHome(t)
	if _, err := runAsk(t, home); err == nil || err.Error() != `Ask a question, such as semper ask "who is stuck?"` {
		t.Errorf("no question = %v", err)
	}
	if _, err := runAsk(t, home, "who is stuck?"); err == nil || err.Error() != "Semper is not running. Start it with semper serve." {
		t.Errorf("no daemon = %v", err)
	}
}

func TestAskWithTheFakeModelAnswersInWordsWithSources(t *testing.T) {
	home := shortHome(t)
	serveMock(t, home, "--ask-model-fake")
	var out string
	var err error
	// The demo night arrives with the first reads; the fake model searches it.
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		out, err = runAsk(t, home, "what", "about", "the", "nightly", "build?")
		if err != nil || strings.Contains(out, "From:") {
			break
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"worked on it", "From:\n  ", "Answered by fake-model on this computer from what Semper has read. About "} {
		if !strings.Contains(out, want) {
			t.Errorf("ask said %q, want %q in it", out, want)
		}
	}
}
