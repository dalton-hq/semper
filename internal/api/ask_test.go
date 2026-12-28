package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
)

func TestAskSemperAnswersFromItsOwnDataAndRecordsNothing(t *testing.T) {
	e := fixtureEnv(t, nil)
	ctx := context.Background()
	before := count(t, e, `SELECT COUNT(*) FROM inputs`)
	res, err := e.client.AskSemper(ctx, connect.NewRequest(&semperv1.AskSemperRequest{Text: "/ask what happened since I left",
		LastVisit: timestamppb.New(e.now.Add(-6 * time.Hour)), TimeZone: "Asia/Jerusalem"}))
	if err != nil {
		t.Fatal(err)
	}
	a := res.Msg.Answer
	if a.Kind != "since" || !a.Understood || !strings.HasPrefix(a.Title, "Since you last looked (") || a.WindowStart == nil ||
		!a.WindowStart.AsTime().Equal(e.now.Add(-6*time.Hour)) || !strings.HasPrefix(a.Coverage, "From ") || !strings.Contains(a.Coverage, "testbot read") {
		t.Errorf("answer = %v", a)
	}
	if after := count(t, e, `SELECT COUNT(*) FROM inputs`); after != before {
		t.Errorf("inputs went from %d to %d: asking must record nothing", before, after)
	}
	if n := count(t, e, `SELECT COUNT(*) FROM outbox`); n != 0 {
		t.Errorf("outbox rows = %d: asking must send nothing", n)
	}

	stuck, err := e.client.AskSemper(ctx, connect.NewRequest(&semperv1.AskSemperRequest{Text: "who is stuck?"}))
	if err != nil || stuck.Msg.Answer.Kind != "stuck" || stuck.Msg.Answer.Title != "Stuck now" {
		t.Errorf("stuck = %v, %v", stuck, err)
	}
	joke, err := e.client.AskSemper(ctx, connect.NewRequest(&semperv1.AskSemperRequest{Text: "tell me a joke"}))
	if err != nil || joke.Msg.Answer.Understood || joke.Msg.Answer.Kind != "unknown" {
		t.Errorf("joke = %v, %v", joke, err)
	}
}

func TestAskSemperChecksTheQuestion(t *testing.T) {
	e := newEnv(t, time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), nil)
	ctx := context.Background()
	for _, req := range []*semperv1.AskSemperRequest{
		{Text: strings.Repeat("why ", 600)},
		{Text: "who is stuck", TimeZone: "Mars/Olympus"},
	} {
		if _, err := e.client.AskSemper(ctx, connect.NewRequest(req)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%.30q = %v, want invalid argument", req.Text, err)
		}
	}
	// With nothing recorded yet, it still answers, and says so.
	res, err := e.client.AskSemper(ctx, connect.NewRequest(&semperv1.AskSemperRequest{Text: "what needs me"}))
	if err != nil || len(res.Msg.Answer.Rows) != 0 || res.Msg.Answer.Empty != "Nothing needs you." {
		t.Errorf("empty = %v, %v", res, err)
	}
}
