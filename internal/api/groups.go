package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/secrets"
)

// Saved groups (DECISIONS 050). Saving and
// archiving are command inputs; a member's state is worked out when the
// group is read, from the agents, the providers and the dev guardrail.

const (
	maxGroupName = 60
	maxGroupNote = 2000
	maxCopied    = 200
)

// GroupRecorder records a group command (the writer's RecordGroup).
type GroupRecorder interface {
	RecordGroup(ctx context.Context, c engine.CommandInput, baseVersion string) (engine.GroupRow, error)
}

// GroupRecorderFunc is a GroupRecorder.
type GroupRecorderFunc func(ctx context.Context, c engine.CommandInput, baseVersion string) (engine.GroupRow, error)

func (f GroupRecorderFunc) RecordGroup(ctx context.Context, c engine.CommandInput, baseVersion string) (engine.GroupRow, error) {
	return f(ctx, c, baseVersion)
}

func errNoGroups() error {
	return refuse(connect.CodeUnimplemented, "Groups cannot be changed in this Semper.")
}

// groupWorld is what a member's state is worked out from, read once per answer.
type groupWorld struct {
	bots    map[string]engine.BotRow // by API bot key
	health  map[provider.ID]string
	running map[provider.ID]bool
}

func (s *Service) groupWorld(ctx context.Context, q engine.Queryer) (groupWorld, error) {
	w := groupWorld{bots: map[string]engine.BotRow{}, health: map[provider.ID]string{}, running: map[provider.ID]bool{}}
	bots, err := engine.AllBots(ctx, q)
	if err != nil {
		return w, internal("agents", err)
	}
	for _, b := range bots {
		w.bots[BotKey(b.Provider, b.BotID)] = b
	}
	provs, err := engine.Providers(ctx, q)
	if err != nil {
		return w, internal("providers", err)
	}
	for _, p := range provs {
		w.health[p.Provider] = p.Health
	}
	for _, info := range s.providerInfos() {
		w.running[info.ID] = true
	}
	return w, nil
}

// member is one member of a group as the person sees it now.
func (s *Service) member(w groupWorld, key string) *semperv1.GroupMember {
	out := &semperv1.GroupMember{BotKey: key, State: semperv1.MemberState_MEMBER_STATE_READY}
	set := func(st semperv1.MemberState, why string) *semperv1.GroupMember {
		out.State, out.Why = st, why
		return out
	}
	b, known := w.bots[key]
	if !known {
		return set(semperv1.MemberState_MEMBER_STATE_UNKNOWN, "Semper does not know this agent.")
	}
	app := appName(b.Provider)
	name := b.Name
	if name == "" {
		name = b.BotID
	}
	switch {
	case b.Gone && b.Provider == SemperProvider:
		return set(semperv1.MemberState_MEMBER_STATE_GONE, "Archived.")
	case b.Gone:
		return set(semperv1.MemberState_MEMBER_STATE_GONE, "Removed from "+app+".")
	case b.IsGroup:
		return set(semperv1.MemberState_MEMBER_STATE_CANNOT_SEND, "A "+app+" group chat. Add its agents one by one.")
	case !w.running[b.Provider]:
		return set(semperv1.MemberState_MEMBER_STATE_PROVIDER_DOWN, "Semper is not connected to "+app+".")
	case w.health[b.Provider] == "auth_expired":
		return set(semperv1.MemberState_MEMBER_STATE_PROVIDER_DOWN, app+" refused Semper's key.")
	case w.health[b.Provider] == "disconnected":
		return set(semperv1.MemberState_MEMBER_STATE_PROVIDER_DOWN, "Semper cannot reach "+app+".")
	case !s.canSend(b.Provider):
		return set(semperv1.MemberState_MEMBER_STATE_CANNOT_SEND, "Semper can read "+name+" but cannot message it.")
	case s.opt.SendAllowed != nil && s.opt.SendAllowed(b.Provider, b.BotID) != nil:
		return set(semperv1.MemberState_MEMBER_STATE_DEV_BLOCKED, "Not sent while testing.")
	case b.Hidden:
		return set(semperv1.MemberState_MEMBER_STATE_HIDDEN, "Hidden in "+app+". It still gets messages.")
	}
	return out
}

// canSend reports whether Semper can message a provider's agents.
func (s *Service) canSend(p provider.ID) bool {
	if s.opt.Sender == nil {
		return false
	}
	if s.opt.Capabilities == nil {
		return true
	}
	return s.opt.Capabilities(p).Send
}

func (s *Service) toGroup(w groupWorld, g engine.GroupRow) *semperv1.Group {
	out := &semperv1.Group{
		Id: g.ID, Name: g.Name, Note: g.Note, CopiedFrom: g.CopiedFrom, Version: g.Version,
		CreatedAt: ts(g.CreatedAt), UpdatedAt: ts(g.UpdatedAt), LastUsedAt: tsPtr(g.LastUsedAt), Archived: g.Archived,
	}
	for _, k := range g.Members {
		out.Members = append(out.Members, s.member(w, k))
	}
	return out
}

// groups reads every group with its members' states.
func (s *Service) groups(ctx context.Context, q engine.Queryer) ([]*semperv1.Group, error) {
	rows, err := engine.AllGroups(ctx, q)
	if err != nil {
		return nil, internal("groups", err)
	}
	w, err := s.groupWorld(ctx, q)
	if err != nil {
		return nil, err
	}
	out := make([]*semperv1.Group, 0, len(rows))
	for _, g := range rows {
		out = append(out, s.toGroup(w, g))
	}
	return out, nil
}

// groupEntity is a group after an event, for WatchEvents.
func (s *Service) groupEntity(ctx context.Context, g engine.GroupRow) *semperv1.Group {
	w, err := s.groupWorld(ctx, steady{s.opt.Reader})
	if err != nil {
		s.opt.Logger.Warn("group event without member states", "group", g.ID, "err", err)
	}
	return s.toGroup(w, g)
}

// ListGroups returns every saved group, archived ones too.
func (s *Service) ListGroups(ctx context.Context, _ *connect.Request[semperv1.ListGroupsRequest]) (*connect.Response[semperv1.ListGroupsResponse], error) {
	gs, err := s.groups(ctx, steady{s.opt.Reader})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&semperv1.ListGroupsResponse{Groups: gs}), nil
}

// SaveGroup checks a group and records it as a command. A new group gets
// id("grp", command id); an edit must name the version the person saw.
func (s *Service) SaveGroup(ctx context.Context, req *connect.Request[semperv1.SaveGroupRequest]) (*connect.Response[semperv1.SaveGroupResponse], error) {
	if s.opt.Groups == nil {
		return nil, errNoGroups()
	}
	m := req.Msg
	name := strings.TrimSpace(m.Name)
	switch n := utf8.RuneCountInString(name); {
	case n == 0:
		return nil, refuse(connect.CodeInvalidArgument, "Give the group a name.")
	case n > maxGroupName:
		return nil, refuse(connect.CodeInvalidArgument, fmt.Sprintf("A group's name has at most %d characters.", maxGroupName))
	}
	if utf8.RuneCountInString(m.Note) > maxGroupNote {
		return nil, refuse(connect.CodeInvalidArgument, "A group's note has at most 2,000 characters.")
	}
	if secrets.LooksLikeCredential(m.Note, secrets.Default) || secrets.LooksLikeCredential(name, secrets.Default) {
		return nil, refuse(connect.CodeInvalidArgument, "This looks like a password or key. Semper does not send those to agents.")
	}
	if len(m.CopiedFrom) > maxCopied {
		return nil, refuse(connect.CodeInvalidArgument, "copied_from is too long.")
	}
	if m.GroupId != "" && m.BaseVersion == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("an edit needs base_version: the version you saw"))
	}
	members, err := s.checkMembers(ctx, m.GroupId, m.MemberBotKeys)
	if err != nil {
		return nil, err
	}
	id := m.GroupId
	if id == "" {
		cmd, err := newNonce()
		if err != nil {
			return nil, internal("command id", err)
		}
		id = engine.ID("grp", cmd)
	}
	c := engine.CommandInput{Kind: engine.CommandGroupSave, Group: &engine.GroupCommand{ID: id, Name: name, Members: members,
		Note: m.Note, CopiedFrom: m.CopiedFrom}}
	g, err := s.opt.Groups.RecordGroup(ctx, c, m.BaseVersion)
	if err != nil {
		return nil, groupRefusal(err, name)
	}
	w, err := s.groupWorld(ctx, steady{s.opt.Reader})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&semperv1.SaveGroupResponse{Group: s.toGroup(w, g)}), nil
}

// checkMembers checks 1 to 10 members, each a known agent and listed once.
// A member the group already has may stay even when Semper no longer knows it.
func (s *Service) checkMembers(ctx context.Context, groupID string, keys []string) ([]string, error) {
	switch {
	case len(keys) == 0:
		return nil, refuse(connect.CodeInvalidArgument, "Pick at least one agent.")
	case len(keys) > engine.MaxGroupMembers:
		return nil, refuse(connect.CodeInvalidArgument, "A group holds at most 10 agents.")
	}
	q := steady{s.opt.Reader}
	had := map[string]bool{}
	if groupID != "" {
		g, ok, err := engine.GroupByID(ctx, q, groupID)
		if err != nil {
			return nil, internal("group", err)
		}
		if ok {
			for _, k := range g.Members {
				had[k] = true
			}
		}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		p, id, ok := SplitBotKey(k)
		if !ok {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("member %q must be provider:id", k))
		}
		if seen[k] {
			return nil, refuse(connect.CodeInvalidArgument, "Each agent can be in a group only once.")
		}
		seen[k] = true
		if !had[k] {
			_, known, err := engine.BotByID(ctx, q, p, id)
			if err != nil {
				return nil, internal("agent", err)
			}
			if !known {
				return nil, refuse(connect.CodeNotFound, "Semper does not know the agent "+k+".")
			}
		}
		out = append(out, k)
	}
	return out, nil
}

// groupRefusal turns the writer's refusals into one plain sentence.
func groupRefusal(err error, name string) error {
	switch {
	case errors.Is(err, engine.ErrStaleGroup):
		return refuse(connect.CodeFailedPrecondition, "This group changed on another device. Look again.")
	case errors.Is(err, engine.ErrGroupNameTaken):
		return refuse(connect.CodeAlreadyExists, "Another group is called "+name+".")
	case errors.Is(err, engine.ErrNotFound):
		return refuse(connect.CodeNotFound, "There is no such group.")
	}
	return internal("save the group", err)
}

// ArchiveGroup archives a group, or restores it. Past sends keep its name.
func (s *Service) ArchiveGroup(ctx context.Context, req *connect.Request[semperv1.ArchiveGroupRequest]) (*connect.Response[semperv1.ArchiveGroupResponse], error) {
	if s.opt.Groups == nil {
		return nil, errNoGroups()
	}
	m := req.Msg
	cur, ok, err := engine.GroupByID(ctx, steady{s.opt.Reader}, m.GroupId)
	if err != nil {
		return nil, internal("group", err)
	}
	if !ok {
		return nil, refuse(connect.CodeNotFound, "There is no such group.")
	}
	c := engine.CommandInput{Kind: engine.CommandGroupArchive, Group: &engine.GroupCommand{ID: m.GroupId, Archived: m.Archived}}
	g, err := s.opt.Groups.RecordGroup(ctx, c, "")
	if err != nil {
		return nil, groupRefusal(err, cur.Name)
	}
	w, err := s.groupWorld(ctx, steady{s.opt.Reader})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&semperv1.ArchiveGroupResponse{Group: s.toGroup(w, g)}), nil
}

// checkGroupSend refuses a send that names a group the agent is not in, an
// archived group or one Semper does not have.
func (s *Service) checkGroupSend(ctx context.Context, groupID, botKey string) error {
	if groupID == "" {
		return nil
	}
	g, ok, err := engine.GroupByID(ctx, steady{s.opt.Reader}, groupID)
	switch {
	case err != nil:
		return internal("group", err)
	case !ok:
		return refuse(connect.CodeNotFound, "There is no such group.")
	case g.Archived:
		return refuse(connect.CodeFailedPrecondition, g.Name+" is archived. Restore it to send to it.")
	}
	for _, k := range g.Members {
		if k == botKey {
			return nil
		}
	}
	return refuse(connect.CodeInvalidArgument, "This agent is not in this group.")
}
