package claude

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// routinesEnv is an agent with two deployments: a nightly build that ran
// twice (once it could not start) and a weekly report someone paused.
func routinesEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.a.opt.Now = e.clock.Now
	e.m.AddDeployment("depl_01nightly", agentID, "Nightly build", "0 2 * * *", "Asia/Jerusalem", false)
	e.m.AddDeployment("depl_01weekly", agentID, "Weekly report", "0 9 * * 1", "UTC", true)
	e.m.AddSession("sesn_01night1", agentID, "Nightly build", "depl_01nightly")
	e.m.AddDeploymentRun("depl_01nightly", "sesn_01night1", "schedule", e.clock.Now().Add(-31*time.Hour), "", "")
	e.m.AddDeploymentRun("depl_01nightly", "", "schedule", e.clock.Now().Add(-7*time.Hour), "session_rate_limited_error", "too many sessions")
	return e
}

func routineByID(t *testing.T, b provider.Bot, id string) provider.Routine {
	t.Helper()
	for _, r := range b.Routines {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("no routine %s in %+v", id, b.Routines)
	return provider.Routine{}
}

func listOne(t *testing.T, a *Adapter) provider.Bot {
	t.Helper()
	bots, err := a.ListBots(context.Background())
	if err != nil || len(bots) != 1 {
		t.Fatalf("bots = %+v, %v", bots, err)
	}
	return bots[0]
}

// TestDeploymentsAreRoutines: each live scheduled deployment is a routine of
// its agent, with its schedule, its state, the next run and its last runs,
// newest first. They are no longer lines in the description.
func TestDeploymentsAreRoutines(t *testing.T) {
	e := routinesEnv(t)
	b := listOne(t, e.a)
	if strings.Contains(b.Description, "Scheduled:") || b.Description != "Builds and ships the web app." {
		t.Errorf("description = %q", b.Description)
	}
	if len(b.Routines) != 2 {
		t.Fatalf("routines = %+v", b.Routines)
	}
	night := routineByID(t, b, "depl_01nightly")
	if night.Name != "Nightly build" || night.Prompt != "Run Nightly build." || night.Schedule != "0 2 * * *" || night.TimeZone != "Asia/Jerusalem" || night.State != provider.RoutineActive {
		t.Errorf("nightly = %+v", night)
	}
	if night.NextRunAt == nil || !night.NextRunAt.Equal(e.clock.Now().Add(time.Hour).Truncate(time.Second)) {
		t.Errorf("next run = %v", night.NextRunAt)
	}
	if !slices.Equal(night.Actions, []string{provider.RoutineRunNow, provider.RoutinePause}) {
		t.Errorf("actions = %v", night.Actions)
	}
	if night.OpenURL != "https://platform.claude.com/workspaces/default/deployments" || night.CannotStart != "" {
		t.Errorf("open url = %q, cannot start = %q", night.OpenURL, night.CannotStart)
	}
	if len(night.Runs) != 2 {
		t.Fatalf("runs = %+v", night.Runs)
	}
	failed, started := night.Runs[0], night.Runs[1]
	if failed.State != provider.RunFailed || failed.SessionID != "" || failed.Trigger != "schedule" ||
		failed.Error != "Claude was asked for too many sessions at once and skipped this run" || failed.Inferred {
		t.Errorf("failed run = %+v", failed)
	}
	if started.State != provider.RunStarted || started.SessionID != "sesn_01night1" || !started.At.Equal(e.clock.Now().Add(-31*time.Hour)) {
		t.Errorf("started run = %+v", started)
	}

	weekly := routineByID(t, b, "depl_01weekly")
	if weekly.State != provider.RoutinePaused || weekly.PausedReason != "" || len(weekly.Runs) != 0 ||
		!slices.Equal(weekly.Actions, []string{provider.RoutineRunNow, provider.RoutineResume}) {
		t.Errorf("weekly = %+v", weekly)
	}
}

// TestADeploymentPausedByAnErrorSaysWhy, and one without a schedule runs only
// when started; an archived one is left out.
func TestDeploymentStatesInWords(t *testing.T) {
	e := newEnv(t)
	e.a.opt.Now = e.clock.Now
	e.m.AddDeployment("depl_01broken", agentID, "Sync", "*/30 * * * *", "UTC", false)
	e.m.PauseForError("depl_01broken", "environment_archived_error")
	e.m.AddManualDeployment("depl_01manual", agentID, "Release notes")
	e.m.AddDeployment("depl_01old", agentID, "Old job", "0 0 * * *", "UTC", false)
	e.m.Archive("depl_01old")
	b := listOne(t, e.a)
	if len(b.Routines) != 2 {
		t.Fatalf("routines = %+v", b.Routines)
	}
	broken := routineByID(t, b, "depl_01broken")
	if broken.State != provider.RoutinePaused || broken.PausedReason != "Claude paused it: its environment was archived" {
		t.Errorf("broken = %+v", broken)
	}
	manual := routineByID(t, b, "depl_01manual")
	if manual.Schedule != "" || manual.ScheduleNote != "Runs only when started" || manual.NextRunAt != nil ||
		!slices.Equal(manual.Actions, []string{provider.RoutineRunNow}) {
		t.Errorf("manual = %+v", manual)
	}
}

// TestRoutineRunsAreReadOnceAMinute: runs are read with the roster at most
// once a minute, and only what is new after the first read.
func TestRoutineRunsAreReadOnceAMinute(t *testing.T) {
	e := routinesEnv(t)
	listOne(t, e.a)
	if q := e.m.RunListQueries(); len(q) != 1 || !strings.Contains(q[0], "created_at%5Bgte%5D=2026-11-08T09%3A00%3A00Z") {
		t.Fatalf("first run list = %v", q)
	}
	e.m.AddSession("sesn_01night2", agentID, "Nightly build", "depl_01nightly")
	e.m.AddDeploymentRun("depl_01nightly", "sesn_01night2", "schedule", e.clock.Now(), "", "")
	e.clock.Add(15 * time.Second)
	if b := listOne(t, e.a); len(routineByID(t, b, "depl_01nightly").Runs) != 2 || len(e.m.RunListQueries()) != 1 {
		t.Errorf("runs were read again within a minute: %v", e.m.RunListQueries())
	}
	e.clock.Add(time.Minute)
	b := listOne(t, e.a)
	q := e.m.RunListQueries()
	if len(q) != 2 || !strings.Contains(q[1], "created_at%5Bgt%5D=") {
		t.Errorf("second run list = %v", q)
	}
	night := routineByID(t, b, "depl_01nightly")
	if len(night.Runs) != 3 || night.Runs[0].SessionID != "sesn_01night2" {
		t.Errorf("runs after a minute = %+v", night.Runs)
	}
}

// TestRunNowPauseAndResume: each action is one call to Claude, and the next
// roster read shows what changed without waiting a minute.
func TestRunNowPauseAndResume(t *testing.T) {
	e := routinesEnv(t)
	ctx := context.Background()
	listOne(t, e.a)

	if err := e.a.ActOnRoutine(ctx, provider.RoutineRequest{BotID: agentID, RoutineID: "depl_01nightly", Action: provider.RoutineRunNow}); err != nil {
		t.Fatal(err)
	}
	if err := e.a.ActOnRoutine(ctx, provider.RoutineRequest{BotID: agentID, RoutineID: "depl_01nightly", Action: provider.RoutinePause}); err != nil {
		t.Fatal(err)
	}
	b := listOne(t, e.a)
	night := routineByID(t, b, "depl_01nightly")
	if night.State != provider.RoutinePaused || len(night.Runs) != 3 || night.Runs[0].Trigger != "manual" || night.Runs[0].SessionID == "" {
		t.Errorf("after run now and pause = %+v", night)
	}
	if err := e.a.ActOnRoutine(ctx, provider.RoutineRequest{BotID: agentID, RoutineID: "depl_01weekly", Action: provider.RoutineResume}); err != nil {
		t.Fatal(err)
	}
	if weekly := routineByID(t, listOne(t, e.a), "depl_01weekly"); weekly.State != provider.RoutineActive {
		t.Errorf("after resume = %+v", weekly)
	}
	if got := e.m.Actions(); !slices.Equal(got, []string{"run depl_01nightly", "pause depl_01nightly", "unpause depl_01weekly"}) {
		t.Errorf("calls = %v", got)
	}
}

// TestRunNowIsNeverSentTwice: Claude takes no idempotency key, so a Run now
// whose answer is lost is unknown, never refused, and is not sent again.
func TestRunNowIsNeverSentTwice(t *testing.T) {
	e := routinesEnv(t)
	listOne(t, e.a)
	e.m.LoseNextAnswer()
	err := e.a.ActOnRoutine(context.Background(), provider.RoutineRequest{BotID: agentID, RoutineID: "depl_01nightly", Action: provider.RoutineRunNow})
	if err == nil || errors.Is(err, provider.ErrRefused) {
		t.Fatalf("a lost answer = %v, want unknown", err)
	}
	if got := e.m.Actions(); !slices.Equal(got, []string{"run depl_01nightly"}) {
		t.Errorf("calls = %v", got)
	}
}

// TestRoutineActionRefusals: what Claude refuses changed nothing, in words.
// Semper refuses what it never offers before calling Claude.
func TestRoutineActionRefusals(t *testing.T) {
	ctx := context.Background()
	e := routinesEnv(t)
	listOne(t, e.a)
	for _, tt := range []struct {
		name string
		req  provider.RoutineRequest
		want string
	}{
		{"an unknown action", provider.RoutineRequest{BotID: agentID, RoutineID: "depl_01nightly", Action: "archive"}, "Semper can only run, pause or resume"},
		{"a routine Semper never listed", provider.RoutineRequest{BotID: agentID, RoutineID: "depl_01nope", Action: provider.RoutinePause}, "no longer has this routine"},
		{"another agent's routine", provider.RoutineRequest{BotID: "agent_01other", RoutineID: "depl_01nightly", Action: provider.RoutinePause}, "belongs to another agent"},
		{"an action it does not offer now", provider.RoutineRequest{BotID: agentID, RoutineID: "depl_01weekly", Action: provider.RoutinePause}, "already paused"},
	} {
		err := e.a.ActOnRoutine(ctx, tt.req)
		if !errors.Is(err, provider.ErrRefused) || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: err = %v, want %q", tt.name, err, tt.want)
		}
	}
	if got := e.m.Actions(); len(got) != 0 {
		t.Errorf("Semper called Claude for a refusal: %v", got)
	}

	e.m.FailNext(404)
	if err := e.a.ActOnRoutine(ctx, provider.RoutineRequest{BotID: agentID, RoutineID: "depl_01nightly", Action: provider.RoutinePause}); !errors.Is(err, provider.ErrRefused) ||
		!strings.Contains(err.Error(), "Claude no longer has this deployment") {
		t.Errorf("404 = %v", err)
	}
	e.m.FailNext(401)
	if err := e.a.ActOnRoutine(ctx, provider.RoutineRequest{BotID: agentID, RoutineID: "depl_01nightly", Action: provider.RoutinePause}); !errors.Is(err, provider.ErrAuthExpired) {
		t.Errorf("401 = %v", err)
	}

	e.m.BreakEnvironment("depl_01nightly")
	err := e.a.ActOnRoutine(ctx, provider.RoutineRequest{BotID: agentID, RoutineID: "depl_01nightly", Action: provider.RoutineRunNow})
	if !errors.Is(err, provider.ErrRefused) || !strings.Contains(err.Error(), "Claude could not start it: its environment was archived") {
		t.Errorf("a run Claude recorded as failed = %v", err)
	}
}

// TestRoutinesCapability: Claude Managed Agents has routines Semper can act on.
func TestRoutinesCapability(t *testing.T) {
	a := newEnv(t).a
	if !a.Capabilities().Routines {
		t.Error("Routines is off")
	}
	var _ provider.RoutineActor = a
}
