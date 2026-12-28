package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/official"
	"github.com/dalton-hq/semper/internal/provider"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
	"github.com/dalton-hq/semper/internal/store"
)

// localBots are the person's own bots on this computer (DECISIONS 353):
// what `semper bot` reaches over the control socket. There is nothing to turn
// on: only a program of the same user can open the socket. The provider
// starts with the first bot, so a Semper without any lists nothing.
type localBots struct {
	rs   atomic.Pointer[runners] // nil until start: nothing polls yet
	db   *store.DB
	log  *slog.Logger
	bell *mcpconn.Bell
	door *official.Local
	kept *keptRuns

	mu      sync.Mutex
	adapter *mcpconn.Adapter
	on      bool // the provider runs
}

// newLocalBots knows the bots Semper has, and takes what they say. keptDir is
// where they leave it while Semper is closed.
func newLocalBots(ctx context.Context, w *engine.Writer, db *store.DB, keptDir, version string, log *slog.Logger) (*localBots, error) {
	l := &localBots{db: db, log: log}
	known, err := engine.BotIDs(ctx, db.Reader(), mcpconn.LocalID)
	if err != nil {
		return nil, fmt.Errorf("read this computer's own bots: %w", err)
	}
	l.bell = mcpconn.NewBell(l.refresh)
	if l.adapter, err = mcpconn.New(mcpconn.Local, known, mcpconn.Options{Bell: l.bell}); err != nil {
		return nil, err
	}
	l.kept = &keptRuns{dir: keptDir, log: log}
	reader := db.Reader()
	l.door = official.NewLocal(official.Options{
		Recorder: w, Roster: l.roster, Logger: log, Version: version, Chats: officialChats{api.Steady(reader)},
		Message: func(ctx context.Context, p provider.ID, bot, entryID string) (string, bool) {
			m, ok, err := engine.MessageByEntry(ctx, api.Steady(reader), p, bot, entryID)
			return m.Text, ok && err == nil
		},
		Question:   questions(reader),
		OnNewAgent: func(provider.ID, string) { l.refresh() },
	}, official.LocalOptions{Bell: l.bell, History: l.history, Quit: ctx.Done(), First: l.kept.handIn})
	l.kept.door = l.door
	return l, nil
}

func (l *localBots) handler() http.Handler { return l.door.Handler() }

// start brings the bots Semper knows back, and looks from now on for what
// they leave in the folder.
func (l *localBots) start(ctx context.Context, rs *runners, wg *sync.WaitGroup) error {
	l.rs.Store(rs)
	wg.Add(1)
	go func() { defer wg.Done(); l.kept.watch(rs.ctx) }()
	known, err := engine.BotIDs(ctx, l.db.Reader(), mcpconn.LocalID)
	if err != nil {
		return fmt.Errorf("read this computer's own bots: %w", err)
	}
	if len(known) == 0 {
		return nil
	}
	return l.show(ctx)
}

// show starts the provider, once.
func (l *localBots) show(ctx context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	rs := l.rs.Load()
	if l.on || rs == nil {
		return nil
	}
	if err := rs.start(ctx, ProviderSpec{Provider: l.adapter, CredentialSource: "local"}); err != nil {
		return err
	}
	l.on = true
	return nil
}

// refresh has the list of bots read again: a new one, or one that began or
// stopped listening.
func (l *localBots) refresh() {
	if rs := l.rs.Load(); rs != nil {
		if r, ok := rs.get(mcpconn.LocalID); ok {
			r.poller.RefreshRoster()
		}
	}
}

// localRoster starts the provider with the first call of a bot, before the
// call is written down.
type localRoster struct {
	*mcpconn.Adapter
	l *localBots
}

func (r localRoster) Knows(key string) bool {
	ok := r.Adapter.Knows(key)
	if ok {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := r.l.show(ctx); err != nil {
			r.l.log.Warn("this computer's own bots did not start", "err", err)
		}
	}
	return ok
}

func (l *localBots) roster(p provider.ID) official.Roster {
	l.mu.Lock()
	defer l.mu.Unlock()
	if p != mcpconn.LocalID || l.adapter == nil {
		return nil
	}
	return localRoster{l.adapter, l}
}

// Notify wakes the programs that wait for an answer when a question of their
// bot ends without one: dismissed, or its time is over.
func (l *localBots) Notify(evs []engine.Event) {
	for _, e := range evs {
		if e.Type == engine.EvInterruptCleared && e.Interrupt != nil && e.Interrupt.Provider == mcpconn.LocalID {
			l.bell.Ring(e.Interrupt.BotID)
		}
	}
}

// questions reads a question an agent asked, and whether you can still answer
// it, for the door of its platform.
func questions(reader *sql.DB) func(ctx context.Context, p provider.ID, agent, ask string) (official.Question, bool, error) {
	return func(ctx context.Context, p provider.ID, agent, ask string) (q official.Question, ok bool, err error) {
		db := api.Steady(reader)
		raw, ok, err := engine.LatestRaw(ctx, db, p, agent, ask)
		if err != nil || !ok {
			return q, false, err
		}
		if err := json.Unmarshal(raw, &q.Call); err != nil {
			return q, false, fmt.Errorf("read question %s: %w", ask, err)
		}
		if q.Call.Kind != normalize.KindAsk {
			return q, false, nil
		}
		in, ok, err := engine.InterruptByID(ctx, db, engine.AskInterruptID(p, agent, ask))
		if err != nil || !ok {
			return q, false, err
		}
		switch q.Open = in.Active(); in.State {
		case engine.IntDismissed, engine.IntExpired:
			q.Why = in.State
		}
		if !q.Open {
			q.Answer, q.Answered, err = engine.AnswerTo(ctx, db, p, agent, ask)
		}
		return q, err == nil, err
	}
}

// history is a bot's chat as the program behind it reads it back.
func (l *localBots) history(ctx context.Context, bot, chat string, n int) ([]official.Line, error) {
	lines, err := engine.ChatLines(ctx, api.Steady(l.db.Reader()), mcpconn.LocalID, bot, chat, n)
	if err != nil {
		return nil, err
	}
	out := make([]official.Line, 0, len(lines))
	for _, m := range lines {
		switch {
		case m.Role == fact.RoleUser:
			out = append(out, official.Line{From: "you", Text: m.Text})
		case !strings.HasPrefix(m.Text, "Checked in") && m.Text != "Started.":
			out = append(out, official.Line{From: "bot", Text: m.Text})
		}
	}
	return out, nil
}
