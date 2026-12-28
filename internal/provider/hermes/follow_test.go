package hermes

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// follow starts the adapter's live follow, as the daemon does, and returns
// the agents it said changed. It stops when the test ends.
func (e *env) follow() <-chan string {
	e.t.Helper()
	e.a.retryAfter = time.Millisecond
	changed := make(chan string, 64)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		e.a.Follow(ctx, func(botID string) { changed <- botID })
		close(done)
	}()
	e.t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			e.t.Error("Follow did not stop when its context ended")
		}
	})
	return changed
}

// waitChanged waits for the follower to say the agent changed.
func (e *env) waitChanged(changed <-chan string) {
	e.t.Helper()
	select {
	case id := <-changed:
		if id != botID {
			e.t.Fatalf("changed %q, want %q", id, botID)
		}
	case <-time.After(5 * time.Second):
		e.t.Fatal("the follower never said the agent changed")
	}
}

// waitFor polls a condition the follower's goroutine makes true.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func (a *Adapter) following(runID string) bool {
	for _, p := range a.all() {
		p.mu.Lock()
		r := p.runs[runID]
		on := r != nil && r.following
		p.mu.Unlock()
		if on {
			return true
		}
	}
	return false
}

func (a *Adapter) onlyRun() string {
	for _, p := range a.all() {
		p.mu.Lock()
		defer p.mu.Unlock()
		for id := range p.runs {
			return id
		}
	}
	return ""
}

func notes(facts []fact.Fact) []fact.Fact {
	var out []fact.Fact
	for _, f := range facts {
		if f.Kind == fact.SystemNote {
			out = append(out, f)
		}
	}
	return out
}

// TestFollowShowsAnApprovalAtOnce: Semper follows the run it started, so an
// approval reaches the poller as soon as Hermes publishes it, without
// waiting for the next read.
func TestFollowShowsAnApprovalAtOnce(t *testing.T) {
	e := newEnv(t)
	changed := e.follow()
	e.fetch()
	e.send("n1", "Please clean the build folder.")
	run := e.a.onlyRun()
	waitFor(t, "the run is followed", func() bool { return e.a.following(run) && e.m.Streams() == 1 })

	e.clock.Add(3 * time.Second)
	e.m.Tick() // Hermes's agent reaches the approval; Semper reads nothing
	e.waitChanged(changed)

	as := asks(e.fetch())
	if len(as) != 1 || !as[0].Open || as[0].Kind != fact.AskPermission {
		t.Fatalf("asks = %+v, want the open approval", as)
	}
	// Approve: Hermes settles it and finishes; the stream ends with the run.
	if err := answer(e, as[0], "ask:"+as[0].RunID+":"+as[0].RequestID, provider.AnswerApprove, nil, ""); err != nil {
		t.Fatal(err)
	}
	e.waitChanged(changed)
	waitFor(t, "following stops when the run closes", func() bool { return !e.a.following(run) && e.m.Streams() == 0 })
	if got := texts(e.fetch()); !strings.Contains(got, "Rebuilt.") {
		t.Errorf("thread = %q", got)
	}
}

// TestAFailedRunSaysWhy: Hermes's run status has no error text; only the
// run.failed event does. Semper records it, and the note closes the run.
func TestAFailedRunSaysWhy(t *testing.T) {
	e := newEnv(t)
	changed := e.follow()
	e.fetch()
	e.send("n1", "Please fail this one.")
	run := e.a.onlyRun()
	waitFor(t, "the run is followed", func() bool { return e.a.following(run) })

	e.clock.Add(3 * time.Second)
	e.m.Tick()
	e.waitChanged(changed)
	waitFor(t, "following stops", func() bool { return !e.a.following(run) })

	var end *fact.Fact
	for _, f := range notes(e.fetch()) {
		if strings.HasPrefix(f.EntryID, "end:") {
			f := f
			end = &f
		}
	}
	if end == nil || end.Text != "Run failed: The model provider timed out after 3 retries." || !end.TurnEnded || end.AtSource != fact.AtEntry {
		t.Fatalf("end = %+v, want Hermes's reason, at Hermes's time, ending the turn", end)
	}
	// Read again: the same entry is not returned twice.
	for _, f := range e.fetch() {
		if f.EntryID == end.EntryID {
			t.Errorf("the run's end came back again")
		}
	}
}

// TestALostStreamFallsBackToReads: when Hermes drops the run's stream and no
// longer has it, Semper stops following, reads at once, and from then on
// learns the run's end only from reads. A failure then says Semper does not
// know why, instead of guessing.
func TestALostStreamFallsBackToReads(t *testing.T) {
	e := newEnv(t)
	changed := e.follow()
	e.fetch()
	e.send("n1", "Please fail this one.")
	run := e.a.onlyRun()
	waitFor(t, "the run is followed", func() bool { return e.a.following(run) })

	e.m.SweepStreams() // Hermes forgets the run's transport
	e.waitChanged(changed)
	waitFor(t, "following stops", func() bool { return !e.a.following(run) })

	e.clock.Add(3 * time.Second)
	facts := e.fetch() // the read finds the run failed
	var got []string
	for _, f := range notes(facts) {
		got = append(got, f.Text)
	}
	want := "Run failed. Semper lost its live view of this run, so it does not know why."
	if !strings.Contains(strings.Join(got, " | "), want) {
		t.Errorf("notes = %q, want %q", got, want)
	}
	if e.a.following(run) || e.m.Streams() != 0 {
		t.Errorf("a lost run is followed again")
	}
}

// TestADroppedStreamResumesWhereItStopped: a dropped connection is opened
// again with Last-Event-ID, so the events after the drop still arrive, once.
func TestADroppedStreamResumesWhereItStopped(t *testing.T) {
	e := newEnv(t)
	changed := e.follow()
	e.fetch()
	e.send("n1", "Please clean the build folder.")
	run := e.a.onlyRun()
	waitFor(t, "the run is followed", func() bool { return e.m.Streams() == 1 })
	e.clock.Add(3 * time.Second)
	e.m.Tick() // tool.started (seq 0) and approval.request (seq 1)
	e.waitChanged(changed)
	as := asks(e.fetch())
	if len(as) != 1 || !as[0].Open {
		t.Fatalf("asks = %+v, want the open approval", as)
	}

	e.m.DropStreams()
	waitFor(t, "the stream is open again", func() bool { return e.m.Reconnects() >= 1 && e.m.Streams() == 1 })
	if last := e.m.LastEventIDs(); last[len(last)-1] != "1" {
		t.Errorf("Last-Event-ID sent = %q, want 1 on the reconnect", last)
	}
	if err := answer(e, as[0], "ask:"+as[0].RunID+":"+as[0].RequestID, provider.AnswerDeny, nil, ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the run's end arrives on the new stream", func() bool { return !e.a.following(run) && e.m.Streams() == 0 })
	if got := asks(e.fetch()); len(got) != 1 || got[0].Status != "denied" {
		t.Errorf("after deny: %+v", got)
	}
}

// TestFollowPicksUpRunsStartedBeforeIt: runs Semper started before Follow
// ran (the daemon starts it beside the poller) are followed too.
func TestFollowPicksUpRunsStartedBeforeIt(t *testing.T) {
	e := newEnv(t)
	e.fetch()
	e.send("n1", "Please clean the build folder.")
	run := e.a.onlyRun()
	e.follow()
	waitFor(t, "the run is followed", func() bool { return e.a.following(run) })
}

// TestADenyStaysDeniedWhenAReadComesFirst: Hermes settles the prompt while it
// handles the answer, and its live event can wake a read before Semper's call
// returns. That read must not call the prompt "settled somewhere Semper
// cannot see": Semper sent the answer, so it shows as denied.
func TestADenyStaysDeniedWhenAReadComesFirst(t *testing.T) {
	e := newEnv(t)
	e.fetch()
	e.send("n1", "Please clean the build folder.")
	e.clock.Add(3 * time.Second)
	e.m.Tick()
	as := asks(e.fetch())
	if len(as) != 1 || !as[0].Open {
		t.Fatalf("asks = %+v, want the open approval", as)
	}
	release := e.m.HoldAnswers()
	done := make(chan error, 1)
	go func() { done <- answer(e, as[0], "ask:"+as[0].RunID+":"+as[0].RequestID, provider.AnswerDeny, nil, "") }()
	waitFor(t, "Hermes applied the answer", func() bool { return e.m.HeldAnswers() == 1 })
	for _, a := range asks(e.fetch()) { // the read a live event wakes, while the call is out
		if a.Status == "settled" {
			t.Errorf("read during the call: status %q, want it still waiting on Semper's answer", a.Status)
		}
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	e.clock.Add(time.Second)
	got := asks(e.fetch())
	if len(got) != 1 || got[0].Status != "denied" {
		for _, g := range got {
			t.Logf("ask: status=%q open=%v", g.Status, g.Open)
		}
		t.Errorf("after the deny returned: %d asks, want one denied", len(got))
	}
}
