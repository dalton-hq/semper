package daemon

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/attach"
	"github.com/dalton-hq/semper/internal/botconn"
	"github.com/dalton-hq/semper/internal/bots"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider/semperbot"
	"github.com/dalton-hq/semper/internal/secrets"
	"github.com/dalton-hq/semper/internal/store"
)

// SemperBotsOptions runs the bots Semper runs itself (DECISIONS 339 to 344).
type SemperBotsOptions struct {
	// Models is where they think: the model set up for Ask Semper.
	Models bots.Models
	// Secrets is the OS keychain, for the connectors' tokens; every token is
	// registered with Registry for redaction.
	Secrets  botconn.Secrets
	Registry *secrets.Registry
	// Zone is this computer's time zone.
	Zone *time.Location
	// Note, when not empty, is what New bot says about the model (the demo).
	Note string
	// NewID makes the bots' ids; nil: random ones (a demo picks its own bot's).
	NewID func() string
	// Seed makes bots before a demo starts (--provider mock only).
	Seed func(ctx context.Context, rt *bots.Runtime, conns *botconn.Manager) error
}

// semperBots are the bots, their connectors, and the provider they show up
// as. The provider starts with the first bot: until then Semper lists
// nothing of its own.
type semperBots struct {
	*bots.Runtime
	o     SemperBotsOptions
	conns *botconn.Manager
	rs    *runners
	db    *store.DB
	log   *slog.Logger

	mu sync.Mutex
	on bool // the provider runs
}

var _ api.SemperBots = (*semperBots)(nil)

func newSemperBots(o SemperBotsOptions, rs *runners, db *store.DB, files *attach.Store, version string, log *slog.Logger) *semperBots {
	conns := botconn.New(botconn.Options{Store: botconn.SQLStore{Writer: db.Writer(), Reader: db.Reader()}, Secrets: o.Secrets, Registry: o.Registry, Log: log, Version: version})
	rt := bots.New(bots.Options{Writer: db.Writer(), Reader: db.Reader(), Models: o.Models, Connectors: conns, Zone: o.Zone, NewID: o.NewID, Logger: log, Registry: o.Registry, Files: files,
		Read: func(ctx context.Context, fn func(engine.Queryer) error) error {
			return api.ReadTx(ctx, db.Reader(), fn)
		}})
	return &semperBots{Runtime: rt, o: o, conns: conns, rs: rs, db: db, log: log}
}

// start runs the bots until ctx ends, and the provider when there are any.
func (s *semperBots) start(ctx context.Context, wg *sync.WaitGroup) error {
	if s.o.Seed != nil {
		if err := s.o.Seed(ctx, s.Runtime, s.conns); err != nil {
			s.log.Warn("the demo's own bots were not made", "err", err)
		}
	}
	list, err := s.List(ctx)
	if err != nil {
		return err
	}
	if len(list) > 0 {
		if err := s.show(ctx); err != nil {
			return err
		}
	}
	wg.Add(1)
	go func() { defer wg.Done(); s.Run(ctx) }()
	return nil
}

// show starts the provider, once, and reads its roster again after that.
func (s *semperBots) show(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.on {
		if err := s.rs.start(ctx, ProviderSpec{Provider: semperbot.New(s.Runtime), CredentialSource: "semper"}); err != nil {
			return err
		}
		s.on = true
		return nil
	}
	if r, ok := s.rs.get(semperbot.ID); ok {
		r.poller.RefreshRoster()
	}
	return nil
}

func (s *semperBots) Setup() askmodel.Setup { return s.o.Models.Setup() }
func (s *semperBots) Note() string          { return s.o.Note }

// listedIn is how long a save waits until the rest of Semper knows of it.
const listedIn = 3 * time.Second

// listed waits until the engine has the bot as it is now, so that a message
// sent right after a save finds it. When that takes too long the save stands,
// and the list follows by itself.
func (s *semperBots) listed(ctx context.Context, b bots.Bot) {
	deadline := time.Now().Add(listedIn)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		row, ok, err := engine.BotByID(context.WithoutCancel(ctx), s.db.Reader(), semperbot.ID, b.ID)
		if err == nil && (ok && row.Gone == b.Archived && (b.Archived || row.Name == b.Name) || !ok && b.Archived) {
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// Save makes or changes a bot, and shows it at once.
func (s *semperBots) Save(ctx context.Context, b bots.Bot, base int64) (bots.Status, error) {
	st, err := s.Runtime.Save(ctx, b, base)
	if err != nil {
		return st, err
	}
	if err := s.show(ctx); err != nil {
		return st, err
	}
	s.listed(ctx, st.Bot)
	return st, nil
}

// Archive puts a bot away or takes it back, and the list follows at once.
func (s *semperBots) Archive(ctx context.Context, id string, archived bool) (bots.Status, error) {
	st, err := s.Runtime.Archive(ctx, id, archived)
	if err != nil {
		return st, err
	}
	if err := s.show(ctx); err != nil {
		return st, err
	}
	s.listed(ctx, st.Bot)
	return st, nil
}
