package hermes

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/hermes/hermesmock"
)

// routines reads the roster and returns the agent's routines by id.
func (e *env) routines() map[string]provider.Routine {
	e.t.Helper()
	bots, err := e.a.ListBots(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[string]provider.Routine{}
	for _, r := range bots[0].Routines {
		out[r.ID] = r
	}
	return out
}

func (e *env) act(id, action string) error {
	return e.a.ActOnRoutine(context.Background(), provider.RoutineRequest{BotID: botID, RoutineID: id, Action: action})
}

const (
	daily   = "a1b2c3d4e5f6"
	paused  = "b1b2c3d4e5f6"
	every   = "c1b2c3d4e5f6"
	oneshot = "d1b2c3d4e5f6"
	broken  = "e1b2c3d4e5f6"
)

// seedJobs adds the jobs Hermes's own `hermes cron` would make: a daily cron
// job in a zone, a paused one, an interval job, a one-shot that already ran
// its last time, and a recurring job Hermes cannot schedule.
func (e *env) seedJobs() {
	now := e.clock.Now()
	last := now.Add(-2 * time.Hour)
	e.m.AddJob("default", hermesmock.Job{ID: daily, Name: "Daily report", Prompt: "Write the daily report: inbox, calendar, backups.",
		Kind: "cron", Expr: "0 7 * * *", Display: "0 7 * * *", Timezone: "Europe/Berlin", LastRunAt: &last, LastStatus: "ok",
		Execution: &hermesmock.Execution{ID: "ex1", Status: "completed", At: last}})
	e.m.AddJob("default", hermesmock.Job{ID: paused, Name: "Weekly cleanup", Prompt: "Clean the downloads folder.",
		Kind: "cron", Expr: "0 9 * * 1", Display: "0 9 * * 1", Paused: true})
	e.m.AddJob("default", hermesmock.Job{ID: every, Name: "", Prompt: "Check the uptime of example.com and tell me if it is down.",
		Kind: "interval", Display: "every 30m", LastRunAt: &last, LastStatus: "error", LastError: "Network unreachable",
		Execution: &hermesmock.Execution{ID: "ex2", Status: "failed", At: last, Error: "Network unreachable"}})
	e.m.AddJob("default", hermesmock.Job{ID: oneshot, Name: "Remind me", Prompt: "Remind me to call the bank.", Kind: "once",
		Display: "once at 2026-11-14 10:00", State: "completed"})
	e.m.AddJob("default", hermesmock.Job{ID: broken, Name: "Odd schedule", Prompt: "Do the thing.", Kind: "cron", Expr: "61 * * * *",
		Display: "61 * * * *", State: "error", LastError: "Invalid cron expression"})
}

// TestJobsAreRoutines: Hermes's cron jobs are the agent's routines, read with
// the roster. Paused jobs are listed too; a one-shot that ran
// its last time is not.
func TestJobsAreRoutines(t *testing.T) {
	e := newEnv(t)
	e.seedJobs()
	rs := e.routines()
	if len(rs) != 4 {
		t.Fatalf("routines = %v, want 4 (the finished one-shot left out)", rs)
	}
	d := rs[daily]
	if d.Name != "Daily report" || d.Prompt != "Write the daily report: inbox, calendar, backups." || d.Schedule != "0 7 * * *" ||
		d.TimeZone != "Europe/Berlin" || d.State != provider.RoutineActive || d.NextRunAt == nil || d.OpenURL != "" {
		t.Errorf("daily = %+v", d)
	}
	if fmt.Sprint(d.Actions) != "[run_now pause]" {
		t.Errorf("daily actions = %v, want run now and pause", d.Actions)
	}
	if len(d.Runs) != 1 || d.Runs[0].State != provider.RunStarted || d.Runs[0].ID != "ex1" || d.LastRunAt == nil {
		t.Errorf("daily runs = %+v, last run %v", d.Runs, d.LastRunAt)
	}
	p := rs[paused]
	// Run now on a paused job would also resume it in Hermes: only Resume.
	if p.State != provider.RoutinePaused || p.NextRunAt != nil || fmt.Sprint(p.Actions) != "[resume]" || p.PausedReason != "" {
		t.Errorf("paused = %+v", p)
	}
	ev := rs[every]
	// Hermes names a job without one by its prompt's first 50 characters.
	if ev.Name != "Check the uptime of example.com and tell me if it" || ev.Schedule != "" || ev.ScheduleNote != "Every 30m" {
		t.Errorf("interval = %+v", ev)
	}
	if len(ev.Runs) != 1 || ev.Runs[0].State != provider.RunFailed || ev.Runs[0].Error != "Network unreachable" {
		t.Errorf("failed run = %+v", ev.Runs)
	}
	b := rs[broken]
	if b.State != provider.RoutineActive || !strings.Contains(b.Description, "Invalid cron expression") || b.NextRunAt != nil {
		t.Errorf("broken = %+v", b)
	}
}

// TestRunNowPauseAndResume: each action is one call to Hermes for that job,
// and the next roster read shows its effect.
func TestRunNowPauseAndResume(t *testing.T) {
	e := newEnv(t)
	e.seedJobs()
	e.routines()
	if err := e.act(daily, provider.RoutineRunNow); err != nil {
		t.Fatal(err)
	}
	e.clock.Add(time.Second)
	facts := e.fetch() // Hermes's scheduler ran it: a cron session in the thread
	if got := texts(facts); !strings.Contains(got, "Write the daily report") {
		t.Errorf("thread after Run now = %q", got)
	}
	if err := e.act(daily, provider.RoutinePause); err != nil {
		t.Fatal(err)
	}
	if d := e.routines()[daily]; d.State != provider.RoutinePaused || fmt.Sprint(d.Actions) != "[resume]" {
		t.Errorf("after pause = %+v", d)
	}
	if err := e.act(daily, provider.RoutineResume); err != nil {
		t.Fatal(err)
	}
	if d := e.routines()[daily]; d.State != provider.RoutineActive {
		t.Errorf("after resume = %+v", d)
	}
	if got := fmt.Sprint(e.m.JobCalls()); got != "[run "+daily+" pause "+daily+" resume "+daily+"]" {
		t.Errorf("calls Hermes got = %s", got)
	}
}

// TestRoutineActionsSemperDidNotOfferAreRefused: refused in words before any
// call, so nothing changes in Hermes.
func TestRoutineActionsSemperDidNotOfferAreRefused(t *testing.T) {
	e := newEnv(t)
	e.seedJobs()
	e.routines() // refusals rest on what Semper read
	for _, tt := range []struct {
		id, action, want string
	}{
		{paused, provider.RoutineRunNow, "resume it first"},
		{paused, provider.RoutinePause, "already paused"},
		{daily, provider.RoutineResume, "not paused"},
		{"f1b2c3d4e5f6", provider.RoutineRunNow, "not read it yet"},
		{daily, "delete", "only run, pause or resume"},
	} {
		if err := e.act(tt.id, tt.action); !errors.Is(err, provider.ErrRefused) || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s %s = %v, want refused: %s", tt.action, tt.id, err, tt.want)
		}
	}
	if calls := e.m.JobCalls(); len(calls) != 0 {
		t.Errorf("Hermes got %v, want no calls", calls)
	}
}

// TestRoutineActionErrors: Hermes's refusals change nothing and say why; an
// unclear answer is not a refusal, so the outbox never sends it again.
func TestRoutineActionErrors(t *testing.T) {
	e := newEnv(t)
	e.seedJobs()
	e.routines()
	e.m.RemoveJob("default", daily)
	if err := e.act(daily, provider.RoutineRunNow); !errors.Is(err, provider.ErrRefused) || !strings.Contains(err.Error(), "no longer has this job") {
		t.Errorf("gone job = %v", err)
	}
	e.m.FailNext(500)
	if err := e.act(every, provider.RoutineRunNow); err == nil || errors.Is(err, provider.ErrRefused) {
		t.Errorf("500 = %v, want an unclear failure", err)
	}
	e.m.FailNext(401)
	if err := e.act(every, provider.RoutinePause); !errors.Is(err, provider.ErrAuthExpired) {
		t.Errorf("401 = %v, want the key refused", err)
	}
}

// TestAFailedJobsReadKeepsTheRoster: a Hermes without cron, or a jobs read
// that fails, never fails the roster; the last list Semper read stays.
func TestAFailedJobsReadKeepsTheRoster(t *testing.T) {
	e := newEnv(t)
	e.seedJobs()
	if len(e.routines()) != 4 {
		t.Fatal("no routines")
	}
	e.m.FailJobsNext(500)
	e.clock.Add(2 * time.Minute)
	if rs := e.routines(); len(rs) != 4 {
		t.Errorf("after a failed read = %d routines, want the last 4", len(rs))
	}
	fresh := newEnv(t)
	fresh.m.SetCron(false)
	if rs := fresh.routines(); len(rs) != 0 {
		t.Errorf("without cron = %v, want none", rs)
	}
}

// TestJobsAreReadAtMostEveryMinute: the roster is read every 15 s; jobs are
// read with it at most once a minute, and again right after an action.
func TestJobsAreReadAtMostEveryMinute(t *testing.T) {
	e := newEnv(t)
	e.seedJobs()
	e.routines()
	e.routines()
	if n := e.m.JobReads(); n != 1 {
		t.Errorf("job reads = %d, want 1 within a minute", n)
	}
	e.clock.Add(61 * time.Second)
	e.routines()
	if n := e.m.JobReads(); n != 2 {
		t.Errorf("job reads = %d, want 2 after a minute", n)
	}
	if err := e.act(daily, provider.RoutinePause); err != nil {
		t.Fatal(err)
	}
	e.routines()
	if n := e.m.JobReads(); n != 3 {
		t.Errorf("job reads = %d, want 3 right after an action", n)
	}
}

func TestCapabilitiesIncludeRoutines(t *testing.T) {
	if c := New(nil, Options{}).Capabilities(); !c.Routines {
		t.Errorf("caps = %+v, want routines", c)
	}
}
