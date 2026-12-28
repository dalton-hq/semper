package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"

	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
)

var _ provider.Stopper = (*Adapter)(nil)

// StopRun stops what the agent is doing now (DECISIONS 102): one
// user.interrupt to each of its sessions that is running or rescheduling,
// because the agent's one thread shows them all. Without session_thread_id
// an interrupt stops every thread of the session (Docs). Claude takes no
// idempotency key, so each interrupt is sent once: an unclear answer is
// unknown and never sent again. ran is false when no session worked.
func (a *Adapter) StopRun(ctx context.Context, botID string) (bool, error) {
	q := url.Values{"agent_id": {botID}, "statuses": {"running", "rescheduling"}, "limit": {strconv.Itoa(listPage)}}
	var p page
	if _, err := a.c.Do(ctx, http.MethodGet, "/v1/sessions", q, nil, &p); err != nil {
		if err = mapErr(err); errors.Is(err, provider.ErrAuthExpired) || errors.Is(err, context.Canceled) {
			return false, err
		}
		return false, fmt.Errorf("%w: Claude did not say which of the agent's sessions work, so Semper stopped nothing. Try again", provider.ErrRefused)
	}
	var work []string
	a.mu.Lock()
	for _, raw := range p.Data {
		var s sessionRow
		if json.Unmarshal(raw, &s) != nil || s.ID == "" {
			continue
		}
		a.learn(s)
		// The filter is Claude's; Semper checks again what it acts on.
		if s.Agent.ID == botID && (s.Status == "running" || s.Status == "rescheduling") && s.ArchivedAt == nil {
			work = append(work, s.ID)
		}
	}
	a.mu.Unlock()
	if len(work) == 0 {
		return false, nil
	}

	body := map[string]any{"events": []any{map[string]any{"type": "user.interrupt"}}}
	stopped := 0
	var unclear, refused error
	for _, id := range work {
		_, err := a.c.Do(ctx, http.MethodPost, "/v1/sessions/"+url.PathEscape(id)+"/events", nil, body, nil)
		a.mu.Lock()
		delete(a.sigs, id) // read it again: the interrupt and the end of the turn show
		a.mu.Unlock()
		err = interruptErr(err)
		switch {
		case err == nil:
			stopped++
			continue
		case errors.Is(err, provider.ErrRefused):
			refused = err
			continue
		case errors.Is(err, provider.ErrAuthExpired):
			refused = err
		default:
			unclear = err
		}
		break // the key was refused, or Claude stopped answering: send no more
	}
	switch {
	case unclear != nil:
		return true, unclear
	case stopped > 0:
		return true, nil
	}
	return false, refused
}

// interruptErr says what a failed interrupt means. A 4xx, a 429 and a
// connection that never opened changed nothing; anything else may have
// landed and is unknown.
func interruptErr(err error) error {
	var api *claudeapi.APIError
	var op *net.OpError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &api) && api.Status == http.StatusNotFound:
		return fmt.Errorf("%w: Claude no longer has this session", provider.ErrRefused)
	case errors.As(err, &api) && api.Status == http.StatusTooManyRequests:
		return fmt.Errorf("%w: Claude asked Semper to slow down. Try again in a minute", provider.ErrRefused)
	case errors.As(err, &api) && api.Status >= 400 && api.Status < 500 && api.Status != http.StatusUnauthorized &&
		api.Status != http.StatusForbidden && api.Status != http.StatusRequestTimeout:
		return fmt.Errorf("%w: Claude refused: %s", provider.ErrRefused, api.Message)
	case errors.As(err, &op) && op.Op == "dial", errors.Is(err, claudeapi.ErrHostNotAllowed):
		return fmt.Errorf("%w: Semper could not reach Claude, so it stopped nothing. Try again", provider.ErrRefused)
	}
	return mapErr(err)
}
