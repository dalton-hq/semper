package claude

// Scheduled deployments as routines (docs/CLAUDE_API.md 1.6, DECISIONS 086).
// A live deployment is a routine of its agent: its schedule, its state, the
// next run, and its last runs with the session each one made. Semper runs,
// pauses or resumes one only when a person clicks, once per click.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
)

const (
	// consoleDeployments is the Console's deployments page, linked from the
	// scheduled deployments docs (cron and timezone semantics), in the
	// workspace the person gave (DECISIONS 103).
	consoleDeployments = "deployments"
	runsEvery          = time.Minute        // how often deployment runs are read with the roster
	runsWindow         = 7 * 24 * time.Hour // how far back the first read goes
	runsKept           = 5                  // runs per routine, newest first
	runsPage           = 100
	runsPages          = 10
	maxPrompt          = 4000
)

type deployment struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description *string `json:"description"`
	Agent       struct {
		ID string `json:"id"`
	} `json:"agent"`
	Status       string  `json:"status"`
	ArchivedAt   *string `json:"archived_at"`
	PausedReason *struct {
		Type  string `json:"type"`
		Error *struct {
			Type string `json:"type"`
		} `json:"error"`
	} `json:"paused_reason"`
	Schedule *struct {
		Expression string   `json:"expression"`
		Timezone   string   `json:"timezone"`
		Upcoming   []string `json:"upcoming_runs_at"`
	} `json:"schedule"`
	InitialEvents []struct {
		Type        string `json:"type"`
		Description string `json:"description"`
		Content     []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"initial_events"`
}

// prompt is what the deployment asks each session: its first user message's
// text, else the outcome it defines.
func (d deployment) prompt() string {
	for _, ev := range d.InitialEvents {
		var parts []string
		for _, c := range ev.Content {
			if c.Type == "text" {
				parts = append(parts, c.Text)
			}
		}
		switch {
		case ev.Type == "user.message" && len(parts) > 0:
			return clipRunes(fact.Sanitize(strings.TrimSpace(strings.Join(parts, "\n"))), maxPrompt)
		case ev.Type == "user.define_outcome" && ev.Description != "":
			return clipRunes(fact.Sanitize(strings.TrimSpace(ev.Description)), maxPrompt)
		}
	}
	return ""
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

type deploymentRun struct {
	ID           string  `json:"id"`
	DeploymentID string  `json:"deployment_id"`
	SessionID    *string `json:"session_id"`
	CreatedAt    string  `json:"created_at"`
	Trigger      struct {
		Type string `json:"type"`
	} `json:"trigger_context"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

// routineState is what the adapter remembers of deployments between reads.
type routineState struct {
	runs     map[string][]provider.RoutineRun // deployment id: newest first
	newest   time.Time                        // the newest run's created_at
	readAt   time.Time                        // when runs were last read; zero: read on the next roster read
	owner    map[string]string                // deployment id: agent id
	routines map[string]provider.Routine      // deployment id: as last listed
}

func (a *Adapter) now() time.Time {
	if a.opt.Now != nil {
		return a.opt.Now()
	}
	return time.Now()
}

// routinesByAgent reads the workspace's live deployments and, at most once a
// minute, their new runs. A key that cannot list deployments shows none.
func (a *Adapter) routinesByAgent(ctx context.Context) (map[string][]provider.Routine, error) {
	raws, err := a.list(ctx, "/v1/deployments", url.Values{"limit": {strconv.Itoa(listPage)}}, listPages)
	var api *claudeapi.APIError
	if errors.As(err, &api) && (api.Status == http.StatusNotFound || api.Status == http.StatusBadRequest) {
		return nil, nil // deployments not available to this key
	}
	if err != nil {
		return nil, err
	}
	var live []deployment
	for _, raw := range raws {
		var d deployment
		if json.Unmarshal(raw, &d) == nil && d.ID != "" && d.ArchivedAt == nil {
			live = append(live, d)
		}
	}
	if len(live) > 0 {
		if err := a.readRuns(ctx); err != nil {
			return nil, err
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.rt.owner = map[string]string{}
	a.rt.routines = map[string]provider.Routine{}
	out := map[string][]provider.Routine{}
	for _, d := range live {
		r := a.routine(d)
		a.rt.owner[d.ID] = d.Agent.ID
		a.rt.routines[d.ID] = r
		out[d.Agent.ID] = append(out[d.Agent.ID], r)
	}
	return out, nil
}

// routine turns a deployment into a routine. Call with a.mu held.
func (a *Adapter) routine(d deployment) provider.Routine {
	r := provider.Routine{ID: d.ID, Name: fact.Sanitize(d.Name), State: provider.RoutineActive,
		OpenURL: claudeapi.ConsoleURL(a.opt.Workspace, consoleDeployments),
		Runs:    append([]provider.RoutineRun(nil), a.rt.runs[d.ID]...)}
	if r.Name == "" {
		r.Name = d.ID
	}
	if d.Description != nil {
		r.Description = fact.Sanitize(strings.TrimSpace(*d.Description))
	}
	r.Prompt = d.prompt()
	if d.Schedule != nil {
		r.Schedule, r.TimeZone = fact.Sanitize(d.Schedule.Expression), fact.Sanitize(d.Schedule.Timezone)
		if len(d.Schedule.Upcoming) > 0 {
			if t, err := time.Parse(time.RFC3339Nano, d.Schedule.Upcoming[0]); err == nil {
				t = t.UTC()
				r.NextRunAt = &t
			}
		}
	} else {
		r.ScheduleNote = "Runs only when started"
	}
	r.Actions = []string{provider.RoutineRunNow}
	switch {
	case d.Status == "paused":
		r.State = provider.RoutinePaused
		r.NextRunAt = nil
		if d.PausedReason != nil && d.PausedReason.Type == "error" && d.PausedReason.Error != nil {
			r.PausedReason = "Claude paused it: " + runErrorWords(d.PausedReason.Error.Type, "")
		}
		r.Actions = append(r.Actions, provider.RoutineResume)
	case d.Schedule != nil:
		r.Actions = append(r.Actions, provider.RoutinePause)
	}
	return r
}

// readRuns reads the runs made since the last read: the last 7 days at
// first, then what is newer than the newest run seen. Not more than once a
// minute, unless an action asked for a fresh read.
func (a *Adapter) readRuns(ctx context.Context) error {
	now := a.now()
	a.mu.Lock()
	due := a.rt.readAt.IsZero() || !now.Before(a.rt.readAt.Add(runsEvery))
	q := url.Values{"limit": {strconv.Itoa(runsPage)}}
	if a.rt.newest.IsZero() {
		q.Set("created_at[gte]", now.Add(-runsWindow).UTC().Format(time.RFC3339))
	} else {
		q.Set("created_at[gt]", a.rt.newest.UTC().Format(time.RFC3339Nano))
	}
	a.mu.Unlock()
	if !due {
		return nil
	}
	raws, err := a.list(ctx, "/v1/deployment_runs", q, runsPages)
	var api *claudeapi.APIError
	if errors.As(err, &api) && (api.Status == http.StatusNotFound || api.Status == http.StatusBadRequest) {
		raws, err = nil, nil // runs not available to this key: routines show none
	}
	if err != nil {
		return err
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.rt.readAt = now
	if a.rt.runs == nil {
		a.rt.runs = map[string][]provider.RoutineRun{}
	}
	for _, raw := range raws {
		var dr deploymentRun
		if json.Unmarshal(raw, &dr) != nil || dr.ID == "" || dr.DeploymentID == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, dr.CreatedAt)
		if err != nil {
			continue
		}
		at = at.UTC()
		if at.After(a.rt.newest) {
			a.rt.newest = at
		}
		run := provider.RoutineRun{ID: dr.ID, At: at, Trigger: dr.Trigger.Type, State: provider.RunStarted}
		switch {
		case dr.SessionID != nil && *dr.SessionID != "":
			run.SessionID = *dr.SessionID
		case dr.Error != nil:
			run.State, run.Error = provider.RunFailed, runErrorWords(dr.Error.Type, dr.Error.Message)
		default:
			run.State = provider.RunFailed
		}
		a.rt.runs[dr.DeploymentID] = addRun(a.rt.runs[dr.DeploymentID], run)
	}
	return nil
}

// addRun keeps a deployment's newest runs, newest first, without repeats.
func addRun(runs []provider.RoutineRun, run provider.RoutineRun) []provider.RoutineRun {
	for _, r := range runs {
		if r.ID == run.ID {
			return runs
		}
	}
	runs = append(runs, run)
	sort.SliceStable(runs, func(i, j int) bool {
		if !runs[i].At.Equal(runs[j].At) {
			return runs[i].At.After(runs[j].At)
		}
		return runs[i].ID > runs[j].ID
	})
	if len(runs) > runsKept {
		runs = runs[:runsKept]
	}
	return runs
}

// runErrorWords says why Claude could not start a run, or paused a
// deployment, from the error's type (Docs: List Deployment Runs). An unknown
// type keeps Claude's own message.
func runErrorWords(typ, message string) string {
	switch typ {
	case "environment_archived_error":
		return "its environment was archived"
	case "environment_not_found_error":
		return "its environment is gone"
	case "agent_archived_error":
		return "its agent, or one of its subagents, was archived"
	case "vault_not_found_error", "vault_archived_error":
		return "a vault it uses is gone or archived"
	case "file_not_found_error":
		return "a file it uses is gone"
	case "memory_store_archived_error":
		return "a memory store it uses was archived"
	case "skill_not_found_error":
		return "a skill its agent uses is gone"
	case "session_resource_not_found_error":
		return "something it uses is gone"
	case "workspace_archived_error":
		return "its workspace was archived"
	case "organization_disabled_error":
		return "the organization is turned off"
	case "session_rate_limited_error":
		return "Claude was asked for too many sessions at once and skipped this run"
	case "session_creation_rejected_error":
		return "Claude refused to start the session"
	case "self_hosted_resources_unsupported_error":
		return "its self-hosted environment cannot mount the resources it needs"
	case "mcp_egress_blocked_error":
		return "the environment's network rules block an MCP server it uses"
	}
	if m := fact.Sanitize(strings.TrimSpace(message)); m != "" {
		return m
	}
	return "Claude did not say why"
}

var routineVerbs = map[string]string{provider.RoutineRunNow: "run", provider.RoutinePause: "pause", provider.RoutineResume: "unpause"}

var _ provider.RoutineActor = (*Adapter)(nil)

// ActOnRoutine runs, pauses or resumes one deployment, once. Semper refuses
// what it did not offer before calling Claude. Run now has no idempotency
// key, so an unclear answer is unknown and never sent again.
func (a *Adapter) ActOnRoutine(ctx context.Context, req provider.RoutineRequest) error {
	verb, ok := routineVerbs[req.Action]
	if !ok {
		return fmt.Errorf("%w: Semper can only run, pause or resume a Claude deployment", provider.ErrRefused)
	}
	a.mu.Lock()
	owner, known := a.rt.owner[req.RoutineID]
	r := a.rt.routines[req.RoutineID]
	a.mu.Unlock()
	switch {
	case !known:
		return fmt.Errorf("%w: Claude no longer has this routine, or Semper has not read it yet", provider.ErrRefused)
	case owner != req.BotID:
		return fmt.Errorf("%w: this routine belongs to another agent", provider.ErrRefused)
	case !hasAction(r.Actions, req.Action) && req.Action == provider.RoutinePause && r.State == provider.RoutinePaused:
		return fmt.Errorf("%w: this routine is already paused", provider.ErrRefused)
	case !hasAction(r.Actions, req.Action) && req.Action == provider.RoutineResume:
		return fmt.Errorf("%w: this routine is not paused", provider.ErrRefused)
	case !hasAction(r.Actions, req.Action):
		return fmt.Errorf("%w: this routine has no schedule to pause", provider.ErrRefused)
	}

	var run deploymentRun
	var out any
	if req.Action == provider.RoutineRunNow {
		out = &run
	}
	_, err := a.c.Do(ctx, http.MethodPost, "/v1/deployments/"+url.PathEscape(req.RoutineID)+"/"+verb, nil, nil, out)
	a.mu.Lock()
	a.rt.readAt = time.Time{} // read the runs again on the next roster read
	a.mu.Unlock()
	var api *claudeapi.APIError
	switch {
	case err == nil && run.Error != nil:
		return fmt.Errorf("%w: Claude could not start it: %s", provider.ErrRefused, runErrorWords(run.Error.Type, run.Error.Message))
	case err == nil:
		return nil
	case errors.As(err, &api) && api.Status == http.StatusNotFound:
		return fmt.Errorf("%w: Claude no longer has this deployment", provider.ErrRefused)
	case errors.As(err, &api) && api.Status >= 400 && api.Status < 500 && api.Status != http.StatusTooManyRequests &&
		api.Status != http.StatusUnauthorized && api.Status != http.StatusForbidden && api.Status != http.StatusRequestTimeout:
		return fmt.Errorf("%w: Claude refused: %s", provider.ErrRefused, api.Message)
	case errors.As(err, &api) && api.Status == http.StatusTooManyRequests:
		return fmt.Errorf("%w: Claude asked Semper to slow down. Try again in a minute", provider.ErrRefused)
	}
	return mapErr(err)
}

func hasAction(actions []string, a string) bool {
	for _, x := range actions {
		if x == a {
			return true
		}
	}
	return false
}
