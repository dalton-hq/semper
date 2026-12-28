package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

// noteEnv is groupEnv, which has the writer as the note recorder too.
func noteEnv(t *testing.T) *env {
	t.Helper()
	return groupEnv(t)
}

// e2n is the writer as a NoteRecorder, read once the env exists.
func e2n(e **env) NoteRecorder {
	return NoteRecorderFunc(func(ctx context.Context, c engine.CommandInput) (engine.NoteRow, error) {
		return (*e).w.RecordNote(ctx, c)
	})
}

func pin(t *testing.T, e *env, req *semperv1.PinNoteRequest) *semperv1.Note {
	t.Helper()
	res, err := e.client.PinNote(context.Background(), connect.NewRequest(req))
	if err != nil {
		t.Fatalf("pin %v: %v", req, err)
	}
	return res.Msg.Note
}

func snapshot(t *testing.T, e *env) *semperv1.GetSnapshotResponse {
	t.Helper()
	res, err := e.client.GetSnapshot(context.Background(), connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	return res.Msg
}

func TestANoteIsPinnedAndRemoved(t *testing.T) {
	e := noteEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := watch(t, e, ctx, uint64(e.hub.Head()))

	until := e.now.Add(48 * time.Hour)
	n := pin(t, e, &semperv1.PinNoteRequest{Text: " Freeze deploys until Monday. ", Scope: semperv1.NoteScope_NOTE_SCOPE_EVERYONE, Until: timestamppb.New(until)})
	if !strings.HasPrefix(n.Id, "note_") || n.Text != "Freeze deploys until Monday." || n.Scope != semperv1.NoteScope_NOTE_SCOPE_EVERYONE ||
		n.PinnedAt == nil || !n.Until.AsTime().Equal(until.Truncate(time.Millisecond)) || n.RemovedAt != nil || n.ApproxTokens != 7 {
		t.Fatalf("note = %v", n)
	}
	if m := w.nextEvent(t); m.Type != engine.EvNotePinned || m.GetNote().GetId() != n.Id {
		t.Errorf("event = %v, want note.pinned with the note", m)
	}
	if s := snapshot(t, e); len(s.Notes) != 1 || s.Notes[0].Id != n.Id {
		t.Errorf("snapshot notes = %v", s.Notes)
	}
	if got := count(t, e, `SELECT COUNT(*) FROM outbox`); got != 0 {
		t.Errorf("outbox rows = %d: pinning a note sends nothing", got)
	}

	res, err := e.client.RemoveNote(ctx, connect.NewRequest(&semperv1.RemoveNoteRequest{NoteId: n.Id}))
	if err != nil || res.Msg.Note.RemovedAt == nil || res.Msg.Note.RemovedWhy != "removed" {
		t.Fatalf("remove = %v, %v", res, err)
	}
	if m := w.nextEvent(t); m.Type != engine.EvNoteRemoved || m.GetNote().GetRemovedAt() == nil {
		t.Errorf("event = %v, want note.removed", m)
	}
	if s := snapshot(t, e); len(s.Notes) != 0 {
		t.Errorf("snapshot notes after removal = %v, want none", s.Notes)
	}
	if _, err := e.client.RemoveNote(ctx, connect.NewRequest(&semperv1.RemoveNoteRequest{NoteId: "note_none"})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("remove an unknown note = %v", err)
	}
}

func TestPinNoteChecksWhatThePersonGave(t *testing.T) {
	e := noteEnv(t)
	ctx := context.Background()
	g := save(t, e, &semperv1.SaveGroupRequest{Name: "Launch team", MemberBotKeys: []string{"testbot:blog"}})
	old := save(t, e, &semperv1.SaveGroupRequest{Name: "Old team", MemberBotKeys: []string{"testbot:blog"}})
	if _, err := e.client.ArchiveGroup(ctx, connect.NewRequest(&semperv1.ArchiveGroupRequest{GroupId: old.Id, Archived: true})); err != nil {
		t.Fatal(err)
	}
	every := semperv1.NoteScope_NOTE_SCOPE_EVERYONE
	eleven := []string{}
	for i := 0; i < 11; i++ {
		eleven = append(eleven, "testbot:blog")
	}
	for _, tt := range []struct {
		name string
		req  *semperv1.PinNoteRequest
		code connect.Code
		want string
	}{
		{"empty", &semperv1.PinNoteRequest{Text: "  ", Scope: every}, connect.CodeInvalidArgument, "Write the note first."},
		{"long", &semperv1.PinNoteRequest{Text: strings.Repeat("n", 1001), Scope: every}, connect.CodeInvalidArgument, "1,000 characters"},
		{"secret", &semperv1.PinNoteRequest{Text: "the key is ghp_abcdefghijklmnopqrstuvwxyz0123", Scope: every}, connect.CodeInvalidArgument,
			"This looks like a password or key. Semper does not send those to agents."},
		{"no scope", &semperv1.PinNoteRequest{Text: "Hi"}, connect.CodeInvalidArgument, "Say who the note is for"},
		{"unknown group", &semperv1.PinNoteRequest{Text: "Hi", Scope: semperv1.NoteScope_NOTE_SCOPE_GROUP, GroupId: "grp_none"}, connect.CodeNotFound, "There is no such group."},
		{"archived group", &semperv1.PinNoteRequest{Text: "Hi", Scope: semperv1.NoteScope_NOTE_SCOPE_GROUP, GroupId: old.Id}, connect.CodeFailedPrecondition, "Old team is archived."},
		{"no agents", &semperv1.PinNoteRequest{Text: "Hi", Scope: semperv1.NoteScope_NOTE_SCOPE_AGENTS}, connect.CodeInvalidArgument, "Pick at least one agent."},
		{"eleven agents", &semperv1.PinNoteRequest{Text: "Hi", Scope: semperv1.NoteScope_NOTE_SCOPE_AGENTS, BotKeys: eleven}, connect.CodeInvalidArgument, "at most 10 agents"},
		{"unknown agent", &semperv1.PinNoteRequest{Text: "Hi", Scope: semperv1.NoteScope_NOTE_SCOPE_AGENTS, BotKeys: []string{"testbot:nobody"}}, connect.CodeNotFound,
			"Semper does not know the agent testbot:nobody."},
		{"past", &semperv1.PinNoteRequest{Text: "Hi", Scope: every, Until: timestamppb.New(e.now.Add(-time.Minute))}, connect.CodeInvalidArgument,
			"An end date must be in the future."},
	} {
		_, err := e.client.PinNote(ctx, connect.NewRequest(tt.req))
		if connect.CodeOf(err) != tt.code || err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want %v with %q", tt.name, err, tt.code, tt.want)
		}
	}
	pin(t, e, &semperv1.PinNoteRequest{Text: "For the team.", Scope: semperv1.NoteScope_NOTE_SCOPE_GROUP, GroupId: g.Id})
	pin(t, e, &semperv1.PinNoteRequest{Text: "For two.", Scope: semperv1.NoteScope_NOTE_SCOPE_AGENTS, BotKeys: []string{"testbot:blog", "hermes:builder"}})
	for i := 0; i < 8; i++ {
		pin(t, e, &semperv1.PinNoteRequest{Text: "Note", Scope: every})
	}
	if _, err := e.client.PinNote(ctx, connect.NewRequest(&semperv1.PinNoteRequest{Text: "One more", Scope: every})); connect.CodeOf(err) != connect.CodeFailedPrecondition ||
		!strings.Contains(err.Error(), "At most 10 notes can be pinned at once. Remove one first.") {
		t.Errorf("an eleventh note = %v", err)
	}
	if n := count(t, e, `SELECT COUNT(*) FROM inputs WHERE kind = 'command' AND CAST(payload AS TEXT) LIKE '%note_pin%'`); n != 10 {
		t.Errorf("pin inputs = %d, want 10", n)
	}
}

func TestPinNoteNeedsARecorder(t *testing.T) {
	e := newEnv(t, time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), nil)
	_, err := e.client.PinNote(context.Background(), connect.NewRequest(&semperv1.PinNoteRequest{Text: "Hi", Scope: semperv1.NoteScope_NOTE_SCOPE_EVERYONE}))
	if connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("err = %v, want unimplemented", err)
	}
}

// TestANoteGoesOnceWithTheNextMessage: a send carries a note only when its
// text has it and the agent has not had it; the provider taking the send
// delivers it, and the snapshot says so (DECISIONS 110).
func TestANoteGoesOnceWithTheNextMessage(t *testing.T) {
	e := noteEnv(t)
	ctx := context.Background()
	n := pin(t, e, &semperv1.PinNoteRequest{Text: "Freeze deploys until Monday.", Scope: semperv1.NoteScope_NOTE_SCOPE_EVERYONE})
	text := "Note pinned in Semper on 13 Nov: Freeze deploys until Monday.\n\nDraft the changelog"
	send := func(bot, req, text string) (*semperv1.SendPromptResponse, error) {
		res, err := e.client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: bot, Text: text, ClientRequestId: req, NoteIds: []string{n.Id}}))
		if err != nil {
			return nil, err
		}
		return res.Msg, nil
	}
	if _, err := send("testbot:blog", "r0", "Draft the changelog"); connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "is not in the message") {
		t.Errorf("a note left out of the text = %v", err)
	}
	if _, err := send("testbot:blog", "r0b", strings.Replace(text, "Monday", "Tuesday", 1)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a changed note = %v", err)
	}
	res, err := send("testbot:blog", "r1", text)
	if err != nil {
		t.Fatalf("send with its note = %v", err)
	}
	if _, err := send("testbot:blog", "r2", text); connect.CodeOf(err) != connect.CodeFailedPrecondition ||
		!strings.Contains(err.Error(), "The notes changed since you looked. Look again.") {
		t.Errorf("the note a second time = %v", err)
	}
	if _, err := send("testbot:research", "r3", text); err != nil {
		t.Errorf("another agent = %v", err)
	}

	states := func() map[string]semperv1.NoteDeliveryState {
		out := map[string]semperv1.NoteDeliveryState{}
		for _, d := range snapshot(t, e).Notes[0].Deliveries {
			out[d.BotKey] = d.State
			if d.How != "message" || d.At == nil {
				t.Errorf("delivery = %v", d)
			}
		}
		return out
	}
	if got := states(); got["testbot:blog"] != semperv1.NoteDeliveryState_NOTE_DELIVERY_STATE_QUEUED {
		t.Errorf("before delivery = %v", got)
	}
	row, ok, err := engine.OutboxByNonce(ctx, e.db.Reader(), res.Nonce)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	row.State = engine.OutboxDone
	if err := e.w.UpdateOutbox(ctx, row, engine.SendAccepted); err != nil {
		t.Fatal(err)
	}
	if got := states(); got["testbot:blog"] != semperv1.NoteDeliveryState_NOTE_DELIVERY_STATE_DELIVERED || got["testbot:research"] != semperv1.NoteDeliveryState_NOTE_DELIVERY_STATE_QUEUED {
		t.Errorf("after delivery = %v", got)
	}
}

func TestTheSnapshotSaysWhoEveryoneReaches(t *testing.T) {
	e := noteEnv(t)
	got := map[string]semperv1.MemberState{}
	for _, m := range snapshot(t, e).Everyone {
		got[m.BotKey] = m.State
	}
	want := map[string]semperv1.MemberState{
		"testbot:blog":      semperv1.MemberState_MEMBER_STATE_READY,
		"testbot:research":  semperv1.MemberState_MEMBER_STATE_READY,
		"testbot:quiet":     semperv1.MemberState_MEMBER_STATE_HIDDEN,
		"testbot:test-only": semperv1.MemberState_MEMBER_STATE_DEV_BLOCKED,
		"hermes:builder":    semperv1.MemberState_MEMBER_STATE_CANNOT_SEND,
		"claude:agent_1":    semperv1.MemberState_MEMBER_STATE_PROVIDER_DOWN,
	}
	if len(got) != len(want) {
		t.Errorf("everyone = %v, want %v (no gone agents, no provider groups)", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
}

func TestSuggestTargetsSuggestsAgentsThatCanGetMessages(t *testing.T) {
	e := noteEnv(t)
	ctx := context.Background()
	raw := json.RawMessage(`{}`)
	if err := e.w.RecordRoster(ctx, "testbot", []provider.Bot{
		{ID: "blog", Name: "blog", Description: "Drafts posts and opens pull requests on the site.", Raw: raw},
		{ID: "research", Name: "research", Description: "Writes a weekly brief on reliability tooling.", Raw: raw},
		{ID: "test-only", Name: "test-only", Description: "Drafts the changelog every week.", Raw: raw},
	}); err != nil {
		t.Fatal(err)
	}
	g := save(t, e, &semperv1.SaveGroupRequest{Name: "Launch team", MemberBotKeys: []string{"testbot:blog"}})
	before := count(t, e, `SELECT COUNT(*) FROM inputs`)

	ask := func(text string) *semperv1.SuggestTargetsResponse {
		res, err := e.client.SuggestTargets(ctx, connect.NewRequest(&semperv1.SuggestTargetsRequest{Text: text}))
		if err != nil {
			t.Fatalf("suggest %q: %v", text, err)
		}
		return res.Msg
	}
	r := ask("draft the changelog for Friday")
	if len(r.Suggestions) != 1 || r.Suggestions[0].BotKey != "testbot:blog" || len(r.Suggestions[0].Reasons) == 0 || r.By != "rules" {
		t.Errorf("suggestions = %v, want blog only (test-only is blocked while testing)", r)
	}
	if r := ask("/ask tell the Launch team"); len(r.Suggestions) != 1 || r.Suggestions[0].GroupId != g.Id || r.Suggestions[0].BotKey != "" {
		t.Errorf("a named group = %v", r)
	}
	if r := ask("what is the weather"); len(r.Suggestions) != 0 || r.Note != "No clear match. Pick agents yourself." {
		t.Errorf("no match = %v", r)
	}
	if _, err := e.client.SuggestTargets(ctx, connect.NewRequest(&semperv1.SuggestTargetsRequest{Text: strings.Repeat("x", 2001)})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a long text = %v", err)
	}
	if after := count(t, e, `SELECT COUNT(*) FROM inputs`); after != before {
		t.Errorf("inputs %d -> %d: SuggestTargets records nothing", before, after)
	}
	if got := count(t, e, `SELECT COUNT(*) FROM outbox`); got != 0 {
		t.Errorf("outbox rows = %d: SuggestTargets sends nothing", got)
	}
}
