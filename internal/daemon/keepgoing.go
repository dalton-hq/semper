package daemon

import (
	"context"
	"log/slog"
	"time"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/store"
)

// Keep going (DECISIONS 288): the reducer decides each step and when it is
// due; this loop only sends the ones that are ready, through the service's
// KeepGoingSend, which checks the agent and the dev guardrail first. It
// never decides anything itself.

// keepGoingGrace is how long Semper waits after it starts before it sends a
// Keep going step: the pollers catch up first, so a step that went stale
// while Semper was off is dropped by the reducer, not sent.
const keepGoingGrace = time.Minute

// keepGoingSender is the service's side: send one ready step.
type keepGoingSender interface {
	KeepGoingSend(ctx context.Context, k engine.KeepGoingRow, step engine.KeepGoingStep) error
}

type keepGoingCtl struct {
	db    *store.DB
	log   *slog.Logger
	svc   keepGoingSender
	grace time.Duration
	wake  chan struct{}
}

func newKeepGoing(db *store.DB, log *slog.Logger) *keepGoingCtl {
	return &keepGoingCtl{db: db, log: log, grace: keepGoingGrace, wake: make(chan struct{}, 1)}
}

// Notify wakes the loop when a committed event made a step ready.
func (k *keepGoingCtl) Notify(evs []engine.Event) {
	for _, e := range evs {
		if e.KeepGoing != nil && len(e.KeepGoing.Ready()) > 0 {
			select {
			case k.wake <- struct{}{}:
			default:
			}
			return
		}
	}
}

// loop sends every ready step, on a wake and once a minute.
func (k *keepGoingCtl) loop(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(k.grace):
	}
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		k.sendReady(ctx)
		select {
		case <-ctx.Done():
			return
		case <-k.wake:
		case <-tick.C:
		}
	}
}

func (k *keepGoingCtl) sendReady(ctx context.Context) {
	rows, err := engine.KeepGoingRows(ctx, k.db.Reader())
	if err != nil {
		if ctx.Err() == nil {
			k.log.Warn("could not read keep going", "err", err)
		}
		return
	}
	for _, row := range rows {
		for _, step := range row.Ready() {
			if err := k.svc.KeepGoingSend(ctx, row, step); err != nil && ctx.Err() == nil {
				// Tried again on the next minute; the reducer drops it if the agent got busy.
				k.log.Warn("a keep going step was not queued", "provider", row.Provider, "kind", step.Kind, "err", err)
			}
		}
	}
}
