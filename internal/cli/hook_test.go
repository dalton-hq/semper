package cli

import (
	"context"
	"strings"
	"testing"
	"time"
)

func runHook(t *testing.T, home string, args ...string) (string, error) {
	t.Helper()
	r := newCLIRun()
	err := Execute(context.Background(), append([]string{"hook"}, args...), r.deps(home))
	return r.out.String(), err
}

func TestHookAddListPauseRemove(t *testing.T) {
	home := shortHome(t)
	serveMock(t, home)

	out, err := runHook(t, home, "list")
	if err != nil || !strings.Contains(out, "No hooks yet") {
		t.Fatalf("list = %q, %v", out, err)
	}
	// The demo agents arrive with the first roster read.
	deadline := time.Now().Add(10 * time.Second)
	for {
		out, err = runHook(t, home, "add", "--name", "Customer email", "--agent", "hermes:hermes-agent", "--mailbox", "you@example.org",
			"--from", "acme.com", "--note", "Answer the customer.")
		if err == nil || !strings.Contains(err.Error(), "not in Semper") || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if !strings.Contains(out, "Added the hook Customer email") || !strings.Contains(out, "It is off") {
		t.Errorf("add said %q", out)
	}
	if _, err := runHook(t, home, "add", "--name", "Everyone", "--agent", "hermes:hermes-agent", "--mailbox", "you@example.org", "--from", "gmail.com"); err == nil ||
		!strings.Contains(err.Error(), "Many people use gmail.com") {
		t.Errorf("a free-mail domain: %v", err)
	}
	out, err = runHook(t, home, "add", "--name", "Stripe receipts", "--agent", "hermes:hermes-agent", "--webhook")
	if err != nil || !strings.Contains(out, "Secret: whsec_") || !strings.Contains(out, "/hooks/hook_") {
		t.Fatalf("add a webhook = %q, %v", out, err)
	}

	out, err = runHook(t, home, "list")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Customer email, off", "Email to you@example.org from acme.com to hermes:hermes-agent.",
		"Never fired. The next 3 matches wait for your click.", "Stripe receipts, off", "Posts go to http://127.0.0.1:"} {
		if !strings.Contains(out, want) {
			t.Errorf("list %q lacks %q", out, want)
		}
	}
	if strings.Contains(out, "whsec_") {
		t.Error("list shows a secret")
	}

	out, err = runHook(t, home, "pause", "Customer email")
	if err != nil || !strings.Contains(out, "Paused Customer email.") {
		t.Errorf("pause = %q, %v", out, err)
	}
	if out, err = runHook(t, home, "pause", "--all"); err != nil || !strings.Contains(out, "Paused every hook") {
		t.Errorf("pause --all = %q, %v", out, err)
	}
	out, err = runHook(t, home, "rm", "Stripe receipts")
	if err != nil || !strings.Contains(out, "Removed the hook Stripe receipts.") {
		t.Errorf("rm = %q, %v", out, err)
	}
	if _, err := runHook(t, home, "rm", "nope"); err == nil || !strings.Contains(err.Error(), "There is no hook nope") {
		t.Errorf("rm nope = %v", err)
	}
}
