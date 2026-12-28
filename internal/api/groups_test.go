package api

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

// groupEnv has agents in every state a member can be in, the writer as the
// sender and the group recorder, and Hermes running without sends.
func groupEnv(t *testing.T) *env {
	t.Helper()
	var e *env
	return groupEnvWith(t, nil, &e)
}

// groupEnvWith is groupEnv with more options; ep is set to the env before
// any call reaches the service, for recorders that need its writer.
func groupEnvWith(t *testing.T, extra func(*ServiceOptions), ep **env) *env {
	t.Helper()
	e := newEnv(t, time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) {
		o.Sender = SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
			return (*ep).w.RecordSend(ctx, p, botID, c)
		})
		o.Groups = e2w(ep)
		o.Notes = e2n(ep)
		if extra != nil {
			extra(o)
		}
		o.Providers = append(o.Providers, ProviderInfo{ID: "hermes", CredentialSource: "keychain"})
		o.Capabilities = func(p provider.ID) provider.Capabilities {
			return provider.Capabilities{Send: p == "testbot"}
		}
		o.SendAllowed = func(_ provider.ID, botID string) error {
			if botID == "test-only" {
				return errors.New("this dev build sends only to the agents you allow")
			}
			return nil
		}
	})
	*ep = e
	*e.clock = time.Date(2026, 11, 13, 8, 0, 0, 0, time.UTC)
	ctx := context.Background()
	raw := json.RawMessage(`{}`)
	if err := e.w.RecordRoster(ctx, "testbot", []provider.Bot{
		{ID: "blog", Name: "blog", Raw: raw},
		{ID: "research", Name: "research", Raw: raw},
		{ID: "quiet", Name: "quiet", Hidden: true, Raw: raw},
		{ID: "team", Name: "team", IsGroup: true, MemberIDs: []string{"blog"}, Raw: raw},
		{ID: "test-only", Name: "test-only", Raw: raw},
		{ID: "oldie", Name: "oldie", Raw: raw},
	}); err != nil {
		t.Fatal(err)
	}
	// oldie leaves Testbot.
	if err := e.w.RecordRoster(ctx, "testbot", []provider.Bot{
		{ID: "blog", Name: "blog", Raw: raw}, {ID: "research", Name: "research", Raw: raw}, {ID: "quiet", Name: "quiet", Hidden: true, Raw: raw},
		{ID: "team", Name: "team", IsGroup: true, MemberIDs: []string{"blog"}, Raw: raw}, {ID: "test-only", Name: "test-only", Raw: raw},
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.w.RecordRoster(ctx, "hermes", []provider.Bot{{ID: "builder", Name: "builder", Raw: raw}}); err != nil {
		t.Fatal(err)
	}
	if err := e.w.RecordRoster(ctx, "claude", []provider.Bot{{ID: "agent_1", Name: "helper", Raw: raw}}); err != nil {
		t.Fatal(err)
	}
	return e
}

// e2w is the writer as a GroupRecorder, read once the env exists.
func e2w(e **env) GroupRecorder {
	return GroupRecorderFunc(func(ctx context.Context, c engine.CommandInput, base string) (engine.GroupRow, error) {
		return (*e).w.RecordGroup(ctx, c, base)
	})
}

func save(t *testing.T, e *env, req *semperv1.SaveGroupRequest) *semperv1.Group {
	t.Helper()
	res, err := e.client.SaveGroup(context.Background(), connect.NewRequest(req))
	if err != nil {
		t.Fatalf("save %v: %v", req, err)
	}
	return res.Msg.Group
}

func TestAGroupIsSavedEditedArchivedAndRestored(t *testing.T) {
	e := groupEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := watch(t, e, ctx, uint64(e.hub.Head()))

	g := save(t, e, &semperv1.SaveGroupRequest{Name: " Launch team ", MemberBotKeys: []string{"testbot:blog", "testbot:research"},
		Note: "You are working on the v2 launch.", CopiedFrom: "batch:b-1"})
	if !strings.HasPrefix(g.Id, "grp_") || g.Name != "Launch team" || g.Version == "" || len(g.Members) != 2 || g.Note == "" ||
		g.CopiedFrom != "batch:b-1" || g.CreatedAt == nil || g.Archived {
		t.Fatalf("group = %v", g)
	}
	for _, m := range g.Members {
		if m.State != semperv1.MemberState_MEMBER_STATE_READY {
			t.Errorf("member %v, want ready", m)
		}
	}
	if m := w.nextEvent(t); m.Type != engine.EvGroupSaved || m.GetGroup().GetId() != g.Id || len(m.GetGroup().GetMembers()) != 2 {
		t.Errorf("event = %v, want group.saved with the group", m)
	}
	snap, err := e.client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil || len(snap.Msg.Groups) != 1 || snap.Msg.Groups[0].Id != g.Id {
		t.Fatalf("snapshot groups = %v, %v", snap.Msg.GetGroups(), err)
	}

	// An edit needs the version the person saw, and a newer one refuses it.
	edit := &semperv1.SaveGroupRequest{GroupId: g.Id, Name: "Launch crew", MemberBotKeys: []string{"testbot:blog"}}
	if _, err := e.client.SaveGroup(ctx, connect.NewRequest(edit)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("an edit without base_version = %v", err)
	}
	edit.BaseVersion = "stale"
	if _, err := e.client.SaveGroup(ctx, connect.NewRequest(edit)); connect.CodeOf(err) != connect.CodeFailedPrecondition ||
		!strings.Contains(err.Error(), "This group changed on another device. Look again.") {
		t.Errorf("a stale edit = %v", err)
	}
	edit.BaseVersion = g.Version
	e2 := save(t, e, edit)
	if e2.Id != g.Id || e2.Name != "Launch crew" || len(e2.Members) != 1 || e2.Version == g.Version {
		t.Errorf("edited = %v", e2)
	}
	edit.GroupId = "grp_none"
	if _, err := e.client.SaveGroup(ctx, connect.NewRequest(edit)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("an edit of an unknown group = %v", err)
	}

	arch, err := e.client.ArchiveGroup(ctx, connect.NewRequest(&semperv1.ArchiveGroupRequest{GroupId: g.Id, Archived: true}))
	if err != nil || !arch.Msg.Group.Archived {
		t.Fatalf("archive = %v, %v", arch, err)
	}
	list, err := e.client.ListGroups(ctx, connect.NewRequest(&semperv1.ListGroupsRequest{}))
	if err != nil || len(list.Msg.Groups) != 1 || !list.Msg.Groups[0].Archived {
		t.Errorf("list = %v, %v", list, err)
	}
	if res, err := e.client.ArchiveGroup(ctx, connect.NewRequest(&semperv1.ArchiveGroupRequest{GroupId: g.Id})); err != nil || res.Msg.Group.Archived {
		t.Errorf("restore = %v, %v", res, err)
	}
	if _, err := e.client.ArchiveGroup(ctx, connect.NewRequest(&semperv1.ArchiveGroupRequest{GroupId: "grp_none", Archived: true})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("archive of an unknown group = %v", err)
	}
}

func TestSaveGroupChecksWhatThePersonGave(t *testing.T) {
	e := groupEnv(t)
	save(t, e, &semperv1.SaveGroupRequest{Name: "Launch team", MemberBotKeys: []string{"testbot:blog"}})
	many := []string{}
	for i := 0; i < 11; i++ {
		many = append(many, "testbot:blog"+strings.Repeat("x", i))
	}
	for _, tt := range []struct {
		name string
		req  *semperv1.SaveGroupRequest
		code connect.Code
		want string
	}{
		{"no name", &semperv1.SaveGroupRequest{Name: "  ", MemberBotKeys: []string{"testbot:blog"}}, connect.CodeInvalidArgument, "Give the group a name."},
		{"long name", &semperv1.SaveGroupRequest{Name: strings.Repeat("n", 61), MemberBotKeys: []string{"testbot:blog"}}, connect.CodeInvalidArgument, "60 characters"},
		{"no members", &semperv1.SaveGroupRequest{Name: "Empty"}, connect.CodeInvalidArgument, "Pick at least one agent."},
		{"eleven", &semperv1.SaveGroupRequest{Name: "Big", MemberBotKeys: many}, connect.CodeInvalidArgument, "A group holds at most 10 agents."},
		{"twice", &semperv1.SaveGroupRequest{Name: "Twice", MemberBotKeys: []string{"testbot:blog", "testbot:blog"}}, connect.CodeInvalidArgument, "only once"},
		{"bad key", &semperv1.SaveGroupRequest{Name: "Bad", MemberBotKeys: []string{"blog"}}, connect.CodeInvalidArgument, "provider:id"},
		{"unknown", &semperv1.SaveGroupRequest{Name: "Who", MemberBotKeys: []string{"testbot:nobody"}}, connect.CodeNotFound, "Semper does not know the agent testbot:nobody."},
		{"long note", &semperv1.SaveGroupRequest{Name: "Notes", MemberBotKeys: []string{"testbot:blog"}, Note: strings.Repeat("n", 2001)}, connect.CodeInvalidArgument, "2,000 characters"},
		{"secret note", &semperv1.SaveGroupRequest{Name: "Keys", MemberBotKeys: []string{"testbot:blog"}, Note: "use ghp_abcdefghijklmnopqrstuvwxyz0123"}, connect.CodeInvalidArgument,
			"This looks like a password or key. Semper does not send those to agents."},
		{"taken", &semperv1.SaveGroupRequest{Name: "launch TEAM", MemberBotKeys: []string{"testbot:research"}}, connect.CodeAlreadyExists, "Another group is called launch TEAM."},
	} {
		_, err := e.client.SaveGroup(context.Background(), connect.NewRequest(tt.req))
		if connect.CodeOf(err) != tt.code || err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want %v with %q", tt.name, err, tt.code, tt.want)
		}
	}
	if n := count(t, e, `SELECT COUNT(*) FROM inputs WHERE kind = 'command'`); n != 1 {
		t.Errorf("command inputs = %d, want only the first save", n)
	}
}

func TestEachMemberSaysWhetherItCanGetMessages(t *testing.T) {
	e := groupEnv(t)
	ctx := context.Background()
	if err := e.w.RecordHealth(ctx, "hermes", "auth_expired", "401"); err != nil {
		t.Fatal(err)
	}
	keys := []string{"testbot:blog", "testbot:oldie", "testbot:quiet", "testbot:team", "testbot:test-only", "hermes:builder", "claude:agent_1"}
	g := save(t, e, &semperv1.SaveGroupRequest{Name: "Everyone", MemberBotKeys: keys})
	// A member Semper no longer knows can only come from an older save.
	if _, err := e.w.RecordGroup(ctx, engine.CommandInput{Kind: engine.CommandGroupSave, Group: &engine.GroupCommand{ID: g.Id, Name: "Everyone",
		Members: append(keys[:7:7], "testbot:ghost")}}, g.Version); err != nil {
		t.Fatal(err)
	}
	list, err := e.client.ListGroups(ctx, connect.NewRequest(&semperv1.ListGroupsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*semperv1.GroupMember{}
	for _, m := range list.Msg.Groups[0].Members {
		got[m.BotKey] = m
	}
	for key, want := range map[string]struct {
		state semperv1.MemberState
		why   string
	}{
		"testbot:blog":      {semperv1.MemberState_MEMBER_STATE_READY, ""},
		"testbot:oldie":     {semperv1.MemberState_MEMBER_STATE_GONE, "Removed from testbot."},
		"testbot:quiet":     {semperv1.MemberState_MEMBER_STATE_HIDDEN, "Hidden in testbot. It still gets messages."},
		"testbot:team":      {semperv1.MemberState_MEMBER_STATE_CANNOT_SEND, "A testbot group chat. Add its agents one by one."},
		"testbot:test-only": {semperv1.MemberState_MEMBER_STATE_DEV_BLOCKED, "Not sent while testing."},
		"hermes:builder":    {semperv1.MemberState_MEMBER_STATE_PROVIDER_DOWN, "Hermes refused Semper's key."},
		"claude:agent_1":    {semperv1.MemberState_MEMBER_STATE_PROVIDER_DOWN, "Semper is not connected to Claude."},
		"testbot:ghost":     {semperv1.MemberState_MEMBER_STATE_UNKNOWN, "Semper does not know this agent."},
	} {
		m := got[key]
		if m == nil || m.State != want.state || m.Why != want.why {
			t.Errorf("%s = %v, want %v %q", key, m, want.state, want.why)
		}
	}

	// A provider that is up but cannot take messages.
	if err := e.w.RecordHealth(ctx, "hermes", "ok", ""); err != nil {
		t.Fatal(err)
	}
	list, _ = e.client.ListGroups(ctx, connect.NewRequest(&semperv1.ListGroupsRequest{}))
	for _, m := range list.Msg.Groups[0].Members {
		if m.BotKey == "hermes:builder" && (m.State != semperv1.MemberState_MEMBER_STATE_CANNOT_SEND || m.Why != "Semper can read builder but cannot message it.") {
			t.Errorf("builder = %v, want cannot send", m)
		}
	}
}

func TestASendToAGroupGoesOnlyToItsMembers(t *testing.T) {
	e := groupEnv(t)
	ctx := context.Background()
	g := save(t, e, &semperv1.SaveGroupRequest{Name: "Launch team", MemberBotKeys: []string{"testbot:blog", "testbot:research"}})
	send := func(bot, group string) error {
		_, err := e.client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: bot, Text: "Draft the changelog",
			ClientRequestId: bot + group, BatchId: "b-1", GroupId: group}))
		return err
	}
	if err := send("testbot:blog", g.Id); err != nil {
		t.Fatal(err)
	}
	if err := send("testbot:quiet", g.Id); connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "not in this group") {
		t.Errorf("a send to a non-member = %v", err)
	}
	if err := send("testbot:research", "grp_none"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("a send to an unknown group = %v", err)
	}
	batches, err := e.client.ListBatches(ctx, connect.NewRequest(&semperv1.ListBatchesRequest{GroupId: g.Id}))
	if err != nil || len(batches.Msg.Batches) != 1 || batches.Msg.Batches[0].GroupId != g.Id || len(batches.Msg.Batches[0].Sends) != 1 {
		t.Errorf("group batches = %v, %v", batches, err)
	}
	list, _ := e.client.ListGroups(ctx, connect.NewRequest(&semperv1.ListGroupsRequest{}))
	if list.Msg.Groups[0].LastUsedAt == nil {
		t.Error("the group was not marked used")
	}
	if _, err := e.client.ArchiveGroup(ctx, connect.NewRequest(&semperv1.ArchiveGroupRequest{GroupId: g.Id, Archived: true})); err != nil {
		t.Fatal(err)
	}
	if err := send("testbot:research", g.Id); connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "archived") {
		t.Errorf("a send to an archived group = %v", err)
	}
}

func TestWithoutARecorderGroupsCannotBeChanged(t *testing.T) {
	e := newEnv(t, time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), nil)
	_, err := e.client.SaveGroup(context.Background(), connect.NewRequest(&semperv1.SaveGroupRequest{Name: "x", MemberBotKeys: []string{"testbot:a"}}))
	if connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("err = %v, want unimplemented", err)
	}
}
