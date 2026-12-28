package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/attach"
	"github.com/dalton-hq/semper/internal/devices"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/secrets"
)

const (
	defaultSince     = 12 * time.Hour
	maxSince         = 7 * 24 * time.Hour
	maxRecentRuns    = 2000
	complianceWindow = 30 * 24 * time.Hour
	defaultRunsLimit = 30
	maxRunsLimit     = 100
	defaultHeartbeat = 15 * time.Second
)

// Poller is what the service asks of a provider's poller.
type Poller interface {
	SetViewing(botIDs []string, now time.Time)
	// Intent says the person acted, such as opening an agent: reads may wake
	// the provider's sleeping agents for a minute.
	Intent(now time.Time)
	Retry(now time.Time)
	LastPoll() time.Time
}

// ProviderInfo is a provider the daemon runs.
type ProviderInfo struct {
	ID               provider.ID
	CredentialSource string // "keychain" | "mock" | ...
	Address          string // a local provider's base URL; never a secret
	Workspace        string // claude: the workspace Console links open in; empty is the Default workspace
	Versioned        bool   // the tool says its version (provider.Versioner, DECISIONS 149)
	// Problem is why a saved provider could not start, in one plain sentence,
	// such as its key gone from the keychain (DECISIONS 319).
	Problem string
}

// ServiceOptions configures a Service.
type ServiceOptions struct {
	Reader    *sql.DB // the store's read-only pool
	Hub       *Hub
	Pollers   map[provider.ID]Poller
	Providers []ProviderInfo
	Now       func() time.Time
	Heartbeat time.Duration // default 15 s
	Logger    *slog.Logger

	// Sender queues a send (the writer's RecordSend, then wake the outbox).
	// nil: sending is unavailable.
	Sender Sender
	// SendAllowed is the dev guardrail (DECISIONS 016): an error refuses the
	// send or answer with its message. nil allows every agent.
	SendAllowed func(p provider.ID, botID string) error

	// Answer queues an answer to an ask (the writer's RecordAnswer, then wake
	// the outbox). nil: asks are answered in the provider's app.
	Answer Sender
	// Capabilities is what a running provider's adapter can do: which asks
	// it answers and whether it has an app to hand off to. nil: nothing.
	Capabilities func(p provider.ID) provider.Capabilities

	// Connector connects and disconnects local providers while Semper runs
	// (ConnectProvider). nil: those calls answer unavailable.
	Connector Connector

	// Stops records consent and turns refused calls back on, then tells the
	// provider (DECISIONS 180, 181). nil: those calls answer unavailable, and
	// the remote switch is not shown.
	Stops StopControl

	// Local records a command that stays in Semper: Not now and Dismiss (the
	// writer's RecordLocal). nil: they are unavailable.
	Local Local

	// Duties records duty commands (the writer's RecordDuty). nil: deadlines
	// can be read but not changed.
	Duties DutyRecorder

	// Act queues a verb: Stop, a rating, Run now, Pause or Resume on a
	// routine, the receipt skill's install (the writer's RecordAction, then
	// wake the outbox). nil: those are unavailable, and routines are shown
	// without actions.
	Act Sender
	// Groups records saved group commands (the writer's RecordGroup). nil:
	// groups can be read but not changed.
	Groups GroupRecorder

	// Typed carries what a person types into a sign-in or a secret from
	// AnswerAsk to the outbox's one call, in memory only.
	// nil: Semper does not offer to sign in or give a secret.
	Typed *secrets.Handoff
	// Notes records pinned note commands (the writer's RecordNote). nil:
	// notes can be read but not pinned or removed.
	Notes NoteRecorder
	// Favorites records stars (the writer's RecordFavorite). nil: favorites
	// can be read but not changed.
	Favorites FavoriteRecorder
	// Suggestions records a dismissed suggestion (the writer's
	// RecordSuggestionDismiss). nil: suggestions cannot be dismissed.
	Suggestions SuggestionRecorder
	// KeepGoing records the Keep going switch and a step that could not go
	// (DECISIONS 288). nil: Keep going is unavailable.
	KeepGoing KeepGoingRecorder
	// Updates records how far the person looked at updates (the writer's
	// RecordUpdatesSeen, DECISIONS 149). nil: the mark cannot move.
	Updates UpdatesRecorder
	// Files keeps the files a person attaches to a message until a send
	// carries them (DECISIONS 133). nil: Semper sends text only.
	Files *attach.Store
	// Versions is the daily check for a newer Semper (DECISIONS 157). nil:
	// the version calls answer unimplemented.
	Versions Versions
	// SiteIcons is the switch for links' site icons (DECISIONS 195). nil:
	// the site icon calls answer unimplemented.
	SiteIcons SiteIcons
	// AskModels is where Ask Semper's model is set up (DECISIONS 159). nil:
	// Ask Semper answers by rules only.
	AskModels AskModels
	// SemperBots are the bots Semper runs itself, and BotConnectors the
	// remote MCP servers they may use (DECISIONS 339 to 344). nil: their
	// calls answer unimplemented.
	SemperBots    SemperBots
	BotConnectors BotConnectors
	// OwnBots is the command the person's own bots on this computer use
	// (DECISIONS 353). Its Command empty: GetOwnBotSetup answers
	// unimplemented.
	OwnBots OwnBots
	// Usage is every tool's declaration and the meter its calls count into,
	// for Settings, Usage (DECISIONS 183). nil: GetUsage answers
	// unimplemented, and the calls in the last minute come from usage.Default.
	Usage *UsageSource
	// Official is Grok Bot's official mode (DECISIONS 175): Semper's MCP
	// server and each agent's way back. nil: the official calls answer
	// unavailable.
	Official Official
	// MCPConnector is the Semper connector for Claude Duet, OpenAI dots, Meta Muse, Rakazo and
	// other MCP agents (DECISIONS 198 to 203). nil: its calls answer
	// unavailable.
	MCPConnector MCPConnector

	// Version is Semper's version, for GetServerInfo.
	Version string
	// Lab is lab mode's words for GetServerInfo (DECISIONS 235), or "".
	Lab string
	// Door, Pairing and Devices pair phones and other computers and let them
	// in through the device door (DECISIONS 222). nil: pairing is
	// unavailable. Signatures checks a device's signature on an answer
	// (DECISIONS 223); nil refuses every answer from a device.
	Door       DeviceDoor
	Pairing    *devices.Pairing
	Devices    DeviceRecorder
	Signatures *devices.Verifier
	// Hooks is the daemon's side of hooks (DECISIONS 218): the keychain, the
	// mailboxes and the door. nil: the hooks calls answer unavailable.
	Hooks Hooks
}

// Sender queues one send and returns its outbox row. The same client request
// id returns the first row.
type Sender interface {
	Send(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error)
}

// SenderFunc is a Sender.
type SenderFunc func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error)

func (f SenderFunc) Send(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
	return f(ctx, p, botID, c)
}

// Service is the read side of the API (ARCHITECTURE 12). The M2 commands
// answer unimplemented until their task lands.
type Service struct {
	semperv1connect.UnimplementedSemperServiceHandler
	opt ServiceOptions

	// The providers the daemon runs. A provider connected from Settings joins
	// while Semper runs, so these are read under mu.
	mu      sync.RWMutex
	infos   []ProviderInfo
	pollers map[provider.ID]Poller
}

var _ semperv1connect.SemperServiceHandler = (*Service)(nil)

// NewService returns the service.
func NewService(o ServiceOptions) *Service {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Heartbeat <= 0 {
		o.Heartbeat = defaultHeartbeat
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	s := &Service{opt: o, infos: append([]ProviderInfo(nil), o.Providers...), pollers: map[provider.ID]Poller{}}
	for id, pl := range o.Pollers {
		s.pollers[id] = pl
	}
	return s
}

// AddProvider starts showing a provider and routing its calls to pl. A
// provider with the same id is replaced.
func (s *Service) AddProvider(info ProviderInfo, pl Poller) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeLocked(info.ID)
	s.infos = append(s.infos, info)
	if pl != nil {
		s.pollers[info.ID] = pl
	}
}

// RemoveProvider stops routing calls to a provider. Its saved state and its
// agents stay in the history.
func (s *Service) RemoveProvider(id provider.ID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeLocked(id)
}

func (s *Service) removeLocked(id provider.ID) {
	kept := s.infos[:0]
	for _, info := range s.infos {
		if info.ID != id {
			kept = append(kept, info)
		}
	}
	s.infos = kept
	delete(s.pollers, id)
}

func (s *Service) providerInfos() []ProviderInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]ProviderInfo(nil), s.infos...)
}

func (s *Service) poller(id provider.ID) (Poller, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	pl, ok := s.pollers[id]
	return pl, ok
}

// asConnect keeps a Connect error as it is and wraps anything else as internal.
func asConnect(what string, err error) error {
	var ce *connect.Error
	if errors.As(err, &ce) {
		return ce
	}
	return internal(what, err)
}

func internal(what string, err error) error {
	return connect.NewError(connect.CodeInternal, fmt.Errorf("%s: %w", what, err))
}

// GetSnapshot reads every projection inside one read transaction, so the
// snapshot and its seq agree: watching from that seq misses nothing.
func (s *Service) GetSnapshot(ctx context.Context, req *connect.Request[semperv1.GetSnapshotRequest]) (*connect.Response[semperv1.GetSnapshotResponse], error) {
	now := s.opt.Now()
	since := now.Add(-defaultSince)
	if req.Msg.Since != nil {
		since = req.Msg.Since.AsTime()
	}
	if oldest := now.Add(-maxSince); since.Before(oldest) {
		since = oldest
	}

	var out *semperv1.GetSnapshotResponse
	err := readTx(ctx, s.opt.Reader, func(tx engine.Queryer) error {

		// The first read fixes the transaction's view of the database.
		_, seq, err := engine.EventSeqs(ctx, tx)
		if err != nil {
			return internal("snapshot seq", err)
		}
		bots, err := engine.AllBots(ctx, tx)
		if err != nil {
			return internal("bots", err)
		}
		ints, err := engine.ActiveInterruptsAll(ctx, tx)
		if err != nil {
			return internal("interrupts", err)
		}
		open, err := engine.OpenRuns(ctx, tx)
		if err != nil {
			return internal("open runs", err)
		}
		recent, err := engine.RecentClosedRuns(ctx, tx, since, maxRecentRuns)
		if err != nil {
			return internal("recent runs", err)
		}
		arts, err := engine.ArtifactsActiveSince(ctx, tx, since)
		if err != nil {
			return internal("artifacts", err)
		}
		if recent, err = withLastRuns(ctx, tx, recent, arts); err != nil {
			return internal("last runs", err)
		}
		counts, compliance, err := botStats(ctx, tx, now)
		if err != nil {
			return err
		}
		provs, err := s.providers(ctx, tx)
		if err != nil {
			return err
		}
		ds, err := duties(ctx, tx, now)
		if err != nil {
			return err
		}
		gs, err := s.groups(ctx, tx)
		if err != nil {
			return err
		}
		notes, err := activeNotes(ctx, tx)
		if err != nil {
			return err
		}
		every, err := s.everyone(ctx, tx)
		if err != nil {
			return err
		}
		favs, err := starredFavorites(ctx, tx)
		if err != nil {
			return err
		}
		unseen, err := unseenUpdates(ctx, tx)
		if err != nil {
			return err
		}
		sugs, asks, err := suggestions(ctx, tx, now)
		if err != nil {
			return err
		}
		kg, err := s.keepGoingAll(ctx, tx, bots, now)
		if err != nil {
			return err
		}

		chats, err := recentChats(ctx, tx)
		if err != nil {
			return err
		}

		out = &semperv1.GetSnapshotResponse{Seq: uint64(seq), ServerTime: timestamppb.New(now), Providers: provs, Duties: ds, Groups: gs,
			Notes: notes, Everyone: every, Favorites: favs, UnseenUpdates: unseen, Suggestions: sugs, SuggestAsks: asks, KeepGoing: kg, Chats: chats}
		for _, b := range bots {
			k := engine.BotKeyOf(b.Provider, b.BotID)
			out.Bots = append(out.Bots, s.bot(b, counts[k], shareOf(compliance, k)))
		}
		for _, in := range ints {
			out.Interrupts = append(out.Interrupts, s.interrupt(ctx, tx, in))
		}
		for _, r := range open {
			out.OpenRuns = append(out.OpenRuns, toRun(r, arts[r.ID]))
		}
		for _, r := range recent {
			out.RecentRuns = append(out.RecentRuns, toRun(r, arts[r.ID]))
		}
		return nil
	})
	if err != nil {
		return nil, asConnect("snapshot", err)
	}
	return connect.NewResponse(out), nil
}

// withLastRuns adds each agent's last closed run to the recent ones when it is
// older, and its artifacts to arts: an agent that was quiet since then did run
// (DECISIONS 320).
func withLastRuns(ctx context.Context, q engine.Queryer, recent []engine.RunRow, arts map[string][]engine.ArtifactRow) ([]engine.RunRow, error) {
	last, err := engine.LastClosedRuns(ctx, q)
	if err != nil {
		return nil, err
	}
	have := make(map[string]bool, len(recent))
	for _, r := range recent {
		have[r.ID] = true
	}
	for _, r := range last {
		if have[r.ID] {
			continue
		}
		if arts[r.ID], err = engine.ArtifactsOfRun(ctx, q, r.ID); err != nil {
			return nil, err
		}
		recent = append(recent, r)
	}
	slices.SortStableFunc(recent, func(a, b engine.RunRow) int { return b.ClosedAt.Compare(*a.ClosedAt) })
	return recent, nil
}

// shareOf is an agent's share of runs that reported, -1 when none has ended:
// 0 would say that it never reports.
func shareOf(compliance map[string]float64, key string) float64 {
	if share, ok := compliance[key]; ok {
		return share
	}
	return -1
}

func botStats(ctx context.Context, q engine.Queryer, now time.Time) (map[string]int, map[string]float64, error) {
	counts, err := engine.OpenInterruptCounts(ctx, q)
	if err != nil {
		return nil, nil, internal("interrupt counts", err)
	}
	compliance, err := engine.ReceiptCompliance(ctx, q, now.Add(-complianceWindow))
	if err != nil {
		return nil, nil, internal("receipt compliance", err)
	}
	return counts, compliance, nil
}

// providers lists every provider the daemon runs, then any other with saved
// state. One that has not reported yet has no health: Semper does not guess.
func (s *Service) providers(ctx context.Context, q engine.Queryer) ([]*semperv1.ProviderStatus, error) {
	rows, err := engine.Providers(ctx, q)
	if err != nil {
		return nil, internal("providers", err)
	}
	byID := map[provider.ID]engine.ProviderRow{}
	for _, r := range rows {
		byID[r.Provider] = r
	}
	versions, err := engine.ToolVersions(ctx, q)
	if err != nil {
		return nil, internal("tool versions", err)
	}
	var out []*semperv1.ProviderStatus
	listed := map[provider.ID]bool{}
	for _, p := range s.providerInfos() {
		r, ok := byID[p.ID]
		if !ok {
			r = engine.ProviderRow{Provider: p.ID}
		}
		st := toProvider(r, p)
		v, ok := versions[p.ID]
		withVersion(st, v, ok)
		st.SaysVersion = p.Versioned
		st.Verbs = verbsOf(s.caps(p.ID))
		st.Attachments = limitsOf(p.ID, s.caps(p.ID).Attach)
		if err := s.withStops(ctx, q, st, p); err != nil {
			return nil, err
		}
		st.CallsLastMinute = int32(s.opt.Usage.meter().LastMinute(string(p.ID)))
		st.Replies = s.caps(p.ID).Replies
		if pl, ok := s.poller(p.ID); ok {
			last := pl.LastPoll()
			st.LastPollAt = ts(last)
			// Health changes are the only rows written, so while it stays ok
			// every read since was good too.
			if r.Health == "ok" && r.LastOKAt != nil && last.After(*r.LastOKAt) {
				st.LastOkAt = ts(last)
			}
		}
		out = append(out, st)
		listed[p.ID] = true
	}
	for _, r := range rows {
		if !listed[r.Provider] {
			st := toProvider(r, ProviderInfo{ID: r.Provider})
			v, ok := versions[r.Provider]
			withVersion(st, v, ok)
			out = append(out, st)
		}
	}
	return out, nil
}

// info is what the daemon said about a provider it runs; empty when it does
// not run it.
func (s *Service) info(p provider.ID) ProviderInfo {
	for _, info := range s.providerInfos() {
		if info.ID == p {
			return info
		}
	}
	return ProviderInfo{ID: p}
}

// reads reports whether the daemon reads a platform now. One disconnected
// here, one that waits for consent and one that could not start are not read:
// what is stored of their agents is history (DECISIONS 321).
func (s *Service) reads(p provider.ID) bool {
	for _, info := range s.providerInfos() {
		if info.ID == p {
			return info.Problem == ""
		}
	}
	return false
}

// WatchEvents sends the events after a seq: the backlog, then live ones, with
// a heartbeat every 15 s. A reset tells the client to fetch the snapshot again.
// With no backlog it sends a heartbeat at once: the stream opens on its first
// message, and a client should not wait 15 s to learn it is connected.
func (s *Service) WatchEvents(ctx context.Context, req *connect.Request[semperv1.WatchEventsRequest], stream *connect.ServerStream[semperv1.WatchEventsResponse]) error {
	reset := func() error { return stream.Send(&semperv1.WatchEventsResponse{Reset_: true}) }
	if req.Msg.AfterSeq > math.MaxInt64 {
		return reset()
	}
	sub, err := s.opt.Hub.Subscribe(ctx, int64(req.Msg.AfterSeq))
	if errors.Is(err, ErrReset) {
		return reset()
	}
	if err != nil {
		return internal("watch", err)
	}
	defer sub.Close()
	heartbeat := &semperv1.WatchEventsResponse{Heartbeat: true}
	if len(sub.Backlog) == 0 {
		if err := stream.Send(heartbeat); err != nil {
			return err
		}
	}
	for _, e := range sub.Backlog {
		if err := stream.Send(s.toEvent(ctx, e)); err != nil {
			return err
		}
	}
	beat := time.NewTicker(s.opt.Heartbeat)
	defer beat.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-sub.Reset:
			return reset()
		case e := <-sub.Events:
			if err := stream.Send(s.toEvent(ctx, e)); err != nil {
				return err
			}
		case <-beat.C:
			if err := stream.Send(heartbeat); err != nil {
				return err
			}
		}
	}
}

// toEvent converts an event and attaches the entity it changed. Counts and
// artifacts come from the read pool; if that read fails the entity goes out
// without them rather than not at all.
func (s *Service) toEvent(ctx context.Context, e engine.Event) *semperv1.WatchEventsResponse {
	out := &semperv1.WatchEventsResponse{Seq: uint64(e.Seq), Type: e.Type}
	q := steady{s.opt.Reader}
	switch {
	case e.Bot != nil:
		counts, compliance, err := botStats(ctx, q, s.opt.Now())
		if err != nil {
			s.opt.Logger.Warn("event without bot counts", "seq", e.Seq, "err", err)
		}
		k := engine.BotKeyOf(e.Bot.Provider, e.Bot.BotID)
		out.Entity = &semperv1.WatchEventsResponse_Bot{Bot: s.bot(*e.Bot, counts[k], shareOf(compliance, k))}
	case e.Message != nil:
		out.Entity = &semperv1.WatchEventsResponse_Message{Message: s.message(ctx, q, *e.Message)}
	case e.Run != nil:
		out.Entity = &semperv1.WatchEventsResponse_Run{Run: toRun(*e.Run, s.artifacts(ctx, e.Seq, e.Run.ID))}
	case e.Interrupt != nil:
		out.Entity = &semperv1.WatchEventsResponse_Interrupt{Interrupt: s.interrupt(ctx, q, *e.Interrupt)}
	case e.Artifact != nil:
		r, ok, err := engine.RunByID(ctx, q, e.Artifact.RunID)
		if err != nil || !ok {
			s.opt.Logger.Warn("artifact event without its run", "seq", e.Seq, "err", err)
			break
		}
		out.Entity = &semperv1.WatchEventsResponse_Run{Run: toRun(r, s.artifacts(ctx, e.Seq, r.ID))}
	case e.ProviderState != nil:
		out.Entity = &semperv1.WatchEventsResponse_Provider{Provider: toProvider(*e.ProviderState, s.info(e.ProviderState.Provider))}
	case e.Stop != nil: // the whole status, with what is stopped (DECISIONS 180, 181)
		if st, err := s.status(ctx, e.Stop.Provider); err == nil {
			out.Entity = &semperv1.WatchEventsResponse_Provider{Provider: st}
		} else {
			s.opt.Logger.Warn("stop event without the provider's status", "seq", e.Seq, "err", err)
		}
	case e.Action != nil:
		out.Entity = &semperv1.WatchEventsResponse_Action{Action: toActionStatus(*e.Action)}
	case e.Duty != nil || e.Window != nil:
		if d := s.dutyEntity(ctx, e); d != nil {
			out.Entity = &semperv1.WatchEventsResponse_Duty{Duty: d}
		}
	case e.Send != nil:
		out.Entity = &semperv1.WatchEventsResponse_Send{Send: toSendStatus(*e.Send)}
	case e.Group != nil:
		out.Entity = &semperv1.WatchEventsResponse_Group{Group: s.groupEntity(ctx, *e.Group)}
	case e.Note != nil || e.NoteDelivery != nil:
		if n := s.noteEntity(ctx, e); n != nil {
			out.Entity = &semperv1.WatchEventsResponse_Note{Note: n}
		}
	case e.Favorite != nil:
		out.Entity = &semperv1.WatchEventsResponse_Favorite{Favorite: toFavorite(*e.Favorite)}
	case e.Device != nil:
		out.Entity = &semperv1.WatchEventsResponse_Device{Device: s.toDevice(*e.Device)}
	case e.Hook != nil:
		out.Entity = &semperv1.WatchEventsResponse_Hook{Hook: s.hookEntity(ctx, *e.Hook)}
	case e.HookEvent != nil:
		out.Entity = &semperv1.WatchEventsResponse_HookEvent{HookEvent: s.hookEventEntity(ctx, *e.HookEvent)}
	case e.Suggestion != nil:
		out.Entity = &semperv1.WatchEventsResponse_Suggestion{Suggestion: toSuggestion(*e.Suggestion)}
	case e.SuggestAsk != nil:
		out.Entity = &semperv1.WatchEventsResponse_SuggestAsk{SuggestAsk: toSuggestAsk(*e.SuggestAsk)}
	case e.KeepGoing != nil:
		k := toKeepGoing(*e.KeepGoing, "", s.opt.Now())
		if b, ok, err := engine.BotByID(ctx, q, e.KeepGoing.Provider, e.KeepGoing.BotID); err == nil && ok {
			k = s.keepGoingFor(*e.KeepGoing, b, s.opt.Now())
		}
		out.Entity = &semperv1.WatchEventsResponse_KeepGoing{KeepGoing: k}
	case e.Chat != nil:
		c, err := toChat(ctx, q, *e.Chat)
		if err != nil {
			s.opt.Logger.Warn("chat event without its runs", "seq", e.Seq, "err", err)
			break
		}
		out.Entity = &semperv1.WatchEventsResponse_Chat{Chat: c}
	case e.Update != nil:
		seen, _, err := engine.UpdatesSeenState(ctx, q)
		if err != nil {
			s.opt.Logger.Warn("update event without the seen mark", "seq", e.Seq, "err", err)
		}
		out.Entity = &semperv1.WatchEventsResponse_Update{Update: toUpdate(*e.Update, seen.ThroughSeq)}
	}
	return out
}

func (s *Service) artifacts(ctx context.Context, seq int64, runID string) []engine.ArtifactRow {
	arts, err := engine.ArtifactsOfRun(ctx, steady{s.opt.Reader}, runID)
	if err != nil {
		s.opt.Logger.Warn("event without artifacts", "seq", seq, "err", err)
	}
	return arts
}

// SetViewing tells each provider's poller which of its bots are on screen.
// Opened says the person just opened them, which is intent: it wakes the
// provider's sleeping agents; the heartbeat for one already open does not.
func (s *Service) SetViewing(_ context.Context, req *connect.Request[semperv1.SetViewingRequest]) (*connect.Response[semperv1.SetViewingResponse], error) {
	byProvider := map[provider.ID][]string{}
	for _, key := range req.Msg.BotKeys {
		if p, id, ok := SplitBotKey(key); ok {
			byProvider[p] = append(byProvider[p], id)
		}
	}
	now := s.opt.Now()
	for p, ids := range byProvider {
		if pl, ok := s.poller(p); ok {
			pl.SetViewing(ids, now)
			if req.Msg.Opened {
				pl.Intent(now)
			}
		}
	}
	return connect.NewResponse(&semperv1.SetViewingResponse{}), nil
}

// ListRuns pages through one bot's runs, newest first.
func (s *Service) ListRuns(ctx context.Context, req *connect.Request[semperv1.ListRunsRequest]) (*connect.Response[semperv1.ListRunsResponse], error) {
	p, botID, ok := SplitBotKey(req.Msg.BotKey)
	if !ok {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("bot_key must be provider:bot id"))
	}
	limit := int(req.Msg.Limit)
	if limit == 0 {
		limit = defaultRunsLimit
	}
	if limit < 0 || limit > maxRunsLimit {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("limit must be 1 to %d", maxRunsLimit))
	}
	runs, next, err := engine.RunsPage(ctx, steady{s.opt.Reader}, p, botID, req.Msg.ChatId, req.Msg.BeforeRunId, limit)
	if errors.Is(err, engine.ErrNotFound) {
		return nil, connect.NewError(connect.CodeNotFound, err)
	}
	if err != nil {
		return nil, internal("runs", err)
	}
	out := &semperv1.ListRunsResponse{NextBeforeRunId: next}
	for _, r := range runs {
		arts, err := engine.ArtifactsOfRun(ctx, steady{s.opt.Reader}, r.ID)
		if err != nil {
			return nil, internal("artifacts", err)
		}
		out.Runs = append(out.Runs, toRun(r, arts))
	}
	return connect.NewResponse(out), nil
}

// GetRun returns a run with its messages, oldest first.
func (s *Service) GetRun(ctx context.Context, req *connect.Request[semperv1.GetRunRequest]) (*connect.Response[semperv1.GetRunResponse], error) {
	var out *semperv1.GetRunResponse
	err := readTx(ctx, s.opt.Reader, func(tx engine.Queryer) error {
		r, ok, err := engine.RunByID(ctx, tx, req.Msg.RunId)
		if err != nil {
			return internal("run", err)
		}
		if !ok {
			return connect.NewError(connect.CodeNotFound, fmt.Errorf("run %s: %w", req.Msg.RunId, engine.ErrNotFound))
		}
		arts, err := engine.ArtifactsOfRun(ctx, tx, r.ID)
		if err != nil {
			return internal("artifacts", err)
		}
		msgs, err := engine.MessagesForRun(ctx, tx, r.ID)
		if err != nil {
			return internal("messages", err)
		}
		out = &semperv1.GetRunResponse{Run: toRun(r, arts)}
		for _, m := range msgs {
			out.Messages = append(out.Messages, s.message(ctx, tx, m))
		}
		handed, err := engine.HandoffsFrom(ctx, tx, r.ID)
		if err != nil {
			return internal("hand-offs", err)
		}
		out.HandedOff = toHandedOff(handed, r.ID)
		return nil
	})
	if err != nil {
		return nil, asConnect("run", err)
	}
	return connect.NewResponse(out), nil
}

// GetProviderStatus returns every provider's health.
func (s *Service) GetProviderStatus(ctx context.Context, _ *connect.Request[semperv1.GetProviderStatusRequest]) (*connect.Response[semperv1.GetProviderStatusResponse], error) {
	provs, err := s.providers(ctx, steady{s.opt.Reader})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&semperv1.GetProviderStatusResponse{Providers: provs}), nil
}

// RetryProvider asks a provider's poller to try again now, for example after
// the user signed in again.
func (s *Service) RetryProvider(ctx context.Context, req *connect.Request[semperv1.RetryProviderRequest]) (*connect.Response[semperv1.RetryProviderResponse], error) {
	p := provider.ID(req.Msg.Provider)
	pl, ok := s.poller(p)
	if !ok && s.opt.Stops != nil {
		// Set up but not running: it could not start. Try once more (DECISIONS 319).
		started, err := s.opt.Stops.StartWaiting(ctx, p)
		if err != nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, err)
		}
		if started {
			st, err := s.status(ctx, p)
			if err != nil {
				return nil, err
			}
			return connect.NewResponse(&semperv1.RetryProviderResponse{Status: st}), nil
		}
	}
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("provider %q is not running", p))
	}
	pl.Retry(s.opt.Now())
	provs, err := s.providers(ctx, steady{s.opt.Reader})
	if err != nil {
		return nil, err
	}
	for _, st := range provs {
		if st.Provider == string(p) {
			return connect.NewResponse(&semperv1.RetryProviderResponse{Status: st}), nil
		}
	}
	return connect.NewResponse(&semperv1.RetryProviderResponse{}), nil
}

const (
	// maxPromptChars is a safety cap, not a limit of Semper's own: every send
	// is kept in the input log, so only a runaway paste stops here. The
	// provider says when a message is too long for it (DECISIONS 168).
	maxPromptChars     = 1_000_000
	maxClientRequestID = 200
)

var sendState = map[string]semperv1.SendState{
	engine.SendQueued: semperv1.SendState_SEND_STATE_QUEUED, engine.SendAccepted: semperv1.SendState_SEND_STATE_ACCEPTED,
	engine.SendRejected: semperv1.SendState_SEND_STATE_REJECTED, engine.SendUnknown: semperv1.SendState_SEND_STATE_UNKNOWN,
	engine.SendHeld: semperv1.SendState_SEND_STATE_HELD,
}

// whyRetired says why nothing goes to an agent of a provider Semper only
// keeps the history of.
func whyRetired(p provider.ID) string {
	return "Semper no longer connects to " + appName(p) + " this way, so it only keeps this agent's history. Set up official mode in Settings, Connections."
}

// SendPrompt queues a prompt to one agent (ARCHITECTURE 10). It answers once
// the send is recorded; delivery happens in the outbox and shows up as send.*
// events. The same client_request_id twice is one send.
func (s *Service) SendPrompt(ctx context.Context, req *connect.Request[semperv1.SendPromptRequest]) (*connect.Response[semperv1.SendPromptResponse], error) {
	if s.opt.Sender == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, errors.New("sending is not available in this Semper"))
	}
	m := req.Msg
	p, botID, ok := SplitBotKey(m.BotKey)
	if !ok {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("bot_key must be provider:bot id"))
	}
	if strings.TrimSpace(m.Text) == "" && len(m.Attachments) == 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("write something first"))
	}
	if n := utf8.RuneCountInString(m.Text); n > maxPromptChars {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("the message has %d characters; Semper keeps at most 1,000,000", n))
	}
	if len(m.ClientRequestId) > maxClientRequestID {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("client_request_id is longer than %d", maxClientRequestID))
	}
	if len(m.BatchId) > maxClientRequestID {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("batch_id is longer than %d", maxClientRequestID))
	}
	bot, ok, err := engine.BotByID(ctx, steady{s.opt.Reader}, p, botID)
	switch {
	case err != nil:
		return nil, internal("agent", err)
	case !ok:
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("no agent %s", m.BotKey))
	case engine.Retired(p):
		return nil, refuse(connect.CodeFailedPrecondition, whyRetired(p))
	case bot.IsGroup && !s.caps(p).GroupChats:
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("this is a group chat: send to one of its agents"))
	case bot.Gone:
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("this agent is gone from "+appName(p)))
	}
	if s.opt.SendAllowed != nil {
		if err := s.opt.SendAllowed(p, botID); err != nil {
			return nil, connect.NewError(connect.CodePermissionDenied, err)
		}
	}
	if err := s.checkGroupSend(ctx, m.GroupId, m.BotKey); err != nil {
		return nil, err
	}
	if err := checkSendChat(ctx, steady{s.opt.Reader}, p, botID, m.ChatId); err != nil {
		return nil, err
	}
	if err := checkSuggestSend(ctx, steady{s.opt.Reader}, p, botID, m); err != nil {
		return nil, err
	}
	noteIDs, err := checkSendNotes(ctx, steady{s.opt.Reader}, m.NoteIds, m.Text)
	if err != nil {
		return nil, err
	}
	files, err := s.sendFiles(p, m.Attachments)
	if err != nil {
		return nil, err
	}
	handoffs, err := checkHandoffs(ctx, steady{s.opt.Reader}, m.BotKey, m.Handoffs)
	if err != nil {
		return nil, err
	}
	nonce, err := newNonce()
	if err != nil {
		return nil, internal("nonce", err)
	}
	c := engine.CommandInput{Kind: engine.CommandSend, Nonce: nonce,
		ClientRequestID: m.ClientRequestId, ChatID: m.ChatId, Text: m.Text, ReplyToID: m.ReplyToEntryId, BatchID: m.BatchId, GroupID: m.GroupId, NoteIDs: noteIDs,
		Attachments: files, Handoffs: handoffs, Suggest: m.Suggest, SuggestionID: m.SuggestionId, Client: clientOf(ctx, m.Client)}
	stamp(ctx, &c)
	row, err := s.opt.Sender.Send(ctx, p, botID, c)
	if errors.Is(err, engine.ErrBatchFull) {
		return nil, refuse(connect.CodeFailedPrecondition, batchFullWords)
	}
	if errors.Is(err, engine.ErrNoteNotDue) {
		return nil, refuse(connect.CodeFailedPrecondition, notesChanged)
	}
	if err != nil {
		return nil, internal("queue the send", err)
	}
	out := &semperv1.SendPromptResponse{Nonce: row.Nonce, State: semperv1.SendState_SEND_STATE_QUEUED}
	if row.Result != "" {
		out.State, out.Error = sendState[row.Result], refusalWords(p, row.LastError)
	}
	return connect.NewResponse(out), nil
}

// newNonce is a random UUID (version 4): the provider's idempotency key.
func newNonce() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
