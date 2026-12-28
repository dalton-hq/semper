package hermes

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"

	"github.com/dalton-hq/semper/internal/provider"
)

var _ provider.Stopper = (*Adapter)(nil)

// stops reports whether Semper can stop runs: every profile's Hermes lists
// run_stop in its capabilities, read when it connected (DECISIONS 204).
func (a *Adapter) stops() bool {
	ps := a.all()
	for _, p := range ps {
		p.mu.Lock()
		ok := p.stops
		p.mu.Unlock()
		if !ok {
			return false
		}
	}
	return len(ps) > 0
}

// StopRun asks Hermes to stop every run Semper started for the agent that
// still works (DECISIONS 204): POST /v1/runs/{id}/stop, documented, no body,
// once per run. Semper sees only the runs it started (HERMES_API 1.7): a run
// started in Telegram or the CLI is stopped there. Hermes takes no
// idempotency key here, so an unclear answer is unknown and never sent
// again, and no further run is asked in that click. ran is false when none
// of Semper's runs worked.
func (a *Adapter) StopRun(ctx context.Context, botID string) (bool, error) {
	p, err := a.profile(botID)
	if err != nil {
		return false, err
	}
	p.mu.Lock()
	ok := p.stops
	p.mu.Unlock()
	if !ok {
		return false, fmt.Errorf("%w: this Hermes cannot stop a run through its API. Update Hermes, or stop it in Hermes", provider.ErrRefused)
	}
	// Read each run again first: Semper stops only what still works.
	if err := a.refreshRuns(ctx, p); err != nil {
		return false, err
	}
	p.mu.Lock()
	var work []string
	for id, r := range p.runs {
		if !r.done {
			work = append(work, id)
		}
	}
	p.mu.Unlock()
	sort.Strings(work)

	stopped := 0
	var refused error
	for _, id := range work {
		var res struct {
			Status string `json:"status"`
		}
		err := p.c.do(ctx, http.MethodPost, "/v1/runs/"+url.PathEscape(id)+"/stop", nil, nil, "", &res)
		var api *APIError
		switch {
		case err == nil:
			if res.Status == "stopping" || res.Status == "cancelled" {
				stopped++
			}
			continue
		case errors.As(err, &api) && api.Status == http.StatusConflict:
			continue // Hermes says the run is not active: nothing to stop
		case errors.As(err, &api) && api.Status == http.StatusNotFound:
			refused = fmt.Errorf("%w: Hermes no longer has this run", provider.ErrRefused)
			continue
		case errors.As(err, &api) && api.Status >= 400 && api.Status < 500 && api.Status != http.StatusUnauthorized &&
			api.Status != http.StatusForbidden && api.Status != http.StatusRequestTimeout && api.Status != http.StatusTooManyRequests:
			refused = fmt.Errorf("%w: Hermes refused: %s", provider.ErrRefused, refusal(api))
			continue
		}
		if err = mapErr(err); errors.Is(err, provider.ErrAuthExpired) {
			return stopped > 0, err
		}
		return true, err // unclear: it may have stopped; ask no more
	}
	if stopped > 0 {
		return true, nil
	}
	return false, refused
}
