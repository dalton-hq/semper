package daemon

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/poller"
	"github.com/dalton-hq/semper/internal/provider/claude/claudemock"
	"github.com/dalton-hq/semper/internal/provider/hermes/hermesmock"
)

func keepGoingOf(s *semperv1.GetSnapshotResponse, botKey string) *semperv1.KeepGoing {
	for _, k := range s.KeepGoing {
		if k.BotKey == botKey {
			return k
		}
	}
	return nil
}

// rosterMax is the longest wait between two reads of the agent list:
// poller.RosterEvery with its +20% jitter.
var rosterMax = poller.RosterEvery * 6 / 5

// replyWithin is how long the mock takes, at most, to answer a send and
// close its run: about 4 s seen, under -race and load.
const replyWithin = 15 * time.Second

func botRunning(s *semperv1.GetSnapshotResponse, botKey string) bool {
	for _, b := range s.Bots {
		if b.BotKey == botKey {
			return b.Running
		}
	}
	return false
}

func runClosed(ctx context.Context, client semperv1connect.SemperServiceClient, runID string) bool {
	if runID == "" {
		return false
	}
	run, err := client.GetRun(ctx, connect.NewRequest(&semperv1.GetRunRequest{RunId: runID}))
	if err != nil {
		return false
	}
	switch run.Msg.Run.State {
	case semperv1.RunState_RUN_STATE_SUCCEEDED, semperv1.RunState_RUN_STATE_FAILED, semperv1.RunState_RUN_STATE_SETTLED:
		return true
	}
	return false
}

// planAfterIdle waits for Keep going's next plan once the run it waits on
// has closed, and checks how it came. The agent's "running" flag comes from
// the agent list, read every poller.RosterEvery with 20% jitter, and Keep
// going starts nothing while that flag says running. So the plan follows the
// first list read after the run closed that says the agent is idle. Each
// part is checked on its own, so a slow test never hides a real fault:
//   - the run closes within replyWithin (the mock answered),
//   - a read says idle within rosterMax of the close (the poller kept time),
//   - the plan comes within a second of that read (no missed wake-up).
//
// The deadline is replyWithin, rosterMax and that second: not a guess.
func planAfterIdle(t *testing.T, client semperv1connect.SemperServiceClient, botKey, what string,
	closed, planned func(*semperv1.GetSnapshotResponse) bool) *semperv1.GetSnapshotResponse {
	t.Helper()
	ctx := context.Background()
	start := time.Now()
	var closedAt, idleAt time.Time
	since := func(at time.Time) time.Duration { return at.Sub(start).Round(10 * time.Millisecond) }
	for {
		snap, err := client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		s, now := snap.Msg, time.Now()
		if closedAt.IsZero() && closed(s) {
			closedAt = now
		}
		if !closedAt.IsZero() && idleAt.IsZero() && !botRunning(s, botKey) {
			idleAt = now
		}
		if planned(s) {
			switch {
			case closedAt.IsZero() || idleAt.IsZero():
				t.Fatalf("%s: planned at +%v before the run closed (%v) and the agent was idle (%v)", what, since(now), since(closedAt), since(idleAt))
			case now.Sub(idleAt) > time.Second:
				t.Fatalf("%s: a missed wake-up: the list said idle at +%v, the plan came at +%v", what, since(idleAt), since(now))
			case idleAt.Sub(closedAt) > rosterMax+time.Second:
				t.Fatalf("%s: the poller fell behind: the run closed at +%v, the list said idle only at +%v (a read is due every %v)",
					what, since(closedAt), since(idleAt), rosterMax)
			}
			t.Logf("%s: run closed +%v, idle +%v, planned +%v", what, since(closedAt), since(idleAt), since(now))
			return s
		}
		switch {
		case closedAt.IsZero() && now.Sub(start) > replyWithin:
			t.Fatalf("%s: the run did not close within %v", what, replyWithin)
		case !closedAt.IsZero() && idleAt.IsZero() && now.Sub(closedAt) > rosterMax+time.Second:
			t.Fatalf("%s: the poller fell behind: the run closed at +%v, no list read said idle by +%v (one is due every %v)",
				what, since(closedAt), since(now), rosterMax)
		case !idleAt.IsZero() && now.Sub(idleAt) > time.Second:
			t.Fatalf("%s: a missed wake-up: the list said idle at +%v, no plan by +%v", what, since(idleAt), since(now))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// wakeArmed checks the timers reactor has a wake for the planned step, no
// later than its due time: without one the plan would never start.
func wakeArmed(t *testing.T, db, provider, botID string, step *semperv1.KeepGoingStep) {
	t.Helper()
	d, err := sql.Open("sqlite", "file:"+db+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var wake sql.NullInt64
	if err := d.QueryRow(`SELECT wake_at FROM keep_going WHERE provider = ? AND bot_id = ?`, provider, botID).Scan(&wake); err != nil {
		t.Fatal(err)
	}
	if due := step.DueAt.AsTime().UnixMilli(); !wake.Valid || wake.Int64 > due {
		t.Fatalf("%s: wake_at = %v, want one armed at or before the planned start's due %d", botID, wake, due)
	}
}

// TestKeepGoingOnTheMock: an agent on the Claude mock that keeps going and
// goes idle gets Suggest tasks from Semper, the tasks it suggests are read,
// and its next task is planned 2 minutes after the last start; Hermes, with
// open suggestions, gets the first one started at once, and its run ends.
func TestKeepGoingOnTheMock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h, hm, err := NewHermesMock(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(hm.Close)
	hm.ReplyAfter = 200 * time.Millisecond
	zero := time.Duration(0)
	r := start(t, shortDir(t), func(o *Options) {
		o.keepGoingGrace = &zero
		o.Providers = append(o.Providers, ProviderSpec{Provider: h, CredentialSource: "mock", Address: hm.URL()})
	})
	client := apiClient(r, signIn(t, r))
	const hermes = "hermes:" + hermesmock.DemoProfile
	waitFor(t, client, "Hermes's suggestions", func(s *semperv1.GetSnapshotResponse) bool {
		return len(suggestedBy(s, hermes, semperv1.SuggestionSource_SUGGESTION_SOURCE_REPLY)) == 2 && keepGoingOf(s, supportBot) != nil
	})

	// Viewing them makes the poller read each every 2 s.
	if _, err := client.SetViewing(ctx, connect.NewRequest(&semperv1.SetViewingRequest{BotKeys: []string{supportBot, hermes}})); err != nil {
		t.Fatal(err)
	}

	// support: idle, nothing waits for the person and no open suggestion, so
	// Semper sends Suggest tasks.
	if _, err := client.SetKeepGoing(ctx, connect.NewRequest(&semperv1.SetKeepGoingRequest{BotKey: supportBot, On: true, Cap: 5,
		TimeZone: "Europe/London"})); err != nil {
		t.Fatal(err)
	}
	snap := planAfterIdle(t, client, supportBot, "support's suggestions after Keep going asked",
		func(s *semperv1.GetSnapshotResponse) bool {
			a := askOf(s, supportBot)
			return a != nil && a.State == semperv1.SuggestAskState_SUGGEST_ASK_STATE_READ && runClosed(ctx, client, a.RunId)
		},
		func(s *semperv1.GetSnapshotResponse) bool {
			k := keepGoingOf(s, supportBot)
			return len(suggestedBy(s, supportBot, semperv1.SuggestionSource_SUGGESTION_SOURCE_REPLY)) == 2 && k != nil && k.Step != nil &&
				k.Step.Kind == semperv1.KeepGoingStepKind_KEEP_GOING_STEP_KIND_START
		})
	k := keepGoingOf(snap, supportBot)
	if !k.On || k.StartsToday != 1 || k.Step.State != semperv1.KeepGoingStepState_KEEP_GOING_STEP_STATE_PLANNED || k.Step.Title == "" {
		t.Fatalf("support = %+v", k)
	}
	wakeArmed(t, r.db, "claude", claudemock.DemoSupport, k.Step)
	a := askOf(snap, supportBot)
	if a == nil || a.State != semperv1.SuggestAskState_SUGGEST_ASK_STATE_READ || a.Found != 2 || a.RunId == "" {
		t.Fatalf("ask = %+v", a)
	}
	run, err := client.GetRun(ctx, connect.NewRequest(&semperv1.GetRunRequest{RunId: a.RunId}))
	if err != nil {
		t.Fatal(err)
	}
	marked := 0
	for _, m := range run.Msg.Messages {
		if m.KeepGoing == semperv1.KeepGoingStepKind_KEEP_GOING_STEP_KIND_SUGGEST {
			marked++
		}
	}
	if marked != 1 {
		t.Errorf("thread messages marked as Keep going's Suggest tasks = %d, want 1", marked)
	}

	// Hermes: open suggestions, so Semper starts the first at once, and its run ends.
	first := suggestedBy(snap, hermes, semperv1.SuggestionSource_SUGGESTION_SOURCE_REPLY)[0]
	if _, err := client.SetKeepGoing(ctx, connect.NewRequest(&semperv1.SetKeepGoingRequest{BotKey: hermes, On: true})); err != nil {
		t.Fatal(err)
	}
	startedRun := func(s *semperv1.GetSnapshotResponse) string {
		for _, x := range s.Suggestions {
			if x.BotKey == hermes && x.Title == first && x.State == semperv1.SuggestionState_SUGGESTION_STATE_STARTED {
				return x.StartRunId
			}
		}
		return ""
	}
	snap = planAfterIdle(t, client, hermes, "Hermes's first suggestion started and its run done",
		func(s *semperv1.GetSnapshotResponse) bool { return runClosed(ctx, client, startedRun(s)) },
		func(s *semperv1.GetSnapshotResponse) bool {
			k := keepGoingOf(s, hermes)
			return startedRun(s) != "" && k != nil && k.StartsToday == 1 && k.Step != nil &&
				k.Step.Kind == semperv1.KeepGoingStepKind_KEEP_GOING_STEP_KIND_START &&
				k.Step.State == semperv1.KeepGoingStepState_KEEP_GOING_STEP_STATE_PLANNED
		})
	if k := keepGoingOf(snap, hermes); k.Step.Title == first {
		t.Errorf("the next start = %q, want the next suggestion", k.Step.Title)
	} else {
		wakeArmed(t, r.db, "hermes", hermesmock.DemoProfile, k.Step)
	}

	// Stop all turns both off.
	if _, err := client.StopAgents(ctx, connect.NewRequest(&semperv1.StopAgentsRequest{ClientRequestId: "sa",
		Agents: []*semperv1.StopAgent{{BotKey: hermes}}})); err != nil {
		t.Fatal(err)
	}
	waitFor(t, client, "Keep going off after Stop all", func(s *semperv1.GetSnapshotResponse) bool {
		a, b := keepGoingOf(s, supportBot), keepGoingOf(s, hermes)
		return !a.On && !b.On && a.Off == semperv1.KeepGoingOff_KEEP_GOING_OFF_STOP_ALL && b.Off == semperv1.KeepGoingOff_KEEP_GOING_OFF_STOP_ALL
	})
}
