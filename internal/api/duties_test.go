package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

// dutyEnv is a service that can save duties, with two agents and a group.
// The service's clock is 09:00 UTC on Friday 13 Nov 2026.
func dutyEnv(t *testing.T) *env {
	t.Helper()
	var e *env
	e = newEnv(t, time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) {
		o.Duties = DutyRecorderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) error {
			return e.w.RecordDuty(ctx, p, botID, c)
		})
	})
	*e.clock = time.Date(2026, 11, 13, 8, 0, 0, 0, time.UTC)
	if err := e.w.RecordRoster(context.Background(), "testbot", []provider.Bot{
		{ID: "bot-a", Name: "blog", Raw: json.RawMessage(`{"id":"bot-a"}`)},
		{ID: "bot-b", Name: "standup", Raw: json.RawMessage(`{"id":"bot-b"}`)},
		{ID: "team", Name: "Team", IsGroup: true, Raw: json.RawMessage(`{"id":"team","isGroup":true}`)},
	}); err != nil {
		t.Fatal(err)
	}
	return e
}

func blogDuty() *semperv1.Duty {
	return &semperv1.Duty{Id: "blog-daily", BotKey: "testbot:bot-a", Name: "Daily post drafted", Schedule: "0 10 * * *",
		TimeZone: "Asia/Jerusalem", Grace: durationpb.New(15 * time.Minute), Lookback: durationpb.New(12 * time.Hour),
		Expect: semperv1.DutyExpect_DUTY_EXPECT_RECEIPT_OK}
}

func upsert(t *testing.T, e *env, d *semperv1.Duty, createOnly bool) (*semperv1.Duty, error) {
	t.Helper()
	res, err := e.client.UpsertDuty(context.Background(), connect.NewRequest(&semperv1.UpsertDutyRequest{Duty: d, CreateOnly: createOnly}))
	if err != nil {
		return nil, err
	}
	return res.Msg.Duty, nil
}

func TestUpsertDutySavesItAsACommandAndListsIt(t *testing.T) {
	e := dutyEnv(t)
	got, err := upsert(t, e, blogDuty(), true)
	if err != nil {
		t.Fatal(err)
	}
	if got.Id != "blog-daily" || got.BotKey != "testbot:bot-a" || got.Name != "Daily post drafted" || got.Schedule != "0 10 * * *" ||
		got.TimeZone != "Asia/Jerusalem" || got.Grace.AsDuration() != 15*time.Minute || got.Lookback.AsDuration() != 12*time.Hour ||
		got.Expect != semperv1.DutyExpect_DUTY_EXPECT_RECEIPT_OK || got.Paused {
		t.Errorf("duty = %v", got)
	}
	// 10:00 in Jerusalem is 08:00 UTC; it is 09:00 UTC now.
	if len(got.NextDue) != 5 || !got.NextDue[0].AsTime().Equal(time.Date(2026, 11, 14, 8, 0, 0, 0, time.UTC)) {
		t.Errorf("next due = %v", got.NextDue)
	}
	if n := count(t, e, `SELECT COUNT(*) FROM inputs WHERE kind = 'command'`); n != 1 {
		t.Errorf("command inputs = %d, want 1: duties are inputs", n)
	}

	list, err := e.client.ListDuties(context.Background(), connect.NewRequest(&semperv1.ListDutiesRequest{}))
	if err != nil || len(list.Msg.Duties) != 1 || list.Msg.Duties[0].Id != "blog-daily" {
		t.Fatalf("ListDuties = %v, %v", list, err)
	}
	snap, err := e.client.GetSnapshot(context.Background(), connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil || len(snap.Msg.Duties) != 1 || len(snap.Msg.Duties[0].NextDue) != 5 {
		t.Fatalf("snapshot duties = %v, %v", snap.Msg.GetDuties(), err)
	}

	// Edit: without create_only the same id changes it.
	edited := blogDuty()
	edited.Name = "Post drafted"
	if got, err = upsert(t, e, edited, false); err != nil || got.Name != "Post drafted" {
		t.Errorf("edit = %v, %v", got, err)
	}
}

func TestUpsertDutyFillsTheDefaults(t *testing.T) {
	e := dutyEnv(t)
	d := blogDuty()
	d.Grace, d.Lookback, d.Expect = nil, nil, semperv1.DutyExpect_DUTY_EXPECT_UNSPECIFIED
	got, err := upsert(t, e, d, true)
	if err != nil {
		t.Fatal(err)
	}
	if got.Grace.AsDuration() != 15*time.Minute || got.Lookback.AsDuration() != 12*time.Hour || got.Expect != semperv1.DutyExpect_DUTY_EXPECT_RECEIPT_OK {
		t.Errorf("defaults = %v %v %v", got.Grace, got.Lookback, got.Expect)
	}
	// Grace 0 is a choice, not a default.
	d = blogDuty()
	d.Id, d.Grace = "zero-grace", durationpb.New(0)
	if got, err = upsert(t, e, d, true); err != nil || got.Grace.AsDuration() != 0 {
		t.Errorf("grace 0 = %v, %v", got.GetGrace(), err)
	}
}

func TestUpsertDutyRefusesInOneSentence(t *testing.T) {
	e := dutyEnv(t)
	if _, err := upsert(t, e, blogDuty(), true); err != nil {
		t.Fatal(err)
	}
	edit := func(f func(d *semperv1.Duty)) *semperv1.Duty { d := blogDuty(); d.Id = "new-one"; f(d); return d }
	cases := []struct {
		name       string
		duty       *semperv1.Duty
		createOnly bool
		code       connect.Code
		want       string
	}{
		{"no duty", nil, true, connect.CodeInvalidArgument, "deadline"},
		{"bad id", edit(func(d *semperv1.Duty) { d.Id = "Blog Daily" }), true, connect.CodeInvalidArgument, "id"},
		{"null", edit(func(d *semperv1.Duty) { d.Id = "null" }), true, connect.CodeInvalidArgument, `"null"`},
		{"bad cron", edit(func(d *semperv1.Duty) { d.Schedule = "0 10 * *" }), true, connect.CodeInvalidArgument, "5 fields"},
		{"bad zone", edit(func(d *semperv1.Duty) { d.TimeZone = "Mars/Base" }), true, connect.CodeInvalidArgument, "time zone"},
		{"long grace", edit(func(d *semperv1.Duty) { d.Grace = durationpb.New(48 * time.Hour) }), true, connect.CodeInvalidArgument, "Grace"},
		{"short lookback", edit(func(d *semperv1.Duty) { d.Lookback = durationpb.New(time.Second) }), true, connect.CodeInvalidArgument, "Lookback"},
		{"no agent", edit(func(d *semperv1.Duty) { d.BotKey = "" }), true, connect.CodeInvalidArgument, "agent"},
		{"unknown agent", edit(func(d *semperv1.Duty) { d.BotKey = "testbot:nobody" }), true, connect.CodeNotFound, "agent"},
		{"group", edit(func(d *semperv1.Duty) { d.BotKey = "testbot:team" }), true, connect.CodeFailedPrecondition, "group chat"},
		{"taken", blogDuty(), true, connect.CodeAlreadyExists, "blog-daily"},
		{"another agent's id", func() *semperv1.Duty { d := blogDuty(); d.BotKey = "testbot:bot-b"; return d }(), false, connect.CodeFailedPrecondition, "another agent"},
	}
	for _, c := range cases {
		_, err := upsert(t, e, c.duty, c.createOnly)
		if connect.CodeOf(err) != c.code {
			t.Errorf("%s: %v, want %v", c.name, err, c.code)
			continue
		}
		msg := err.(*connect.Error).Message()
		if !strings.Contains(msg, c.want) || !strings.HasSuffix(msg, ".") || strings.Contains(msg, ". ") {
			t.Errorf("%s: %q, want one sentence about %q", c.name, msg, c.want)
		}
	}
	if n := count(t, e, `SELECT COUNT(*) FROM inputs WHERE kind = 'command'`); n != 1 {
		t.Errorf("command inputs = %d after refusals, want 1", n)
	}
}

func TestDeleteDuty(t *testing.T) {
	e := dutyEnv(t)
	if _, err := upsert(t, e, blogDuty(), true); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := e.client.DeleteDuty(ctx, connect.NewRequest(&semperv1.DeleteDutyRequest{DutyId: "blog-daily"})); err != nil {
		t.Fatal(err)
	}
	list, err := e.client.ListDuties(ctx, connect.NewRequest(&semperv1.ListDutiesRequest{}))
	if err != nil || len(list.Msg.Duties) != 0 {
		t.Errorf("after delete: %v, %v", list.Msg.GetDuties(), err)
	}
	_, err = e.client.DeleteDuty(ctx, connect.NewRequest(&semperv1.DeleteDutyRequest{DutyId: "blog-daily"}))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("deleting again: %v, want not found", err)
	}
}

func TestDutyCommandsNeedARecorder(t *testing.T) {
	e := newEnv(t, time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), nil)
	ctx := context.Background()
	if _, err := e.client.UpsertDuty(ctx, connect.NewRequest(&semperv1.UpsertDutyRequest{Duty: blogDuty()})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("upsert: %v", err)
	}
	if _, err := e.client.DeleteDuty(ctx, connect.NewRequest(&semperv1.DeleteDutyRequest{DutyId: "x"})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("delete: %v", err)
	}
}

func TestPreviewDutySchedule(t *testing.T) {
	e := newEnv(t, time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), nil)
	ctx := context.Background()
	res, err := e.client.PreviewDutySchedule(ctx, connect.NewRequest(&semperv1.PreviewDutyScheduleRequest{Schedule: "30 8 * * 1-5", TimeZone: "America/New_York"}))
	if err != nil {
		t.Fatal(err)
	}
	m := res.Msg
	if m.Error != "" || m.Description != "Every weekday by 08:30" || len(m.NextDue) != 5 {
		t.Fatalf("preview = %v", m)
	}
	// Friday 13 Nov, 04:00 in New York: Friday 08:30, then Monday to Thursday.
	want := []time.Time{time.Date(2026, 11, 13, 13, 30, 0, 0, time.UTC), time.Date(2026, 11, 16, 13, 30, 0, 0, time.UTC)}
	for i, w := range want {
		if !m.NextDue[i].AsTime().Equal(w) {
			t.Errorf("due %d = %s, want %s", i, m.NextDue[i].AsTime(), w)
		}
	}
	for _, bad := range []*semperv1.PreviewDutyScheduleRequest{
		{Schedule: "0 10 * *", TimeZone: "UTC"},
		{Schedule: "0 10 * * *", TimeZone: "Nowhere/Land"},
		{Schedule: "0 0 30 2 *", TimeZone: "UTC"},
		{Schedule: "*/5 * * * *", TimeZone: "UTC"},
	} {
		res, err := e.client.PreviewDutySchedule(ctx, connect.NewRequest(bad))
		if err != nil || res.Msg.Error == "" || len(res.Msg.NextDue) != 0 {
			t.Errorf("preview %v = %v, %v; want an error sentence and no times", bad, res.Msg, err)
		}
	}
}

func TestDutyWindowsShowInTheListAndOnTheWatch(t *testing.T) {
	e := dutyEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := blogDuty()
	d.TimeZone = "UTC"
	*e.clock = time.Date(2026, 11, 12, 8, 0, 0, 0, time.UTC)
	w := watch(t, e, ctx, uint64(e.hub.Head()))
	if _, err := upsert(t, e, d, true); err != nil {
		t.Fatal(err)
	}
	m := w.nextEvent(t)
	if m.Type != engine.EvDutyDefined || m.GetDuty().GetId() != "blog-daily" || len(m.GetDuty().GetNextDue()) != 5 {
		t.Fatalf("event = %v, want duty.defined with the duty", m)
	}

	// The next day's window passes with no report.
	*e.clock = time.Date(2026, 11, 13, 10, 16, 0, 0, time.UTC)
	due := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	if err := e.w.RecordClock(ctx, "testbot", engine.ClockInput{Reason: engine.ClockWindow, DutyID: "blog-daily", WindowDue: &due, Due: due.Add(15 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	for {
		m = w.nextEvent(t)
		if m.Type == engine.EvDutyMissed {
			break
		}
	}
	if win := m.GetDuty().GetRecentWindows(); len(win) != 1 || win[0].State != semperv1.DutyWindowState_DUTY_WINDOW_STATE_MISSED {
		t.Errorf("duty.missed carries %v", m.GetDuty())
	}
	list, err := e.client.ListDuties(ctx, connect.NewRequest(&semperv1.ListDutiesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	win := list.Msg.Duties[0].RecentWindows
	if len(win) != 1 || !win[0].DueAt.AsTime().Equal(due) || win[0].State != semperv1.DutyWindowState_DUTY_WINDOW_STATE_MISSED {
		t.Errorf("windows = %v", win)
	}
	snap, err := e.client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	var missed *semperv1.Interrupt
	for _, in := range snap.Msg.Interrupts {
		if in.Kind == semperv1.InterruptKind_INTERRUPT_KIND_MISSED_DUTY {
			missed = in
		}
	}
	if missed == nil || missed.DutyId != "blog-daily" || !missed.DutyDueAt.AsTime().Equal(due) || missed.BotKey != "testbot:bot-a" {
		t.Errorf("missed interrupt = %v", missed)
	}
}
