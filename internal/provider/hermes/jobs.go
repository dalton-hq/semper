package hermes

// Cron jobs as routines (docs/HERMES_API.md 1.6 and 4.13,
// DECISIONS 101). A profile's jobs are its agent's routines, read with the
// roster at most once a minute, paused ones included. Run now, Pause and
// Resume are one call each, only when a person clicks, once per click: the
// outbox never sends one again, since Hermes keeps no idempotency key for
// them. Run now is offered only for a job that is on, because Hermes's run
// also un-pauses a paused one (DECISIONS 061).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// HermesZone is the time zone Semper shows for a cron job of a Hermes on
// another machine that does not pin its own: the job runs in the server's
// zone, which the API does not say (DECISIONS 109).
const HermesZone = "Hermes's time zone"

const (
	jobsEvery    = time.Minute // jobs are read with the roster at most this often
	maxJobPrompt = 5000        // Hermes's own cap on a job's prompt
	maxJobName   = 200         // Hermes's own cap on a job's name
)

// routines returns the profile's jobs as routines: read again when a minute
// passed or an action asked for it, else the last list. A failed read keeps
// the last list and never fails the roster; a Hermes without cron (404 on an
// older one, 501 without the cron module) has none.
func (a *Adapter) routines(ctx context.Context, p *profile) []provider.Routine {
	now := a.opt.Now()
	p.mu.Lock()
	due := p.jobsReadAt.IsZero() || !now.Before(p.jobsReadAt.Add(jobsEvery))
	last := p.jobList
	p.mu.Unlock()
	if !due {
		return last
	}
	var res struct {
		Jobs []json.RawMessage `json:"jobs"`
	}
	err := p.c.do(ctx, http.MethodGet, "/api/jobs", url.Values{"include_disabled": {"true"}}, nil, "", &res)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.jobsReadAt = now
	var api *APIError
	switch {
	case errors.As(err, &api) && (api.Status == http.StatusNotFound || api.Status == http.StatusNotImplemented):
		p.jobList, p.jobs = nil, nil
		return nil
	case err != nil:
		a.opt.Logger.Warn("could not read Hermes's cron jobs; showing the last list", "agent", p.ID, "err", err)
		return p.jobList
	}
	p.jobList, p.jobs = nil, map[string]provider.Routine{}
	zone := time.Local // Hermes runs on this computer, in its zone
	if p.Endpoint.Remote() {
		zone = nil // another machine's zone is unknown
	}
	for _, raw := range res.Jobs {
		r, ok := jobRoutine(raw, zone)
		if !ok {
			continue
		}
		p.jobList = append(p.jobList, r)
		p.jobs[r.ID] = r
	}
	return p.jobList
}

// jobRoutine turns one job of GET /api/jobs into a routine. A job without an
// id, and a one-shot that ran its last time (state completed), are left out.
// zone is where Hermes runs; nil when Semper does not know (another machine):
// a cron that pins no zone then says it is in Hermes's, and a time without an
// offset is dropped rather than guessed.
func jobRoutine(raw json.RawMessage, zone *time.Location) (provider.Routine, bool) {
	j := jobj(raw)
	id := jstr(j["id"])
	state := jstr(j["state"])
	if id == "" || state == "completed" {
		return provider.Routine{}, false
	}
	r := provider.Routine{ID: id, Name: clip(fact.Sanitize(strings.TrimSpace(jstr(j["name"]))), maxJobName),
		Prompt: clip(fact.Sanitize(strings.TrimSpace(jstr(j["prompt"]))), maxJobPrompt)}
	if r.Name == "" {
		r.Name = id
	}

	schedule := jobj(j["schedule"])
	display := strings.TrimSpace(jstr(j["schedule_display"]))
	if display == "" {
		display = strings.TrimSpace(jstr(schedule["display"]))
	}
	expr := strings.TrimSpace(jstr(schedule["expr"]))
	if jstr(schedule["kind"]) == "cron" && len(strings.Fields(expr)) == 5 && state != "error" {
		r.Schedule = fact.Sanitize(expr)
		r.TimeZone = fact.Sanitize(strings.TrimSpace(jstr(j["timezone"])))
		if r.TimeZone == "" && zone == nil {
			r.TimeZone = HermesZone
		}
	} else if display != "" {
		r.ScheduleNote = capitalize(fact.Sanitize(display))
	}

	enabled := true
	if b, ok := jbool(j["enabled"]); ok {
		enabled = b
	}
	switch {
	case !enabled:
		r.State = provider.RoutinePaused
		r.PausedReason = fact.Sanitize(strings.TrimSpace(jstr(j["paused_reason"])))
		r.Actions = []string{provider.RoutineResume}
	default:
		r.State = provider.RoutineActive
		r.Actions = []string{provider.RoutineRunNow, provider.RoutinePause}
		if state == "error" {
			r.Description = "Hermes cannot work out its next run"
			if why := firstLine(fact.Sanitize(jstr(j["last_error"]))); why != "" {
				r.Description += ": " + why
			}
			r.Description += "."
		} else if t, ok := isoTime(jstr(j["next_run_at"]), zone); ok {
			r.NextRunAt = &t
		}
	}

	last, hasLast := isoTime(jstr(j["last_run_at"]), zone)
	if hasLast {
		r.LastRunAt = &last
	}
	if ex := jobj(j["latest_execution"]); jstr(ex["id"]) != "" {
		if run, ok := executionRun(ex, zone); ok {
			r.Runs = []provider.RoutineRun{run}
		}
	} else if hasLast {
		run := provider.RoutineRun{ID: "last:" + last.Format(time.RFC3339Nano), At: last, State: provider.RunStarted}
		if jstr(j["last_status"]) == "error" {
			run.State, run.Error = provider.RunFailed, firstLine(fact.Sanitize(jstr(j["last_error"])))
		}
		r.Runs = []provider.RoutineRun{run}
	}
	return r, true
}

// executionRun is a job's latest attempt (cron/executions.py) as a run.
func executionRun(ex map[string]json.RawMessage, zone *time.Location) (provider.RoutineRun, bool) {
	at, ok := isoTime(jstr(ex["started_at"]), zone)
	if !ok {
		if at, ok = isoTime(jstr(ex["claimed_at"]), zone); !ok {
			return provider.RoutineRun{}, false
		}
	}
	run := provider.RoutineRun{ID: fact.Sanitize(jstr(ex["id"])), At: at, State: provider.RunStarted}
	switch jstr(ex["status"]) {
	case "failed":
		run.State, run.Error = provider.RunFailed, firstLine(fact.Sanitize(jstr(ex["error"])))
	case "missed":
		run.State, run.Error = provider.RunFailed, "Hermes missed this run"
	case "cancelled":
		run.State, run.Error = provider.RunFailed, "Stopped in Hermes"
	}
	return run, true
}

var jobVerbs = map[string]string{provider.RoutineRunNow: "run", provider.RoutinePause: "pause", provider.RoutineResume: "resume"}

var _ provider.RoutineActor = (*Adapter)(nil)

// ActOnRoutine runs, pauses or resumes one job, once. Semper refuses what it
// did not offer before calling Hermes. An unclear answer (5xx, a timeout, a
// lost connection) is unknown and never sent again.
func (a *Adapter) ActOnRoutine(ctx context.Context, req provider.RoutineRequest) error {
	verb, ok := jobVerbs[req.Action]
	if !ok {
		return fmt.Errorf("%w: Semper can only run, pause or resume a Hermes job", provider.ErrRefused)
	}
	p, err := a.profile(req.BotID)
	if err != nil {
		return fmt.Errorf("%w: %w", provider.ErrRefused, err)
	}
	p.mu.Lock()
	r, known := p.jobs[req.RoutineID]
	p.mu.Unlock()
	switch {
	case !known:
		return fmt.Errorf("%w: Hermes no longer has this job, or Semper has not read it yet", provider.ErrRefused)
	case hasAction(r.Actions, req.Action):
	case req.Action == provider.RoutineRunNow && r.State == provider.RoutinePaused:
		return fmt.Errorf("%w: this job is paused. Hermes would also resume it, so resume it first", provider.ErrRefused)
	case req.Action == provider.RoutinePause && r.State == provider.RoutinePaused:
		return fmt.Errorf("%w: this job is already paused", provider.ErrRefused)
	case req.Action == provider.RoutineResume:
		return fmt.Errorf("%w: this job is not paused", provider.ErrRefused)
	default:
		return fmt.Errorf("%w: Semper cannot do that for this job", provider.ErrRefused)
	}

	err = p.c.do(ctx, http.MethodPost, "/api/jobs/"+url.PathEscape(req.RoutineID)+"/"+verb, nil, nil, "", nil)
	p.mu.Lock()
	p.jobsReadAt = time.Time{} // read the jobs again on the next roster read
	p.mu.Unlock()
	var api *APIError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &api) && api.Status == http.StatusNotFound:
		return fmt.Errorf("%w: Hermes no longer has this job", provider.ErrRefused)
	case errors.As(err, &api) && api.Status == http.StatusNotImplemented:
		return fmt.Errorf("%w: this Hermes has no cron module", provider.ErrRefused)
	case errors.As(err, &api) && api.Status == http.StatusBadRequest:
		return fmt.Errorf("%w: Hermes refused: %s", provider.ErrRefused, api.Message)
	}
	return mapErr(err)
}

func hasAction(actions []string, action string) bool {
	for _, x := range actions {
		if x == action {
			return true
		}
	}
	return false
}

// isoTime reads Hermes's datetime.isoformat() times: with an offset, or
// without one in zone, where Hermes runs (nil: not trusted). Times outside
// 2000 to 2100 are not trusted.
func isoTime(s string, zone *time.Location) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		if zone == nil {
			return time.Time{}, false
		}
		if t, err = time.ParseInLocation("2006-01-02T15:04:05.999999999", s, zone); err != nil {
			return time.Time{}, false
		}
	}
	t = t.UTC()
	if t.Year() < 2000 || t.Year() >= 2100 {
		return time.Time{}, false
	}
	return t, true
}

func capitalize(s string) string {
	r := []rune(s)
	if len(r) > 0 && r[0] >= 'a' && r[0] <= 'z' {
		r[0] -= 'a' - 'A'
	}
	return string(r)
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}

// JSON helpers: each returns the zero value for a missing or wrong-typed field.

func jobj(v json.RawMessage) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(v, &m) != nil {
		return nil
	}
	return m
}

func jstr(v json.RawMessage) string {
	var s string
	if json.Unmarshal(v, &s) != nil {
		return ""
	}
	return s
}

func jbool(v json.RawMessage) (bool, bool) {
	var b bool
	if json.Unmarshal(v, &b) != nil {
		return false, false
	}
	return b, true
}
