package daemon

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/provider/claude/claudemock"
)

// TestStopAllFromTheTerminal: `semper stop --all` reaches the daemon on the
// control socket. It reviews who works, stops exactly the agents it names,
// and the history says the stop came from the CLI, whatever the call
// claimed (DECISIONS 204, 207, 208). Everything talks to the Claude mock.
func TestStopAllFromTheTerminal(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r, mock := startOn(t, shortDir(t), nil)
	mock.Start(claudemock.DemoRelease, "Tools", "Research what changed in our build tools this year.") // it works for 10 minutes

	sock, err := SocketClient(r.sock)
	if err != nil {
		t.Fatal(err)
	}
	var review *semperv1.PreviewStopAllResponse
	eventually(t, "the working agent and its routine in the review", func() bool {
		res, err := sock.PreviewStopAll(ctx, connect.NewRequest(&semperv1.PreviewStopAllRequest{}))
		if err != nil {
			t.Fatalf("PreviewStopAll over the socket: %v", err)
		}
		review = res.Msg
		return len(review.Targets) == 1 && review.Targets[0].CanStop && len(review.Targets[0].Routines) == 1
	})
	target := review.Targets[0]
	if target.BotKey != builderBot || target.Routines[0].Name != "Nightly build" {
		t.Fatalf("review = %v", review)
	}
	res, err := sock.StopAgents(ctx, connect.NewRequest(&semperv1.StopAgentsRequest{ClientRequestId: "cli-1", Client: semperv1.Client_CLIENT_DESKTOP,
		Agents: []*semperv1.StopAgent{{BotKey: target.BotKey, RunId: target.RunId}}}))
	if err != nil {
		t.Fatalf("StopAgents over the socket: %v", err)
	}
	// Nobody ticked "Pause their routines too": no pause.
	if got := res.Msg.Results; len(got) != 1 || got[0].Stop.GetState() == semperv1.ActionState_ACTION_STATE_REJECTED || len(got[0].Pauses) != 0 {
		t.Fatalf("results = %v", got)
	}
	eventually(t, "the agent stopped", func() bool { return mock.Working(claudemock.DemoRelease) == 0 })

	h, err := sock.ListHistory(ctx, connect.NewRequest(&semperv1.ListHistoryRequest{}))
	if err != nil {
		t.Fatalf("ListHistory over the socket: %v", err)
	}
	if len(h.Msg.Entries) == 0 || h.Msg.Entries[0].Kind != semperv1.HistoryKind_HISTORY_KIND_STOP || h.Msg.Entries[0].Client != semperv1.Client_CLIENT_CLI {
		t.Errorf("history = %v, want the stop, from the CLI", h.Msg.Entries)
	}
	if _, err := sock.ListRules(ctx, connect.NewRequest(&semperv1.ListRulesRequest{})); err != nil {
		t.Errorf("ListRules over the socket: %v", err)
	}
	// Answers stay in the app.
	if _, err := sock.AnswerAsks(ctx, connect.NewRequest(&semperv1.AnswerAsksRequest{})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("AnswerAsks over the socket = %v, want refused (HTTP 404)", err)
	}
}

// TestStopAllFromTheTerminalListsAnAgentWhoseQuestionWaits: `semper stop
// --all` reads the daemon's review, so an agent mid-run whose question waits
// (not running on the roster, its light Needs you) is in it and can be
// stopped (DECISIONS 270).
func TestStopAllFromTheTerminalListsAnAgentWhoseQuestionWaits(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r, mock := startOn(t, shortDir(t), nil)
	mock.Start(claudemock.DemoRelease, "Release", "Please clean the build folder.") // it asks before it runs the command

	sock, err := SocketClient(r.sock)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the waiting agent in the review, with its run", func() bool {
		res, err := sock.PreviewStopAll(ctx, connect.NewRequest(&semperv1.PreviewStopAllRequest{}))
		if err != nil {
			t.Fatalf("PreviewStopAll over the socket: %v", err)
		}
		ts := res.Msg.Targets
		return len(ts) == 1 && ts[0].BotKey == builderBot && ts[0].RunId != "" && ts[0].CanStop
	})
}
