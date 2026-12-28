package official

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dalton-hq/semper/internal/kept"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
)

// looking is a Recorder that reads a platform's list of agents just before it
// saves a call, as the poller may at any moment.
type looking struct {
	Recorder
	list  lister
	fails bool
	saw   []string
}

func (l *looking) RecordPage(ctx context.Context, p provider.ID, botID string, page provider.Page) error {
	bots, _ := l.list.ListBots(ctx)
	l.saw = nil
	for _, b := range bots {
		l.saw = append(l.saw, b.ID)
	}
	if l.fails {
		return errors.New("disk full")
	}
	return l.Recorder.RecordPage(ctx, p, botID, page)
}

// A new agent is on its platform's list before its first call is saved: a
// look at the list in between must not say that the agent is gone. A call
// that could not be saved leaves no agent behind.
func TestANewAgentIsNeverGoneForAMoment(t *testing.T) {
	h := newHarness(t, Limits{})
	list := h.rosters[connector.DuetID].(lister)
	rec := &looking{Recorder: h.w, list: list, fails: true}
	h.srv.opt.Recorder = rec
	s := h.clientAt("/mcp/duet", "duet-token")
	check := func() bool {
		res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: "semper_checkin", Arguments: map[string]any{"agent": "blog", "run_title": "Write"}})
		return err == nil && !res.IsError
	}
	if check() {
		t.Error("a call that was not saved was taken")
	}
	if bots, _ := list.ListBots(context.Background()); len(bots) != 0 || len(h.newOnes) != 0 {
		t.Errorf("a call that was not saved left %v behind, told %v", bots, h.newOnes)
	}
	rec.fails = false
	if !check() {
		t.Fatal("the check-in was refused")
	}
	if !slices.Contains(rec.saw, "blog") {
		t.Errorf("while the first call was saved the list was %v, without blog", rec.saw)
	}
	if !slices.Equal(h.newOnes, []string{"blog"}) {
		t.Errorf("told of new agents %v, want blog once", h.newOnes)
	}
}

func TestANewLocalBotIsNeverGoneForAMoment(t *testing.T) {
	h := newHarness(t, Limits{})
	l := localDoor(t, h, nil)
	list := l.s.opt.Roster(connector.LocalID).(lister)
	rec := &looking{Recorder: h.w, list: list, fails: true}
	l.s.opt.Recorder = rec
	run := kept.Report{V: 1, Run: "nightone01", Bot: "backup", Job: "Nightly", StartedMS: t0.UnixMilli()}
	if _, err := l.Take(context.Background(), run, kept.Gone{}, false); err == nil {
		t.Error("a run that was not saved was taken")
	}
	if bots, _ := list.ListBots(context.Background()); len(bots) != 0 || len(h.newOnes) != 0 {
		t.Errorf("a run that was not saved left %v behind, told %v", bots, h.newOnes)
	}
	rec.fails = false
	if _, err := l.Take(context.Background(), run, kept.Gone{}, false); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(rec.saw, "backup") {
		t.Errorf("while the first run was saved the list was %v, without backup", rec.saw)
	}
	if !slices.Equal(h.newOnes, []string{"backup"}) {
		t.Errorf("told of new agents %v, want backup once", h.newOnes)
	}
}
