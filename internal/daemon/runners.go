package daemon

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/attach"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/poller"
	"github.com/dalton-hq/semper/internal/provider"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/provider/semperbot"
	"github.com/dalton-hq/semper/internal/reactors"
	"github.com/dalton-hq/semper/internal/secrets"
	"github.com/dalton-hq/semper/internal/store"
)

// runner is one provider at work: its poller, its outbox and, for a provider
// that follows its agents live, its follower, which stop together with cancel.
type runner struct {
	spec   ProviderSpec
	poller *poller.Poller
	outbox *reactors.Outbox
	cancel context.CancelFunc
	done   chan struct{}
}

// runners starts and stops providers. Each one has its own poller, outbox and
// status; they share the one writer (CLAUDE.md: one writer goroutine).
type runners struct {
	ctx context.Context // the daemon's: every runner stops with it
	wg  *sync.WaitGroup
	w   *engine.Writer
	db  *store.DB
	log *slog.Logger
	svc *api.Service
	// typed carries sign-ins and secrets from the API to each outbox.
	typed *secrets.Handoff
	// files is the attachments folder each outbox reads a send's files from (DECISIONS 133).
	files *attach.Store

	// remote is the version check, when it hears the remote switch (DECISIONS 181).
	remote remoteSwitch

	mu      sync.Mutex
	byID    map[provider.ID]*runner
	pending map[provider.ID]PendingSpec // saved, but it could not start (DECISIONS 319)
}

func (rs *runners) get(p provider.ID) (*runner, bool) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	r, ok := rs.byID[p]
	return r, ok
}

// start runs a provider. A provider already running under the same id is
// stopped first, so connecting again with a new key replaces it.
func (rs *runners) start(ctx context.Context, spec ProviderSpec) error {
	p := spec.Provider.ID()
	rs.stop(p)

	cursors, err := engine.Cursors(ctx, rs.db.Reader(), p)
	if err != nil {
		return fmt.Errorf("read %s cursors: %w", p, err)
	}
	runCtx, cancel := context.WithCancel(rs.ctx)
	log := rs.log.With("provider", p)
	pl := poller.New(poller.Options{
		Provider: spec.Provider, Sink: engine.PollerSink{W: rs.w}, Cursors: cursors, Logger: log,
		OpenAsks: func(botID string) []string {
			ids, err := engine.OpenAskEntryIDs(runCtx, rs.db.Reader(), p, botID)
			if err != nil {
				log.Warn("could not read open asks", "err", err)
			}
			return ids
		},
		OpenRun: func(botID string) bool {
			open, err := engine.HasOpenRun(runCtx, rs.db.Reader(), p, botID)
			if err != nil {
				log.Warn("could not read open runs", "err", err)
			}
			return open
		},
	})
	words := outboxWords[p]
	ob := reactors.NewOutbox(reactors.OutboxOptions{
		Provider: spec.Provider, Logger: log, Name: words.name, AuthLost: words.authLost, ReAuth: words.reAuth, Typed: rs.typed,
		Files: func(id string) ([]byte, error) {
			data, _, err := rs.files.Read(id)
			return data, err
		},
		Pending: func(ctx context.Context) ([]engine.OutboxRow, error) {
			rows, err := engine.PendingOutbox(ctx, rs.db.Reader())
			mine := rows[:0]
			for _, r := range rows {
				if r.Provider == p {
					mine = append(mine, r)
				}
			}
			return mine, err
		},
		Save: rs.w.UpdateOutbox,
		// Re-read the agent at once, so the answer shows up in seconds.
		OnAnswered: func(botID string) { pl.Recheck(botID, time.Now()) },
		// Read the roster again at once, so a routine's new state shows.
		OnRoutine: func(string) { pl.RefreshRoster() },
	})
	r := &runner{spec: spec, poller: pl, outbox: ob, cancel: cancel, done: make(chan struct{})}
	// A provider that stops itself when refused hears what is off on record
	// before it reads anything, and its refusals become inputs (DECISIONS 180).
	if h, ok := spec.Provider.(provider.Halter); ok {
		rs.halt(ctx, p, h)
	}

	rs.mu.Lock()
	rs.byID[p] = r
	rs.mu.Unlock()
	rs.svc.AddProvider(infoOf(spec), pl)

	var all sync.WaitGroup
	all.Add(2)
	rs.wg.Add(3)
	go func() { defer rs.wg.Done(); defer all.Done(); pl.Run(runCtx) }()
	go func() { defer rs.wg.Done(); defer all.Done(); ob.Run(runCtx) }()
	// A provider that follows its agents live (Hermes's run events, DECISIONS
	// 099) tells the poller what to read now. It writes nothing.
	if f, ok := spec.Provider.(provider.Follower); ok {
		all.Add(1)
		rs.wg.Add(1)
		go func() { defer rs.wg.Done(); defer all.Done(); f.Follow(runCtx, pl.Wake) }()
	}
	go func() { defer rs.wg.Done(); all.Wait(); close(r.done) }()
	return nil
}

// outboxWords are how the outbox names a provider and what it says when its
// credentials stop working.
var outboxWords = map[provider.ID]struct{ name, authLost, reAuth string }{
	"hermes":          {"Hermes", "Hermes refused Semper's key", "Connect Hermes again in Settings"},
	"claude":          {"Claude", "Claude refused Semper's API key", "Connect Claude again in Settings"},
	"claude-routines": {"Claude Code", "Claude refused the routine's token", "Add the routine again in Settings"},
	// Official mode: Grok Bot refused the agent's webhook routine (DECISIONS 175).
	"grokbot-official": {"Grok Bot", "Grok Bot refused the routine's key", "Paste the routine's webhook again in Settings, Official mode"},
	// The connector's platforms (DECISIONS 198): words wait in Semper, so
	// nothing is refused; the names are for the outbox's lines.
	mcpconn.DuetID:   {"Claude Duet", "Claude Duet refused Semper", "Approve the connection again in Settings, Connections, Claude Duet"},
	mcpconn.DotsID:   {"OpenAI dots", "ChatGPT refused Semper", "Approve the connection again in Settings, Connections, OpenAI dots"},
	mcpconn.MuseID:   {"Meta Muse", "Muse refused Semper", "Approve the connection again in Settings, Connections, Meta Muse"},
	mcpconn.RakazoID: {"Rakazo", "Rakazo refused Semper", "Approve the connection again in Settings, Connections, Rakazo"},
	// Semper's own bots (DECISIONS 339) sign in nowhere: their model's key is
	// Ask Semper's, and a run says when it fails.
	semperbot.ID:    {"Semper", "Semper's own bots cannot run", "Look at Ask Semper in Settings"},
	mcpconn.LocalID: {"your own bot", "Your own bot refused Semper", "Start it again"},
	mcpconn.OtherID: {"the MCP agent", "The MCP agent refused Semper", "Approve the connection again in Settings, Connections"},
}

// stop ends a provider's poller and outbox and waits for them. Its history
// stays; a send queued for it waits until it runs again.
func (rs *runners) stop(p provider.ID) {
	rs.mu.Lock()
	r, ok := rs.byID[p]
	delete(rs.byID, p)
	_, waiting := rs.pending[p]
	delete(rs.pending, p)
	rs.mu.Unlock()
	if !ok {
		if waiting {
			rs.svc.RemoveProvider(p)
		}
		return
	}
	rs.svc.RemoveProvider(p)
	r.cancel()
	<-r.done
}

// connector connects local providers for the API: the CLI's Connector checks
// the key and keeps it; then the provider starts here.
type connector struct {
	rs *runners
	c  Connector
}

func (c connector) Connect(ctx context.Context, req api.ConnectRequest) (api.ProviderInfo, error) {
	p := req.Provider
	spec, err := c.c.Connect(ctx, req)
	if err != nil {
		return api.ProviderInfo{}, err
	}
	if spec.Provider.ID() != p {
		return api.ProviderInfo{}, fmt.Errorf("asked to connect %s, got %s", p, spec.Provider.ID())
	}
	if err := c.rs.start(ctx, spec); err != nil {
		return api.ProviderInfo{}, err
	}
	return infoOf(spec), nil
}

// Disconnect stops the provider before its key is forgotten, then starts
// what is left of it, if anything.
func (c connector) Disconnect(ctx context.Context, p provider.ID, botID string) error {
	c.rs.stop(p)
	rest, err := c.c.Disconnect(ctx, p, botID)
	if err != nil {
		return err
	}
	if rest != nil {
		if rest.Provider.ID() != p {
			return fmt.Errorf("asked to disconnect %s, got %s", p, rest.Provider.ID())
		}
		return c.rs.start(ctx, *rest)
	}
	return nil
}

// infoOf is what the API says about a provider the daemon runs.
func infoOf(spec ProviderSpec) api.ProviderInfo {
	_, versioned := spec.Provider.(provider.Versioner)
	return api.ProviderInfo{ID: spec.Provider.ID(), CredentialSource: spec.CredentialSource, Address: spec.Address,
		Workspace: spec.Workspace, Versioned: versioned}
}
