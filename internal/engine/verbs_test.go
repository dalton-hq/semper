package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/engine/enginetest"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

func seqEntry(id string, seq int64, at time.Time, e map[string]any) provider.RawEntry {
	e["id"] = id
	return enginetest.Raw("b1", seq, at, e)
}

func draftAndConnect(t0 time.Time) []provider.RawEntry {
	return []provider.RawEntry{
		enginetest.Raw("b1", 1, t0, enginetest.Email("t1s1", "a@example.com", "Hi", "Hello", "")),
		enginetest.Raw("b1", 2, t0.Add(time.Second), enginetest.Ask("t1s2", fact.Ask{Kind: fact.AskConnect, Open: true, Resolvable: true, RequestID: "grant-1", Title: "Allow Slack"})),
	}
}

// Drafts and connect requests can be answered now, but they keep their 24 h
// expiry and get no deadline.
func TestAnswerableDraftsAndConnectsKeepTheirExpiry(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	t0 := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	*now = t0
	ctx := context.Background()
	if err := w.RecordPage(ctx, "testbot", "b1", provider.Page{Entries: draftAndConnect(t0)}); err != nil {
		t.Fatal(err)
	}
	ints, _ := ActiveInterruptsAll(ctx, db.Reader())
	if len(ints) != 2 {
		t.Fatalf("interrupts = %+v", ints)
	}
	for _, in := range ints {
		if !in.Resolvable || in.DeadlineAt != nil {
			t.Errorf("%s: resolvable %v deadline %v, want answerable with no deadline", in.ApprovalKind, in.Resolvable, in.DeadlineAt)
		}
		if due, ok := AskExpiry(in); !ok || !due.Equal(in.CreatedAt.Add(AskLifetime)) {
			t.Errorf("%s: expiry %v %v, want 24 h after it was made", in.ApprovalKind, due, ok)
		}
	}
}

// A connect grant and a discarded draft close when the provider takes them
// (DECISIONS 081); a sent draft waits until a read shows it.
func TestAnswersThatSettleOnAccept(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	t0 := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	*now = t0
	ctx := context.Background()
	if err := w.RecordPage(ctx, "testbot", "b1", provider.Page{Entries: draftAndConnect(t0)}); err != nil {
		t.Fatal(err)
	}
	ints, _ := ActiveInterruptsAll(ctx, db.Reader())
	byKind := map[string]InterruptRow{}
	for _, in := range ints {
		byKind[in.ApprovalKind] = in
	}
	deliver := func(in InterruptRow, action string, settles bool) {
		t.Helper()
		row, err := w.RecordAnswer(ctx, "testbot", "b1", CommandInput{Kind: CommandAnswer, Nonce: "n-" + in.ID + action, ClientRequestID: in.ID + action,
			InterruptID: in.ID, EntryID: in.ApprovalEntryID, AskKind: in.ApprovalKind, Action: action})
		if err != nil {
			t.Fatal(err)
		}
		row.State, row.Settles = OutboxDone, settles
		if err := w.UpdateOutbox(ctx, row, SendAccepted); err != nil {
			t.Fatal(err)
		}
	}
	resolution := func(id string) (state, res string) {
		db.Reader().QueryRow(`SELECT state, coalesce(resolution, '') FROM interrupts WHERE id = ?`, id).Scan(&state, &res)
		return
	}

	*now = t0.Add(time.Minute)
	deliver(byKind["connect"], "approve", true)
	if s, r := resolution(byKind["connect"].ID); s != IntResolved || r != "approved" {
		t.Errorf("connect after Allow: %s %s, want resolved approved", s, r)
	}
	deliver(byKind["email_draft"], "send_draft", false)
	if s, _ := resolution(byKind["email_draft"].ID); s != IntResolving {
		t.Errorf("draft after Send: %s, want resolving until a read shows it", s)
	}

	// Replay gives the same: the settle is in the delivery input.
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if s, r := resolution(byKind["connect"].ID); s != IntResolved || r != "approved" {
		t.Errorf("after replay: %s %s", s, r)
	}
}

func TestDiscardSettlesAsDiscarded(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	t0 := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	*now = t0
	ctx := context.Background()
	if err := w.RecordPage(ctx, "testbot", "b1", provider.Page{Entries: draftAndConnect(t0)[:1]}); err != nil {
		t.Fatal(err)
	}
	ints, _ := ActiveInterruptsAll(ctx, db.Reader())
	row, err := w.RecordAnswer(ctx, "testbot", "b1", CommandInput{Kind: CommandAnswer, Nonce: "n1", InterruptID: ints[0].ID, EntryID: "t1s1", AskKind: "email_draft", Action: "discard"})
	if err != nil {
		t.Fatal(err)
	}
	row.State, row.Settles = OutboxDone, true
	if err := w.UpdateOutbox(ctx, row, SendAccepted); err != nil {
		t.Fatal(err)
	}
	var res string
	db.Reader().QueryRow(`SELECT resolution FROM interrupts WHERE id = ?`, ints[0].ID).Scan(&res)
	if res != "discarded" {
		t.Errorf("resolution = %q, want discarded", res)
	}
}

func runEntries(t0 time.Time) []provider.RawEntry {
	return []provider.RawEntry{
		seqEntry("t1u", 1, t0, map[string]any{"role": "user", "text": "Write the post", "nonce": "x1"}),
		seqEntry("t1s1", 2, t0.Add(time.Minute), map[string]any{"role": "bot", "text": "Opened the PR."}),
	}
}

// A rating is an input: it shows on the run, survives a replay, and stays in
// Semper: nothing is queued for the provider (DECISIONS 077).
func TestRateARun(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	t0 := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	*now = t0
	ctx := context.Background()
	if err := w.RecordPage(ctx, "testbot", "b1", provider.Page{Entries: runEntries(t0)}); err != nil {
		t.Fatal(err)
	}
	runs, _ := OpenRuns(ctx, db.Reader())
	if len(runs) != 1 {
		t.Fatalf("runs = %+v", runs)
	}
	run := runs[0]
	for i, rating := range []string{provider.RatingNotGood, provider.RatingGood} {
		row, err := w.RecordAction(ctx, "testbot", "b1", CommandInput{Kind: CommandRate, Nonce: fmt.Sprintf("v%d", i), OnRun: run.ID, Rating: rating})
		if err != nil || row.Nonce != "" {
			t.Fatalf("a rating queued %+v, %v", row, err)
		}
		if got, _, _ := RunByID(ctx, db.Reader(), run.ID); got.Rating != rating {
			t.Errorf("rating = %q, want %q", got.Rating, rating)
		}
	}
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := RunByID(ctx, db.Reader(), run.ID); got.Rating != provider.RatingGood {
		t.Errorf("after replay the rating is %q, want the last one", got.Rating)
	}
}

func TestStopAndRoutineVerbsAreActions(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	*now = time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	ctx := context.Background()
	var published []Event
	w.opt.Publish = func(es []Event) { published = append(published, es...) }
	for _, c := range []CommandInput{
		{Kind: CommandStop, Nonce: "s1", ClientRequestID: "c1", OnRun: "run_x"},
		{Kind: CommandRoutine, Nonce: "s2", ClientRequestID: "c2", RoutineID: "auto-1", RoutineName: "Morning sweep", Action: provider.RoutineRunNow},
		{Kind: CommandRoutine, Nonce: "s3", ClientRequestID: "c3", RoutineID: "auto-1", RoutineName: "Morning sweep", Action: provider.RoutinePause},
	} {
		row, err := w.RecordAction(ctx, "testbot", "b1", c)
		if err != nil {
			t.Fatal(err)
		}
		var b ActionBody
		_ = json.Unmarshal(row.Body, &b)
		if row.Kind != OutboxAction || b.Verb != c.Kind {
			t.Errorf("%s: kind %q verb %q", c.Kind, row.Kind, b.Verb)
		}
		row.State, row.Note = OutboxDone, "Nothing was running."
		if err := w.UpdateOutbox(ctx, row, SendAccepted); err != nil {
			t.Fatal(err)
		}
		again, err := w.RecordAction(ctx, "testbot", "b1", c)
		if err != nil || again.Nonce != row.Nonce {
			t.Errorf("%s again: %+v %v, want the first row", c.Kind, again, err)
		}
	}
	var delivered []string
	for _, e := range published {
		if e.Action != nil && e.Type == EvActionDelivered {
			delivered = append(delivered, e.Action.Verb+":"+e.Action.Action+":"+e.Action.Note)
		}
	}
	want := "[stop::Nothing was running. routine:run_now:Nothing was running. routine:pause:Nothing was running.]"
	if fmt.Sprint(delivered) != want {
		t.Errorf("delivered = %v, want %s", delivered, want)
	}
	if _, err := w.RecordAction(ctx, "testbot", "b1", CommandInput{Kind: CommandSnooze, Nonce: "s5"}); err == nil {
		t.Error("RecordAction took a command that is not a verb")
	}
}

// An answer Semper sent and a read then shows is resolved by what it was: a
// card by its status, a draft as sent. Never "skipped" for want of a value.
func TestCardsAndDraftsResolveByWhatTheReadShows(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	t0 := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	*now = t0
	ctx := context.Background()
	card := func(status string) provider.RawEntry {
		return enginetest.Raw("b1", 1, t0, enginetest.Permission("t1s1", "r1", "rm -rf build", status))
	}
	draft := func(state string) provider.RawEntry {
		return enginetest.Raw("b1", 2, t0, enginetest.Email("t1s2", "a@example.com", "Hi", "Hello", state))
	}
	if err := w.RecordPage(ctx, "testbot", "b1", provider.Page{Entries: []provider.RawEntry{card("pending"), draft("")}}); err != nil {
		t.Fatal(err)
	}
	ints, _ := ActiveInterruptsAll(ctx, db.Reader())
	for _, in := range ints {
		action := "approve"
		if in.ApprovalKind == "email_draft" {
			action = "send_draft"
		}
		row, err := w.RecordAnswer(ctx, "testbot", "b1", CommandInput{Kind: CommandAnswer, Nonce: "n" + in.ID, InterruptID: in.ID, EntryID: in.ApprovalEntryID,
			AskKind: in.ApprovalKind, Action: action})
		if err != nil {
			t.Fatal(err)
		}
		row.State = OutboxDone
		if err := w.UpdateOutbox(ctx, row, SendAccepted); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.RecordPage(ctx, "testbot", "b1", provider.Page{Entries: []provider.RawEntry{card("approved"), draft("sending")}}); err != nil {
		t.Fatal(err)
	}
	if err := w.RecordPage(ctx, "testbot", "b1", provider.Page{Entries: []provider.RawEntry{draft("sent")}}); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	rows, _ := db.Reader().Query(`SELECT approval_kind, state, coalesce(resolution, '') FROM interrupts`)
	for rows.Next() {
		var kind, state, res string
		rows.Scan(&kind, &state, &res)
		got[kind] = state + ":" + res
	}
	rows.Close()
	if got["permission"] != "resolved:approved" || got["email_draft"] != "resolved:sent" {
		t.Errorf("resolutions = %v", got)
	}
}
