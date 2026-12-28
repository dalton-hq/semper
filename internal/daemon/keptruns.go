package daemon

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/kept"
	"github.com/dalton-hq/semper/internal/official"
)

// keptRuns hands Semper what the person's scripts said of their runs while it
// was closed (DECISIONS 384): at the start, before anything judges what did
// not happen, and soon after when a report lands beside a Semper that runs.
// Nothing in the folder can stop a start: what Semper cannot take is set
// aside, and what it cannot take now waits for the next look.
type keptRuns struct {
	dir  string
	door *official.Local
	log  *slog.Logger

	mu sync.Mutex
	// leave has the files that stay where they are: ones a newer Semper wrote,
	// and ones the folder does not let go of. Each is told once.
	leave map[string]bool
}

// lookEvery is how often a Semper that runs looks for a report that a script
// left because it got no answer in time. Tests make it short.
var lookEvery = 10 * time.Second

func (k *keptRuns) watch(ctx context.Context) {
	t := time.NewTicker(lookEvery)
	defer t.Stop()
	for {
		k.handIn(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// handIn takes everything that waits, in the order it happened. A report goes
// away only once it is saved, and one that comes twice is saved once, so
// Semper can end anywhere in here.
func (k *keptRuns) handIn(ctx context.Context) {
	k.mu.Lock()
	defer k.mu.Unlock()
	entries, foreign, err := kept.List(k.dir)
	if err != nil {
		k.stays("", "could not read the runs that wait for Semper", err)
		return
	}
	for _, name := range foreign {
		k.setAside(name, errors.New("no report"))
	}
	n := 0
	defer func() {
		if n > 0 {
			k.log.Info("took what your own bots said while Semper did not answer", "reports", n)
		}
	}()
	for _, e := range entries {
		if ctx.Err() != nil {
			return
		}
		if k.leave[e.Name] {
			continue
		}
		r, err := kept.Read(k.dir, e)
		switch {
		case err == nil:
		case errors.Is(err, fs.ErrNotExist): // it made room for a newer one
			continue
		case errors.Is(err, kept.ErrBroken):
			k.setAside(e.Name, err)
			continue
		default:
			k.stays(e.Name, "a run that waits for Semper stays where it is", err)
			continue
		}
		// The oldest that is left says how many went before it.
		gone := kept.GoneOf(k.dir, e.Job)
		if _, err := k.door.Take(ctx, r, gone, true); err != nil {
			if ctx.Err() != nil || official.Passing(err.Error()) {
				return // all of them wait for the next look
			}
			k.setAside(e.Name, err)
			continue
		}
		n++
		if gone != (kept.Gone{}) {
			kept.ForgetGone(k.dir, e.Job)
		}
		if err := kept.Remove(k.dir, e); err != nil {
			k.stays(e.Name, "Semper has this run, and could not remove its file", err)
		}
	}
}

func (k *keptRuns) setAside(name string, why error) {
	if k.leave[name] {
		return
	}
	if err := kept.SetAside(k.dir, name); err != nil {
		k.stays(name, "a file among the runs that wait for Semper is no run", err)
		return
	}
	k.log.Warn("set a file aside: Semper cannot show it as a run", "file", name, "folder", kept.Dir+"/"+kept.Aside, "err", why)
}

// stays tells of a file once.
func (k *keptRuns) stays(name, what string, err error) {
	if k.leave[name] {
		return
	}
	if k.leave == nil {
		k.leave = map[string]bool{}
	}
	k.leave[name] = true
	k.log.Warn(what, "file", name, "err", err)
}
