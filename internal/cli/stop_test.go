package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	connectrpc "connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
)

// fakeStops is the daemon as semper stop --all sees it.
type fakeStops struct {
	targets []*semperv1.StopTarget
	asked   []*semperv1.StopAgentsRequest
	results []*semperv1.StopResult
}

func (f *fakeStops) PreviewStopAll(context.Context, *connectrpc.Request[semperv1.PreviewStopAllRequest]) (*connectrpc.Response[semperv1.PreviewStopAllResponse], error) {
	return connectrpc.NewResponse(&semperv1.PreviewStopAllResponse{Targets: f.targets}), nil
}

func (f *fakeStops) StopAgents(_ context.Context, req *connectrpc.Request[semperv1.StopAgentsRequest]) (*connectrpc.Response[semperv1.StopAgentsResponse], error) {
	f.asked = append(f.asked, req.Msg)
	return connectrpc.NewResponse(&semperv1.StopAgentsResponse{Results: f.results}), nil
}

func stopTargets() []*semperv1.StopTarget {
	return []*semperv1.StopTarget{
		{BotKey: "hermes:a1", Name: "inbox", AppName: "Hermes", RunId: "run-1", Doing: "Sorting the inbox", CanStop: true,
			Routines: []*semperv1.StopRoutine{{RoutineId: "auto-1", Name: "Morning sweep", Schedule: "Every day at 08:00"}}},
		{BotKey: "claude-desktop:t1", Name: "tidy", AppName: "Claude Desktop", WhyNot: "Semper cannot stop it. Open Claude Desktop."},
	}
}

// TestStopAllFromTheCLIStopsExactlyTheReview: the review, a typed yes, the
// Undo window, then one request naming exactly the agents Semper can stop,
// from the CLI (DECISIONS 204, 208).
func TestStopAllFromTheCLIStopsExactlyTheReview(t *testing.T) {
	stopHold = time.Millisecond
	t.Cleanup(func() { stopHold = 5 * time.Second })
	tests := []struct {
		name   string
		typed  string
		pause  bool
		sent   string // the agents and routines asked for; empty: no request
		output []string
	}{
		{"yes", "yes\n", false, "hermes:a1", []string{
			"inbox (Hermes): Sorting the inbox", "Semper will stop it.", "Routine Morning sweep (Every day at 08:00): stays on. Add --pause-routines",
			"tidy (Claude Desktop)", "Semper cannot stop it. Open Claude Desktop.", "Type yes to stop 1 agent:",
			"inbox (Hermes): asked to stop. Waiting for Hermes.", "tidy (Claude Desktop): Semper cannot stop it."}},
		{"yes and the routines", "YES\n", true, "hermes:a1 auto-1", []string{"Morning sweep (Every day at 08:00): Semper will pause it.",
			"Type yes to stop 1 agent and pause 1 routine:", "Routine Morning sweep: asked to pause."}},
		{"anything but yes", "y\n", false, "", []string{"Nothing was stopped."}},
		{"nothing typed", "", false, "", []string{"Nothing was stopped."}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeStops{targets: stopTargets(), results: []*semperv1.StopResult{{BotKey: "hermes:a1",
				Stop:   &semperv1.ActionStatus{State: semperv1.ActionState_ACTION_STATE_QUEUED},
				Pauses: []*semperv1.ActionStatus{{RoutineId: "auto-1", State: semperv1.ActionState_ACTION_STATE_QUEUED}}}}}
			if !tt.pause {
				f.results[0].Pauses = nil
			}
			var out strings.Builder
			if err := stopAll(context.Background(), f, strings.NewReader(tt.typed), &out, tt.pause); err != nil {
				t.Fatal(err)
			}
			var sent string
			for _, req := range f.asked {
				if req.Client != semperv1.Client_CLIENT_CLI || req.ClientRequestId == "" {
					t.Errorf("request = %v, want from the CLI with a request id", req)
				}
				for _, a := range req.Agents {
					sent = strings.TrimSpace(sent + " " + a.BotKey + " " + strings.Join(a.PauseRoutineIds, " "))
				}
			}
			if sent != tt.sent {
				t.Errorf("sent %q, want %q", sent, tt.sent)
			}
			for _, w := range tt.output {
				if !strings.Contains(out.String(), w) {
					t.Errorf("output lacks %q:\n%s", w, out.String())
				}
			}
		})
	}
}

// TestStopAllCanBeUndoneInTheWindow: Ctrl+C in the Undo window stops
// nothing.
func TestStopAllCanBeUndoneInTheWindow(t *testing.T) {
	stopHold = time.Hour
	t.Cleanup(func() { stopHold = 5 * time.Second })
	f := &fakeStops{targets: stopTargets()}
	ctx, cancel := context.WithCancel(context.Background())
	var out syncBuffer
	done := make(chan error, 1)
	go func() { done <- stopAll(ctx, f, strings.NewReader("yes\n"), &out, false) }()
	for !strings.Contains(out.String(), "Press Ctrl+C to undo") {
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(f.asked) != 0 || !strings.Contains(out.String(), "Undone. Nothing was stopped.") {
		t.Errorf("asked %v, output %q", f.asked, out.String())
	}
}

// TestStopAllSaysWhenThereIsNothingToStop: no agent at work, or none
// Semper can stop: it says so and asks nothing.
func TestStopAllSaysWhenThereIsNothingToStop(t *testing.T) {
	for _, tt := range []struct {
		targets []*semperv1.StopTarget
		want    string
	}{
		{nil, "No agent is working now."},
		{stopTargets()[1:], "Semper cannot stop any of them."},
	} {
		f := &fakeStops{targets: tt.targets}
		var out strings.Builder
		if err := stopAll(context.Background(), f, strings.NewReader("yes\n"), &out, true); err != nil {
			t.Fatal(err)
		}
		if len(f.asked) != 0 || !strings.Contains(out.String(), tt.want) || strings.Contains(out.String(), "Type yes") {
			t.Errorf("asked %v, output %q", f.asked, out.String())
		}
	}
}

// TestStopNeedsAll: semper stop alone stops nothing.
func TestStopNeedsAll(t *testing.T) {
	r := newCLIRun()
	err := Execute(context.Background(), []string{"stop"}, r.deps(shortHome(t)))
	if err == nil || !strings.Contains(err.Error(), "--all") {
		t.Errorf("stop = %v, want a word about --all", err)
	}
}
