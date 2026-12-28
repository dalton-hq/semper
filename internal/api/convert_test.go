package api

import (
	"testing"
	"time"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
)

func TestARunSentFromTheAppKeepsItsTriggerAcrossTheRename(t *testing.T) {
	// The runs table allows the trigger word of the name at the time its
	// migration shipped (0001_init.sql). Shipped migrations are never edited,
	// so that word stays what a run sent from the app is stored as (DECISIONS 070).
	got := toRun(engine.RunRow{ID: "r1", Provider: "testbot", BotID: "b", Trigger: "orus"}, nil) // rename:keep
	if got.Trigger != semperv1.RunTrigger_RUN_TRIGGER_SEMPER {
		t.Errorf("trigger = %v, want sent from the app", got.Trigger)
	}
	if storedSentTrigger != "orus" { // rename:keep
		t.Errorf("storedSentTrigger = %q, want the word 0001_init.sql allows", storedSentTrigger)
	}
}

// TestAMessageSaysWhereItCameFrom: the surface a message came through goes
// to the app as Message.via.
func TestAMessageSaysWhereItCameFrom(t *testing.T) {
	if got := toMessage(engine.MessageRow{EntryID: "m1", Role: "user", Text: "morning", Via: "telegram"}); got.Via != "telegram" {
		t.Errorf("via = %q, want telegram", got.Via)
	}
	if got := toMessage(engine.MessageRow{EntryID: "m2", Role: "user", Text: "hi"}); got.Via != "" {
		t.Errorf("via = %q, want none", got.Via)
	}
}

// TestAnItemSaysWhetherItsDeadlineIsTheProviders: the app must not call an
// item past a deadline expired unless the provider ends it then, so only a
// provider's own deadline goes out as hard (DECISIONS 273).
func TestAnItemSaysWhetherItsDeadlineIsTheProviders(t *testing.T) {
	at := time.Date(2026, 12, 6, 11, 16, 0, 0, time.UTC)
	due, hermes := at.Add(30*time.Minute), at.Add(300*time.Second)
	for _, c := range []struct {
		name string
		in   engine.InterruptRow
		hard bool
	}{
		{"a missed deadline's own time", engine.InterruptRow{ID: "i1", Kind: engine.KindMissedDuty, CreatedAt: at, DeadlineAt: &due}, false},
		{"Hermes Agent's ask", engine.InterruptRow{ID: "i2", Kind: engine.KindApproval, ApprovalKind: "permission", CreatedAt: at, DeadlineAt: &hermes}, true},
		{"no deadline", engine.InterruptRow{ID: "i3", Kind: engine.KindApproval, ApprovalKind: "permission", CreatedAt: at}, false},
	} {
		got := toInterrupt(c.in)
		if got.DeadlineHard != c.hard || (c.in.DeadlineAt != nil) != (got.DeadlineAt != nil) {
			t.Errorf("%s: deadline %v hard %v, want hard %v", c.name, got.DeadlineAt, got.DeadlineHard, c.hard)
		}
	}
}
