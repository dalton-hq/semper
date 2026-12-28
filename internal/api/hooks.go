package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/hook"
	"github.com/dalton-hq/semper/internal/hook/door"
	"github.com/dalton-hq/semper/internal/hook/mailbox"
	"github.com/dalton-hq/semper/internal/provider"
)

// Hooks is the daemon's side of hooks (DECISIONS 218): what lives outside
// the database. Secrets live in the keychain only.
type Hooks interface {
	// Record records a hook command (the writer's RecordHook).
	Record(ctx context.Context, p provider.ID, botID string, c engine.CommandInput, baseVersion string) (engine.HookRow, error)
	// RecordFailure records a fire Semper could not queue.
	RecordFailure(ctx context.Context, h engine.HookInput) error
	// NewSecret makes a webhook hook's secret, keeps it in the keychain and
	// returns it, once.
	NewSecret(ctx context.Context, hookID string) (string, error)
	// ForgetSecret removes a webhook hook's secret.
	ForgetSecret(ctx context.Context, hookID string) error
	// Boundary is an event's fence: HMAC of its id with a key only the
	// keychain has, so nothing in the event can guess it.
	Boundary(eventID string) (string, error)
	// DoorURL is where the hooks door listens; "" when it does not.
	DoorURL() string
	Mailboxes(ctx context.Context) ([]MailboxInfo, error)
	ConnectMailbox(ctx context.Context, r MailboxRequest) (MailboxInfo, error)
	DisconnectMailbox(ctx context.Context, id string) error
}

// MailboxInfo is one mailbox, as Settings shows it. Never its password.
type MailboxInfo struct {
	ID, Preset, Address, Host string
	Port                      int
	VerifiesSenders           bool
	Aliases                   []string
	Status                    mailbox.Status
}

// MailboxRequest connects a mailbox. Password goes to the keychain only.
type MailboxRequest struct {
	Preset, Address, Host string
	Port                  int
	Password              string
	Aliases               []string
}

const (
	maxHookName = 80
	maxHookNote = 2000
)

var (
	hookKind    = map[string]semperv1.HookKind{hook.KindEmail: semperv1.HookKind_HOOK_KIND_EMAIL, hook.KindWebhook: semperv1.HookKind_HOOK_KIND_WEBHOOK}
	hookKindIn  = map[semperv1.HookKind]string{semperv1.HookKind_HOOK_KIND_EMAIL: hook.KindEmail, semperv1.HookKind_HOOK_KIND_WEBHOOK: hook.KindWebhook}
	hookState   = map[string]semperv1.HookState{hook.StateOff: semperv1.HookState_HOOK_STATE_OFF, hook.StateOn: semperv1.HookState_HOOK_STATE_ON, hook.StatePaused: semperv1.HookState_HOOK_STATE_PAUSED}
	hookStateIn = map[semperv1.HookState]string{semperv1.HookState_HOOK_STATE_OFF: hook.StateOff, semperv1.HookState_HOOK_STATE_ON: hook.StateOn, semperv1.HookState_HOOK_STATE_PAUSED: hook.StatePaused}
	hookInclude = map[string]semperv1.HookInclude{hook.IncludeFirstLines: semperv1.HookInclude_HOOK_INCLUDE_FIRST_LINES,
		hook.IncludeWhole: semperv1.HookInclude_HOOK_INCLUDE_WHOLE, hook.IncludeWhoAndWhat: semperv1.HookInclude_HOOK_INCLUDE_WHO_AND_WHAT}
	hookIncludeIn = map[semperv1.HookInclude]string{semperv1.HookInclude_HOOK_INCLUDE_FIRST_LINES: hook.IncludeFirstLines,
		semperv1.HookInclude_HOOK_INCLUDE_WHOLE: hook.IncludeWhole, semperv1.HookInclude_HOOK_INCLUDE_WHO_AND_WHAT: hook.IncludeWhoAndWhat}
)

// reasonWords say why an event was held or skipped.
var reasonWords = map[string]string{
	hook.ReasonPaused: "the hook was paused", hook.ReasonOff: "the hook was off", hook.ReasonDuplicate: "already seen",
	hook.ReasonOwnAddress: "from your own address or an agent's", hook.ReasonNewsletter: "a newsletter or a list",
	hook.ReasonAutoReply: "an automatic reply", hook.ReasonBounce: "a bounce", hook.ReasonBulk: "bulk mail",
	hook.ReasonNoReply: "from a no-reply address", hook.ReasonReply: "a reply in a thread",
	hook.ReasonRuleChanged: "the rule changed before it was read", hook.ReasonNotVerified: "sender not verified",
	hook.ReasonLate: "arrived while your Mac slept or Semper was off", hook.ReasonBurst: "too many at once",
	hook.ReasonOverLimit: "over the hour's limit", hook.ReasonDailyCap: "over the daily cap",
}

func errNoHooks() error {
	return refuse(connect.CodeUnimplemented, "Hooks are not available in this Semper.")
}

func (s *Service) toHook(h engine.HookRow, t engine.HookTally, boxes map[string]string) *semperv1.Hook {
	out := &semperv1.Hook{
		Id: h.ID, Name: h.Name, Kind: hookKind[h.Kind], SourceId: h.SourceID, BotKey: BotKey(h.Provider, h.BotID),
		Rule: &semperv1.HookRule{From: h.Rule.From, Words: h.Rule.Words, Except: h.Rule.Except, Folder: h.Rule.Folder, AnyThread: h.Rule.AnyThread},
		Note: h.Note, Include: hookInclude[h.Include], Position: int32(h.Position), State: hookState[h.State], PausedReason: h.PausedReason,
		Limits:            &semperv1.HookLimits{PerHour: int32(h.Limits.PerHour), PerDay: int32(h.Limits.PerDay), PerSenderHour: int32(h.Limits.PerSenderHour)},
		ConfirmationsLeft: int32(h.ConfirmationsLeft), Version: h.Version, CreatedAt: ts(h.CreatedAt), LastFiredAt: tsPtr(h.LastFiredAt),
		FiredToday: int32(t.Fired), Waiting: int32(t.Waiting), MailboxAddress: boxes[h.SourceID],
	}
	if h.Kind == hook.KindWebhook && s.opt.Hooks != nil {
		if u := s.opt.Hooks.DoorURL(); u != "" {
			out.Url = strings.TrimRight(u, "/") + door.Path(h.ID)
		}
	}
	return out
}

func (s *Service) mailboxAddresses(ctx context.Context) map[string]string {
	out := map[string]string{}
	if s.opt.Hooks == nil {
		return out
	}
	boxes, err := s.opt.Hooks.Mailboxes(ctx)
	if err != nil {
		s.opt.Logger.Warn("hooks without their mailboxes", "err", err)
	}
	for _, b := range boxes {
		out[b.ID] = b.Address
	}
	return out
}

func (s *Service) hookEntity(ctx context.Context, h engine.HookRow) *semperv1.Hook {
	tallies, err := engine.HookTallies(ctx, steady{s.opt.Reader}, s.opt.Now().Add(-24*time.Hour))
	if err != nil {
		s.opt.Logger.Warn("hook without its counts", "hook", h.ID, "err", err)
	}
	return s.toHook(h, tallies[h.ID], s.mailboxAddresses(ctx))
}

// ListHooks lists the hooks, in the order the first match wins.
func (s *Service) ListHooks(ctx context.Context, req *connect.Request[semperv1.ListHooksRequest]) (*connect.Response[semperv1.ListHooksResponse], error) {
	q := steady{s.opt.Reader}
	hooks, err := engine.AllHooks(ctx, q)
	if err != nil {
		return nil, internal("hooks", err)
	}
	tallies, err := engine.HookTallies(ctx, q, s.opt.Now().Add(-24*time.Hour))
	if err != nil {
		return nil, internal("hooks", err)
	}
	boxes := s.mailboxAddresses(ctx)
	out := &semperv1.ListHooksResponse{}
	if s.opt.Hooks != nil {
		out.DoorUrl = s.opt.Hooks.DoorURL()
	}
	for _, h := range hooks {
		if req.Msg.BotKey != "" && BotKey(h.Provider, h.BotID) != req.Msg.BotKey {
			continue
		}
		out.Hooks = append(out.Hooks, s.toHook(h, tallies[h.ID], boxes))
	}
	return connect.NewResponse(out), nil
}

// hookSendProblem is why Semper cannot send to an agent from a hook, in
// words, or "".
func (s *Service) hookSendProblem(ctx context.Context, p provider.ID, botID string) (string, error) {
	bot, ok, err := engine.BotByID(ctx, steady{s.opt.Reader}, p, botID)
	switch {
	case err != nil:
		return "", err
	case !ok:
		return "That agent is not in Semper.", nil
	case bot.IsGroup && !s.caps(p).GroupChats:
		return "This is a group chat: pick one of its agents.", nil
	case bot.Gone:
		return "This agent is gone.", nil
	}
	if s.opt.SendAllowed != nil {
		if err := s.opt.SendAllowed(p, botID); err != nil {
			return err.Error(), nil
		}
	}
	return "", nil
}

// SaveHook creates or edits a hook. A new hook starts off.
func (s *Service) SaveHook(ctx context.Context, req *connect.Request[semperv1.SaveHookRequest]) (*connect.Response[semperv1.SaveHookResponse], error) {
	if s.opt.Hooks == nil {
		return nil, errNoHooks()
	}
	in := req.Msg.Hook
	if in == nil {
		return nil, refuse(connect.CodeInvalidArgument, "Send the hook.")
	}
	q := steady{s.opt.Reader}
	var cur engine.HookRow
	exists := false
	if in.Id != "" {
		var err error
		cur, exists, err = engine.HookByID(ctx, q, in.Id)
		if err != nil {
			return nil, internal("hook", err)
		}
		if !exists || cur.Removed {
			return nil, refuse(connect.CodeNotFound, "That hook is gone.")
		}
	}
	name := strings.Join(strings.Fields(in.Name), " ")
	switch {
	case name == "":
		return nil, refuse(connect.CodeInvalidArgument, "Give the hook a name.")
	case utf8.RuneCountInString(name) > maxHookName:
		return nil, refuse(connect.CodeInvalidArgument, fmt.Sprintf("Keep the name under %d characters.", maxHookName))
	case utf8.RuneCountInString(in.Note) > maxHookNote:
		return nil, refuse(connect.CodeInvalidArgument, fmt.Sprintf("Keep the note under %d characters.", maxHookNote))
	}
	kind := hookKindIn[in.Kind]
	if exists {
		kind = cur.Kind // a hook's kind never changes
	}
	if kind == "" {
		return nil, refuse(connect.CodeInvalidArgument, "Pick email or webhook.")
	}
	p, botID, ok := SplitBotKey(in.BotKey)
	if !ok {
		return nil, refuse(connect.CodeInvalidArgument, "Pick the agent it sends to.")
	}
	why, err := s.hookSendProblem(ctx, p, botID)
	if err != nil {
		return nil, internal("agent", err)
	}
	if why != "" {
		return nil, refuse(connect.CodeFailedPrecondition, why)
	}
	rule := hook.Rule{}
	if in.Rule != nil {
		rule = hook.Rule{From: in.Rule.From, Words: in.Rule.Words, Except: in.Rule.Except, Folder: in.Rule.Folder, AnyThread: in.Rule.AnyThread}
	}
	rule = rule.Clean()
	if err := hook.Validate(kind, rule); err != nil {
		return nil, refuse(connect.CodeInvalidArgument, err.Error())
	}
	source := in.SourceId
	if kind == hook.KindEmail {
		if _, ok := s.mailboxAddresses(ctx)[source]; !ok {
			return nil, refuse(connect.CodeFailedPrecondition, "Connect a mailbox in Settings, Mailboxes, then pick it.")
		}
	} else {
		source = ""
	}
	include := hookIncludeIn[in.Include]
	if include == "" {
		include = hook.IncludeFirstLines
	}
	limits := hook.DefaultLimits()
	if l := in.Limits; l != nil {
		if l.PerHour > 0 {
			limits.PerHour = int(l.PerHour)
		}
		if l.PerDay > 0 {
			limits.PerDay = int(l.PerDay)
		}
		if l.PerSenderHour > 0 {
			limits.PerSenderHour = int(l.PerSenderHour)
		}
	}
	id := in.Id
	if id == "" {
		n, err := newNonce()
		if err != nil {
			return nil, internal("hook id", err)
		}
		id = engine.HookID(n)
	}
	c := engine.CommandInput{Kind: engine.CommandHookSave, Hook: &engine.HookCommand{
		ID: id, Name: name, Kind: kind, SourceID: source, Rule: rule, Note: strings.TrimSpace(in.Note), Include: include, Limits: limits.Clamp(),
	}}
	row, err := s.opt.Hooks.Record(ctx, p, botID, c, req.Msg.BaseVersion)
	if err != nil {
		return nil, hookRecordError(err)
	}
	out := &semperv1.SaveHookResponse{}
	if kind == hook.KindWebhook && (!exists || req.Msg.NewSecret) {
		if out.Secret, err = s.opt.Hooks.NewSecret(ctx, row.ID); err != nil {
			return nil, internal("hook secret", err)
		}
	}
	out.Hook = s.hookEntity(ctx, row)
	return connect.NewResponse(out), nil
}

func hookRecordError(err error) error {
	switch {
	case errors.Is(err, engine.ErrStaleHook):
		return refuse(connect.CodeAborted, "Someone changed this hook since you opened it. Open it again.")
	case errors.Is(err, engine.ErrHookRemoved), errors.Is(err, engine.ErrNotFound):
		return refuse(connect.CodeNotFound, "That hook is gone.")
	}
	return internal("record the hook", err)
}

// SetHookState turns a hook on, pauses it or turns it off; all pauses every
// hook that is on.
func (s *Service) SetHookState(ctx context.Context, req *connect.Request[semperv1.SetHookStateRequest]) (*connect.Response[semperv1.SetHookStateResponse], error) {
	if s.opt.Hooks == nil {
		return nil, errNoHooks()
	}
	m := req.Msg
	state := hookStateIn[m.State]
	if m.All {
		if _, err := s.opt.Hooks.Record(ctx, "", "", engine.CommandInput{Kind: engine.CommandHookState,
			Hook: &engine.HookCommand{State: hook.StatePaused, All: true}}, ""); err != nil {
			return nil, hookRecordError(err)
		}
		return connect.NewResponse(&semperv1.SetHookStateResponse{}), nil
	}
	if state == "" {
		return nil, refuse(connect.CodeInvalidArgument, "Say on, paused or off.")
	}
	h, ok, err := engine.HookByID(ctx, steady{s.opt.Reader}, m.HookId)
	if err != nil {
		return nil, internal("hook", err)
	}
	if !ok || h.Removed {
		return nil, refuse(connect.CodeNotFound, "That hook is gone.")
	}
	if state == hook.StateOn {
		why, err := s.hookSendProblem(ctx, h.Provider, h.BotID)
		if err != nil {
			return nil, internal("agent", err)
		}
		if why != "" {
			return nil, refuse(connect.CodeFailedPrecondition, why)
		}
		if h.Kind == hook.KindEmail {
			if _, ok := s.mailboxAddresses(ctx)[h.SourceID]; !ok {
				return nil, refuse(connect.CodeFailedPrecondition, "Its mailbox is not connected. Connect it in Settings, Mailboxes.")
			}
		}
	}
	row, err := s.opt.Hooks.Record(ctx, h.Provider, h.BotID, engine.CommandInput{Kind: engine.CommandHookState,
		Hook: &engine.HookCommand{ID: h.ID, State: state}}, "")
	if err != nil {
		return nil, hookRecordError(err)
	}
	return connect.NewResponse(&semperv1.SetHookStateResponse{Hook: s.hookEntity(ctx, row)}), nil
}

// RemoveHook removes a hook and forgets its secret.
func (s *Service) RemoveHook(ctx context.Context, req *connect.Request[semperv1.RemoveHookRequest]) (*connect.Response[semperv1.RemoveHookResponse], error) {
	if s.opt.Hooks == nil {
		return nil, errNoHooks()
	}
	h, ok, err := engine.HookByID(ctx, steady{s.opt.Reader}, req.Msg.HookId)
	if err != nil {
		return nil, internal("hook", err)
	}
	if !ok || h.Removed {
		return connect.NewResponse(&semperv1.RemoveHookResponse{}), nil
	}
	if _, err := s.opt.Hooks.Record(ctx, h.Provider, h.BotID, engine.CommandInput{Kind: engine.CommandHookRemove,
		Hook: &engine.HookCommand{ID: h.ID}}, ""); err != nil {
		return nil, hookRecordError(err)
	}
	if h.Kind == hook.KindWebhook {
		if err := s.opt.Hooks.ForgetSecret(ctx, h.ID); err != nil {
			s.opt.Logger.Warn("a removed hook's secret stayed in the keychain", "hook", h.ID, "err", err)
		}
	}
	return connect.NewResponse(&semperv1.RemoveHookResponse{}), nil
}

// DecideHookEvents sends or drops events that wait. Sending is the person's
// click on what the card showed, so it goes even when the hook is off.
func (s *Service) DecideHookEvents(ctx context.Context, req *connect.Request[semperv1.DecideHookEventsRequest]) (*connect.Response[semperv1.DecideHookEventsResponse], error) {
	if s.opt.Hooks == nil {
		return nil, errNoHooks()
	}
	m := req.Msg
	q := steady{s.opt.Reader}
	h, ok, err := engine.HookByID(ctx, q, m.HookId)
	if err != nil {
		return nil, internal("hook", err)
	}
	if !ok {
		return nil, refuse(connect.CodeNotFound, "That hook is gone.")
	}
	var waiting []engine.HookEventRow
	for _, id := range m.EventIds {
		e, ok, err := engine.HookEventByID(ctx, q, id)
		if err != nil {
			return nil, internal("hook event", err)
		}
		if ok && e.HookID == h.ID && e.Waiting() {
			waiting = append(waiting, e)
		}
	}
	out := &semperv1.DecideHookEventsResponse{}
	switch m.Decision {
	case semperv1.HookDecision_HOOK_DECISION_SEND:
		if h.Removed {
			return nil, refuse(connect.CodeNotFound, "That hook is gone.")
		}
		for _, e := range waiting {
			if err := s.FireHook(ctx, e, engine.FiredByPerson); err != nil {
				var p hookProblem
				if errors.As(err, &p) {
					return nil, refuse(connect.CodeFailedPrecondition, string(p))
				}
				return nil, internal("send", err)
			}
			out.Sent++
		}
	case semperv1.HookDecision_HOOK_DECISION_DROP:
		ids := make([]string, 0, len(waiting))
		for _, e := range waiting {
			ids = append(ids, e.EventID)
		}
		if len(ids) > 0 {
			if _, err := s.opt.Hooks.Record(ctx, h.Provider, h.BotID, engine.CommandInput{Kind: engine.CommandHookDrop,
				Hook: &engine.HookCommand{ID: h.ID, EventIDs: ids}}, ""); err != nil {
				return nil, hookRecordError(err)
			}
		}
		out.Dropped = int32(len(ids))
	default:
		return nil, refuse(connect.CodeInvalidArgument, "Say send or drop.")
	}
	return connect.NewResponse(out), nil
}

// hookProblem is a refusal in words: why Semper did not send.
type hookProblem string

func (p hookProblem) Error() string { return string(p) }

// HookText is the exact text an event sends to the hook's agent.
func (s *Service) HookText(h engine.HookRow, e hook.Event, eventID string) (string, error) {
	b, err := s.opt.Hooks.Boundary(eventID)
	if err != nil {
		return "", err
	}
	return hook.Render(hook.Message{HookName: h.Name, Note: h.Note, Include: h.Include, Event: e, Boundary: b}), nil
}

// FireHook sends one event to its hook's agent through the normal send path
// and the outbox. by is engine.FiredByHook under the hook's standing
// consent, which needs the hook on, or engine.FiredByPerson for a click.
// A send that cannot go is recorded as failed when the hook sent it, and
// returned as a hookProblem when the person did. It only ever sends a
// prompt: a hook never answers an ask and never approves anything.
func (s *Service) FireHook(ctx context.Context, e engine.HookEventRow, by string) error {
	if s.opt.Sender == nil || s.opt.Hooks == nil {
		return errors.New("sending is not available in this Semper")
	}
	h, ok, err := engine.HookByID(ctx, steady{s.opt.Reader}, e.HookID)
	if err != nil {
		return err
	}
	fail := func(why string) error {
		if by == engine.FiredByPerson {
			return hookProblem(why)
		}
		return s.opt.Hooks.RecordFailure(ctx, engine.HookInput{Type: engine.HookInputFailed, EventID: e.EventID, HookID: e.HookID, Reason: why})
	}
	switch {
	case !ok || h.Removed:
		return fail("The hook was removed before Semper sent it.")
	case by == engine.FiredByHook && h.State != hook.StateOn:
		return fail("The hook was paused before Semper sent it.")
	}
	why, err := s.hookSendProblem(ctx, h.Provider, h.BotID)
	if err != nil {
		return err
	}
	if why != "" {
		return fail(why)
	}
	text, err := s.HookText(h, e.Event, e.EventID)
	if err != nil {
		return fmt.Errorf("the hook's boundary key: %w", err)
	}
	fid := engine.FireID(h.ID, e.EventID)
	_, err = s.opt.Sender.Send(ctx, h.Provider, h.BotID, engine.CommandInput{Kind: engine.CommandSend, Nonce: engine.FireNonce(fid),
		ClientRequestID: fid, Text: text, HookID: h.ID, HookEventID: e.EventID, HookBy: by})
	if errors.Is(err, engine.ErrBatchFull) {
		return fail(batchFullWords)
	}
	return err
}

// ListHookEvents is a hook's log, newest first.
func (s *Service) ListHookEvents(ctx context.Context, req *connect.Request[semperv1.ListHookEventsRequest]) (*connect.Response[semperv1.ListHookEventsResponse], error) {
	if s.opt.Hooks == nil {
		return nil, errNoHooks()
	}
	q := steady{s.opt.Reader}
	h, ok, err := engine.HookByID(ctx, q, req.Msg.HookId)
	if err != nil {
		return nil, internal("hook", err)
	}
	if !ok {
		return nil, refuse(connect.CodeNotFound, "That hook is gone.")
	}
	limit := int(req.Msg.Limit)
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := engine.RecentHookEvents(ctx, q, h.ID, limit)
	if err != nil {
		return nil, internal("hook events", err)
	}
	names, err := engine.HookNames(ctx, q)
	if err != nil {
		return nil, internal("hook names", err)
	}
	out := &semperv1.ListHookEventsResponse{}
	for _, e := range rows {
		out.Events = append(out.Events, s.toHookEvent(ctx, h, e, names))
	}
	return connect.NewResponse(out), nil
}

func (s *Service) toHookEvent(ctx context.Context, h engine.HookRow, e engine.HookEventRow, names map[string]string) *semperv1.HookEvent {
	out := &semperv1.HookEvent{
		Id: e.EventID, HookId: e.HookID, Kind: hookKind[e.Kind], From: e.From, Subject: e.Subject,
		ReceivedAt: tsPtr(e.ReceivedAt), SeenAt: ts(e.SeenAt), Decision: e.Decision, Reason: reasonWords[e.Reason],
		FiredBy: e.FiredBy, FiredAt: tsPtr(e.FiredAt), Failed: e.Failed, Dropped: e.DroppedAt != nil, Verified: e.Event.Verified,
	}
	if out.Reason == "" {
		out.Reason = e.Reason
	}
	for _, id := range e.AlsoMatched {
		if n := names[id]; n != "" {
			out.AlsoMatched = append(out.AlsoMatched, n)
		}
	}
	if e.FireNonce != "" {
		out.RunId, _ = engine.SendRunID(ctx, steady{s.opt.Reader}, e.FireNonce)
	}
	if e.Decision != hook.Skipped && s.opt.Hooks != nil {
		if text, err := s.HookText(h, e.Event, e.EventID); err == nil {
			out.Text = text
		}
	}
	return out
}

// hookEventEntity is a hook event for WatchEvents.
func (s *Service) hookEventEntity(ctx context.Context, e engine.HookEventRow) *semperv1.HookEvent {
	q := steady{s.opt.Reader}
	h, ok, err := engine.HookByID(ctx, q, e.HookID)
	if err != nil || !ok {
		return &semperv1.HookEvent{Id: e.EventID, HookId: e.HookID, Decision: e.Decision}
	}
	names, _ := engine.HookNames(ctx, q)
	return s.toHookEvent(ctx, h, e, names)
}

var hookPresetOrder = []string{"gmail", "icloud", "fastmail", "yahoo", "other"}

func toMailbox(b MailboxInfo, hooks int) *semperv1.Mailbox {
	return &semperv1.Mailbox{Id: b.ID, Preset: b.Preset, Address: b.Address, Host: b.Host, Port: int32(b.Port),
		VerifiesSenders: b.VerifiesSenders, State: b.Status.State, Mode: b.Status.Mode, Note: b.Status.Note, Aliases: b.Aliases, Hooks: int32(hooks)}
}

// ListMailboxes lists the mailboxes and the kinds Settings offers.
func (s *Service) ListMailboxes(ctx context.Context, _ *connect.Request[semperv1.ListMailboxesRequest]) (*connect.Response[semperv1.ListMailboxesResponse], error) {
	if s.opt.Hooks == nil {
		return nil, errNoHooks()
	}
	boxes, err := s.opt.Hooks.Mailboxes(ctx)
	if err != nil {
		return nil, internal("mailboxes", err)
	}
	hooks, err := engine.AllHooks(ctx, steady{s.opt.Reader})
	if err != nil {
		return nil, internal("hooks", err)
	}
	count := map[string]int{}
	for _, h := range hooks {
		count[h.SourceID]++
	}
	out := &semperv1.ListMailboxesResponse{}
	for _, b := range boxes {
		out.Mailboxes = append(out.Mailboxes, toMailbox(b, count[b.ID]))
	}
	for _, id := range hookPresetOrder {
		p := mailbox.Presets[id]
		out.Presets = append(out.Presets, &semperv1.MailboxPreset{Id: id, Name: p.Name, Host: p.Host, Port: int32(p.Port), HelpUrl: p.Help, VerifiesSenders: p.TrustedCheck != ""})
	}
	return connect.NewResponse(out), nil
}

// ConnectMailbox checks the app password with one sign-in, then keeps it.
func (s *Service) ConnectMailbox(ctx context.Context, req *connect.Request[semperv1.ConnectMailboxRequest]) (*connect.Response[semperv1.ConnectMailboxResponse], error) {
	if s.opt.Hooks == nil {
		return nil, errNoHooks()
	}
	m := req.Msg
	addr := strings.ToLower(strings.TrimSpace(m.Address))
	if !strings.Contains(addr, "@") || strings.ContainsAny(addr, " <>") {
		return nil, refuse(connect.CodeInvalidArgument, "Type the mailbox's address, like dana@example.org.")
	}
	if strings.TrimSpace(m.AppPassword) == "" {
		return nil, refuse(connect.CodeInvalidArgument, "Paste the app password.")
	}
	// Every mail service's app password is 16 letters or more. A shorter one
	// is refused before it is kept or registered for redaction: a short
	// value would hide its letters in every log and refuse every note with them.
	if len([]rune(strings.TrimSpace(m.AppPassword))) < MinAppPassword {
		return nil, refuse(connect.CodeInvalidArgument, "That is too short for an app password. Paste the whole one the mail service made.")
	}
	b, err := s.opt.Hooks.ConnectMailbox(ctx, MailboxRequest{Preset: m.Preset, Address: addr, Host: strings.TrimSpace(m.Host), Port: int(m.Port),
		Password: m.AppPassword, Aliases: m.Aliases})
	if err != nil {
		var p hookProblem
		if errors.As(err, &p) {
			return nil, refuse(connect.CodeFailedPrecondition, string(p))
		}
		return nil, internal("connect the mailbox", err)
	}
	return connect.NewResponse(&semperv1.ConnectMailboxResponse{Mailbox: toMailbox(b, 0)}), nil
}

// MinAppPassword is the shortest app password ConnectMailbox takes.
const MinAppPassword = 8

// MailboxProblem is a refusal from ConnectMailbox, in words.
func MailboxProblem(why string) error { return hookProblem(why) }

// DisconnectMailbox forgets a mailbox and its password.
func (s *Service) DisconnectMailbox(ctx context.Context, req *connect.Request[semperv1.DisconnectMailboxRequest]) (*connect.Response[semperv1.DisconnectMailboxResponse], error) {
	if s.opt.Hooks == nil {
		return nil, errNoHooks()
	}
	if err := s.opt.Hooks.DisconnectMailbox(ctx, req.Msg.MailboxId); err != nil {
		return nil, internal("disconnect the mailbox", err)
	}
	return connect.NewResponse(&semperv1.DisconnectMailboxResponse{}), nil
}
