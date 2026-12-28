package claude

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// working sends a message the agent has not answered yet, so the session of
// Semper's conversation is running (the mock answers after ReplyAfter).
func working(t *testing.T, e *env) string {
	t.Helper()
	e.send("n1", "Write the release notes.")
	ids := e.m.Sessions(agentID)
	return ids[len(ids)-1]
}

// TestStopInterruptsTheWorkingSession: Stop sends one user.interrupt to the
// session that works now (CLAUDE_API 1.8, DECISIONS 102). The agent stops,
// its turn ends, and the thread says so.
func TestStopInterruptsTheWorkingSession(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	sid := working(t, e)
	e.fetch()

	ran, err := e.a.StopRun(ctx, agentID)
	if err != nil || !ran {
		t.Fatalf("StopRun = %v, %v", ran, err)
	}
	if got := e.m.Interrupts; !slices.Equal(got, []string{sid}) {
		t.Errorf("interrupts = %v, want one to %s", got, sid)
	}
	bots, err := e.a.ListBots(ctx)
	if err != nil || bots[0].Running {
		t.Errorf("after Stop the agent still works: %+v, %v", bots, err)
	}
	// The agent never answers the message it was stopped on.
	e.clock.Add(time.Minute)
	got := texts(e.fetch())
	if !strings.Contains(got, "Stopped.") || strings.Contains(got, "Mock Claude read") {
		t.Errorf("thread after Stop = %q", got)
	}
}

// TestStopWithNothingWorkingSendsNothing: an idle agent has nothing to stop,
// and Semper says so ("Nothing was running.") without calling Claude to send.
func TestStopWithNothingWorkingSendsNothing(t *testing.T) {
	e := newEnv(t)
	e.m.AddSession("sesn_01idle", agentID, "chat", "")
	ran, err := e.a.StopRun(context.Background(), agentID)
	if err != nil || ran {
		t.Fatalf("StopRun = %v, %v, want false, nil", ran, err)
	}
	if len(e.m.Interrupts) != 0 {
		t.Errorf("interrupts = %v", e.m.Interrupts)
	}
}

// TestStopInterruptsEveryWorkingSessionOfThatAgentOnly: an agent's thread
// shows all its sessions, so Stop stops each one that works: Semper's own and a
// scheduled one. An idle session and another agent's session are left alone.
func TestStopInterruptsEveryWorkingSessionOfThatAgentOnly(t *testing.T) {
	e := newEnv(t)
	e.m.AddAgent("agent_01other", "Other", "")
	e.m.AddSession("sesn_01idle", agentID, "chat", "")
	e.m.AddSession("sesn_01night", agentID, "Nightly build", "depl_01nightly")
	e.m.SetStatus("sesn_01night", "rescheduling")
	e.m.AddSession("sesn_01others", "agent_01other", "chat", "")
	e.m.SetStatus("sesn_01others", "running")
	conv := working(t, e)

	ran, err := e.a.StopRun(context.Background(), agentID)
	if err != nil || !ran {
		t.Fatalf("StopRun = %v, %v", ran, err)
	}
	got, want := slices.Clone(e.m.Interrupts), []string{"sesn_01night", conv}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("interrupts = %v, want %v", got, want)
	}
}

// TestAnUnclearStopIsNeverSentAgain: Claude takes no idempotency key and the
// interrupt may have landed, so an unclear answer is unknown (not refused),
// and Semper does not send it again.
func TestAnUnclearStopIsNeverSentAgain(t *testing.T) {
	e := newEnv(t)
	working(t, e)
	e.m.LoseNextInterrupt()
	_, err := e.a.StopRun(context.Background(), agentID)
	if err == nil || errors.Is(err, provider.ErrRefused) || errors.Is(err, provider.ErrNotImplemented) || errors.Is(err, provider.ErrAuthExpired) {
		t.Fatalf("a lost answer = %v, want unknown", err)
	}
	if len(e.m.Interrupts) != 1 {
		t.Errorf("interrupts = %v, want exactly one", e.m.Interrupts)
	}
}

// TestStopRefusalsChangedNothing: what Claude refuses, and a read that failed
// before anything was sent, end as refused in words: safe to try again.
func TestStopRefusalsChangedNothing(t *testing.T) {
	ctx := context.Background()
	for _, tt := range []struct {
		name  string
		fail  func(e *env)
		want  error
		words string
	}{
		{"the read of the sessions failed", func(e *env) { e.m.FailNext(500) }, provider.ErrRefused, "stopped nothing"},
		{"the session is gone", func(e *env) { e.m.FailNextInterrupt(404) }, provider.ErrRefused, "Claude no longer has this session"},
		{"Claude refused the event", func(e *env) { e.m.FailNextInterrupt(400) }, provider.ErrRefused, "Claude refused"},
		{"too many calls", func(e *env) { e.m.FailNextInterrupt(429) }, provider.ErrRefused, "slow down"},
		{"the key was refused", func(e *env) { e.m.FailNextInterrupt(401) }, provider.ErrAuthExpired, ""},
		{"the key was refused at the read", func(e *env) { e.m.FailNext(403) }, provider.ErrAuthExpired, ""},
	} {
		e := newEnv(t)
		working(t, e)
		tt.fail(e)
		_, err := e.a.StopRun(ctx, agentID)
		if !errors.Is(err, tt.want) || !strings.Contains(err.Error(), tt.words) {
			t.Errorf("%s: err = %v, want %v with %q", tt.name, err, tt.want, tt.words)
		}
		if len(e.m.Interrupts) != 0 {
			t.Errorf("%s: Claude took an interrupt: %v", tt.name, e.m.Interrupts)
		}
	}
}

// TestStopCapability: Claude agents offer Stop, like Grok Bot's.
func TestStopCapability(t *testing.T) {
	a := newEnv(t).a
	if !a.Capabilities().Stop {
		t.Error("Stop is off")
	}
	var _ provider.Stopper = a
}
