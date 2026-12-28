package hermesmock

// Cron jobs, as Hermes's API server serves them (gateway/platforms/
// api_server.py, cron/jobs.py; docs/HERMES_API.md 4.13): GET /api/jobs hides
// paused jobs unless include_disabled=true, and pause, resume and run each
// answer {"job": ...}. Run only sets next_run_at to now and un-pauses the
// job; the scheduler below fires due jobs into a cron session when the server
// is called, as Hermes's ticker would.

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Job is one cron job, simplified to what Semper reads.
type Job struct {
	ID, Name, Prompt string
	// Kind is the schedule's kind: cron, interval or once. Expr is a cron
	// expression; Display is Hermes's own words for the schedule.
	Kind, Expr, Display string
	Timezone            string // IANA; empty inherits the profile's zone
	Paused              bool
	PausedReason        string
	// State is Hermes's stored state when it is not plain scheduled or
	// paused: completed (a one-shot that ran its last time) or error.
	State      string
	NextRunAt  *time.Time
	LastRunAt  *time.Time
	LastStatus string // ok | error | delivery_failed
	LastError  string
	Execution  *Execution // the latest attempt, as latest_execution
	created    time.Time
}

// Execution is one attempt at running a job (cron/executions.py).
type Execution struct {
	ID, Status, Error string // status: claimed, running, completed, failed, cancelled, missed, unknown
	At                time.Time
}

var jobIDRe = regexp.MustCompile(`^[a-f0-9]{12}$`)

// AddJob adds a cron job to a profile. A scheduled job without a next run
// gets one an hour from now.
func (s *Server) AddJob(profile string, j Job) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Clock()
	j.created = now
	if j.NextRunAt == nil && !j.Paused && j.State == "" {
		next := now.Add(time.Hour)
		j.NextRunAt = &next
	}
	jj := j
	s.profiles[profile].jobs = append(s.profiles[profile].jobs, &jj)
}

// RemoveJob deletes a job, as `hermes cron remove` does.
func (s *Server) RemoveJob(profile, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.profiles[profile]
	for i, j := range p.jobs {
		if j.ID == id {
			p.jobs = append(p.jobs[:i], p.jobs[i+1:]...)
			return
		}
	}
}

// SetCron turns the cron module on or off: off, every /api/jobs call answers
// 501, as a Hermes without cron does.
func (s *Server) SetCron(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noCron = !on
}

// FailJobsNext makes the next jobs list answer with this status.
func (s *Server) FailJobsNext(status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failJobs = status
}

// JobCalls lists every job action the server took: "run <id>", "pause <id>".
func (s *Server) JobCalls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.jobCalls...)
}

// JobReads counts the jobs lists the server answered.
func (s *Server) JobReads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.jobReads
}

// jobs serves /api/jobs. Call with s.mu held.
func (s *Server) jobs(w http.ResponseWriter, r *http.Request, p *Profile, path string) {
	if s.noCron {
		writeJSON(w, 501, map[string]any{"error": "Cron module not available"})
		return
	}
	rest := strings.Trim(strings.TrimPrefix(path, "/api/jobs"), "/")
	if r.Method == "GET" && rest == "" {
		if s.failJobs != 0 {
			status := s.failJobs
			s.failJobs = 0
			writeJSON(w, status, map[string]any{"error": "scripted failure"})
			return
		}
		s.jobReads++
		include := r.URL.Query().Get("include_disabled")
		list := []any{}
		for _, j := range p.jobs {
			if j.Paused && include != "true" && include != "1" {
				continue
			}
			list = append(list, s.jobJSON(j))
		}
		writeJSON(w, 200, map[string]any{"jobs": list})
		return
	}
	id, verb, _ := strings.Cut(rest, "/")
	if !jobIDRe.MatchString(id) {
		writeJSON(w, 400, map[string]any{"error": "Invalid job ID format"})
		return
	}
	var j *Job
	for _, x := range p.jobs {
		if x.ID == id {
			j = x
		}
	}
	if j == nil {
		writeJSON(w, 404, map[string]any{"error": "Job not found"})
		return
	}
	now := s.Clock()
	switch {
	case r.Method == "GET" && verb == "":
	case r.Method == "POST" && verb == "pause":
		j.Paused, j.PausedReason = true, ""
	case r.Method == "POST" && verb == "resume":
		next := now.Add(time.Hour)
		j.Paused, j.PausedReason, j.NextRunAt = false, "", &next
	case r.Method == "POST" && verb == "run":
		if j.State == "completed" {
			writeJSON(w, 500, map[string]any{"error": fmt.Sprintf("Cannot run: job '%s' is completed (terminal).", j.Name)})
			return
		}
		j.Paused, j.PausedReason, j.NextRunAt = false, "", &now
	default:
		http.Error(w, "405: Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if verb != "" {
		s.jobCalls = append(s.jobCalls, verb+" "+id)
	}
	writeJSON(w, 200, map[string]any{"job": s.jobJSON(j)})
}

// fireJobs runs every due job once, into its own cron session, as Hermes's
// scheduler does. Call with s.mu held.
func (s *Server) fireJobs(p *Profile) {
	now := s.Clock()
	for _, j := range p.jobs {
		if j.Paused || j.State != "" || j.NextRunAt == nil || now.Before(*j.NextRunAt) {
			continue
		}
		session := fmt.Sprintf("cron_%s_%s", j.ID, now.UTC().Format("20060102_150405"))
		p.add(session, "cron", Message{Role: "user", Content: j.Prompt}, s.now())
		p.add(session, "cron", Message{Role: "assistant", Content: "Done: " + jobName(j) + ".", Finish: "stop"}, s.now())
		if se := p.sessions[session]; se != nil {
			se.Title = jobName(j)
		}
		at := now
		p.runCount++
		j.LastRunAt, j.LastStatus, j.LastError = &at, "ok", ""
		j.Execution = &Execution{ID: fmt.Sprintf("%032x", p.runCount), Status: "completed", At: at}
		if j.Kind == "once" {
			j.State, j.NextRunAt = "completed", nil
		} else {
			next := now.Add(24 * time.Hour)
			j.NextRunAt = &next
		}
	}
}

// jobName is the name Hermes shows: the job's, else its prompt's first 50
// characters (cron/jobs.py _normalize_job_record).
func jobName(j *Job) string {
	if j.Name != "" {
		return j.Name
	}
	name := j.Prompt
	if len(name) > 50 {
		name = name[:50]
	}
	return strings.TrimSpace(name)
}

// jobJSON is one job in Hermes's shape, normalized as list_jobs returns it.
func (s *Server) jobJSON(j *Job) map[string]any {
	state := j.State
	if state == "" {
		state = "scheduled"
		if j.Paused {
			state = "paused"
		}
	}
	schedule := map[string]any{"kind": j.Kind, "display": j.Display}
	if j.Kind == "cron" {
		schedule["expr"] = j.Expr
	}
	var pausedReason any
	if j.Paused && j.PausedReason != "" {
		pausedReason = j.PausedReason
	}
	var pausedAt any
	if j.Paused {
		pausedAt = isoTime(j.created)
	}
	out := map[string]any{"id": j.ID, "name": jobName(j), "prompt": j.Prompt, "skills": []any{}, "skill": nil, "model": nil,
		"provider": nil, "base_url": nil, "script": nil, "no_agent": false, "schedule": schedule, "schedule_display": j.Display,
		"repeat": map[string]any{"times": nil, "completed": 0}, "enabled": !j.Paused, "state": state, "paused_at": pausedAt,
		"paused_reason": pausedReason, "created_at": isoTime(j.created), "next_run_at": isoPtr(j.NextRunAt),
		"last_run_at": isoPtr(j.LastRunAt), "last_status": nilIfEmpty(j.LastStatus), "last_error": nilIfEmpty(j.LastError),
		"last_delivery_error": nil, "failure_streak": 0, "deliver": "local", "origin": nil, "live_execution": nil, "latest_execution": nil}
	if j.Timezone != "" {
		out["timezone"] = j.Timezone
	}
	if ex := j.Execution; ex != nil {
		finished := any(nil)
		if ex.Status != "claimed" && ex.Status != "running" {
			finished = isoTime(ex.At.Add(30 * time.Second))
		}
		out["latest_execution"] = map[string]any{"id": ex.ID, "job_id": j.ID, "source": "direct", "process_id": "mock", "pid": 4242,
			"process_started_at": nil, "status": ex.Status, "handoff_pending": 0, "handoff_started_at": nil,
			"claimed_at": isoTime(ex.At), "started_at": isoTime(ex.At), "finished_at": finished, "error": nilIfEmpty(ex.Error)}
	}
	return out
}

// isoTime is Python's datetime.isoformat() for an aware time: microseconds
// only when there are some, and the offset as +00:00.
func isoTime(t time.Time) string {
	if t.Nanosecond()/1000 == 0 {
		return t.Format("2006-01-02T15:04:05-07:00")
	}
	return t.Format("2006-01-02T15:04:05.000000-07:00")
}

func isoPtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return isoTime(*t)
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
