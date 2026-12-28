package engine

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// jobRow is one row of a Hermes scheduled job's session, titled as Hermes
// titles it: the job's name and when it ran.
func jobRow(seq int, job string, at time.Time, msg map[string]any) map[string]any {
	msg["id"], msg["timestamp"] = seq, float64(at.UnixMilli())/1000
	return map[string]any{"kind": "message", "id": "m" + itoa(seq), "seq": seq,
		"session": map[string]any{"id": "cron_" + itoa(seq), "source": "cron", "title": job + " · Dec 24 07:33"}, "message": msg}
}

// job runs one scheduled job in Hermes: its prompt, then a reply, or the row
// Hermes writes when the turn failed.
func (s *sim) job(seq int, name string, at time.Time, reply string) {
	s.t.Helper()
	end := at.Add(2 * time.Minute)
	s.hermes(at, jobRow(seq, name, at, map[string]any{"role": "user", "content": "Write the brief."}))
	row := map[string]any{"role": "assistant", "content": reply, "finish_reason": "stop"}
	if reply == "" {
		row = map[string]any{"role": "assistant", "content": "Your request was not processed. Send it again.", "display_kind": "failed_turn"}
	}
	s.hermes(end, jobRow(seq+1, name, end, row))
}

// hermesRoster is Hermes with its jobs, each with how its last run ended.
func (s *sim) hermesRoster(at time.Time, failed map[string]string) []Event {
	s.t.Helper()
	var jobs []provider.Routine
	for i, name := range []string{"Morning Brief", "Call Analysis"} {
		r := provider.Routine{ID: "job-" + itoa(i), Name: name, State: provider.RoutineActive}
		if why, ok := failed[name]; ok {
			r.Runs = []provider.RoutineRun{{ID: name + at.String(), At: at, State: provider.RunFailed, Error: why}}
		}
		jobs = append(jobs, r)
	}
	return s.feed(Input{At: at, Kind: InputRoster, Provider: "hermes", Roster: []provider.Bot{{ID: "hermes-agent", Name: "Hermes", Routines: jobs}}})
}

func (s *sim) failing(state string) []InterruptRow {
	s.t.Helper()
	var out []InterruptRow
	for _, in := range s.m.interrupts {
		if in.Kind == KindFailedRun && in.State == state {
			out = append(out, in)
		}
	}
	return out
}

const limit = "RuntimeError: HTTP 429: The usage limit has been reached"

// TestAFailedTurnIsAFailedRun: Hermes marks the row of a turn that failed.
// The run failed; it did not just end.
func TestAFailedTurnIsAFailedRun(t *testing.T) {
	s := newSim(t)
	s.hermesRoster(t0, nil)
	s.job(1, "Morning Brief", t0.Add(time.Hour), "")
	runs := s.runs()
	if len(runs) != 1 || runs[0].State != RunFailed || runs[0].ClosedAt == nil {
		t.Fatalf("runs = %+v, want one failed", runs)
	}
	if by := runs[0].StartedBy; by == nil || by.Kind != StarterRoutine || by.Name != "Morning Brief" || by.ID != "job-0" {
		t.Errorf("started by = %+v, want the job by name", by)
	}
	if b, _ := s.m.Bot("hermes", "hermes-agent"); b.Health != HealthNeedsYou {
		t.Errorf("health = %s, want it to need you", b.Health)
	}
}

// TestFailingJobsAreOneItemThatSaysWhy: every job hits the same limit, ten
// times a day. That is one thing for the person, not ten (DECISIONS 322).
func TestFailingJobsAreOneItemThatSaysWhy(t *testing.T) {
	s := newSim(t)
	s.hermesRoster(t0, nil)
	first := t0.Add(time.Hour)
	s.job(1, "Morning Brief", first, "")
	in := s.failing(IntOpen)
	if len(in) != 1 || in[0].Title != "Morning Brief" || !in[0].CreatedAt.Equal(first.Add(2*time.Minute)) {
		t.Fatalf("items = %+v, want one that names the job", in)
	}
	// Hermes says why only in its job list, which Semper reads after.
	s.hermesRoster(first.Add(3*time.Minute), map[string]string{"Morning Brief": limit})
	if got := s.failing(IntOpen)[0].Title; got != "Morning Brief. HTTP 429: The usage limit has been reached" {
		t.Errorf("title = %q, want Hermes's reason", got)
	}
	if ev := s.hermesRoster(first.Add(4*time.Minute), map[string]string{"Morning Brief": limit}); len(ev) > 1 {
		t.Errorf("the same reason again gave %v", types(ev))
	}

	s.job(3, "Morning Brief", t0.Add(3*time.Hour), "")
	s.job(5, "Call Analysis", t0.Add(5*time.Hour), "")
	in = s.failing(IntOpen)
	if len(in) != 1 || in[0].Title != "2 jobs, 3 runs. HTTP 429: The usage limit has been reached" {
		t.Fatalf("items = %+v, want the one, grown", in)
	}
	if last := s.runs()[2]; in[0].RunID != last.ID {
		t.Errorf("it opens run %s, want the newest failure %s", in[0].RunID, last.ID)
	}
	if !in[0].CreatedAt.Equal(first.Add(2 * time.Minute)) {
		t.Errorf("since = %v, want the first failure", in[0].CreatedAt)
	}
}

// TestAFailingJobClearsWhenItWorksAgain: only the job that worked. Another
// one that still fails stays.
func TestAFailingJobClearsWhenItWorksAgain(t *testing.T) {
	s := newSim(t)
	s.hermesRoster(t0, nil)
	s.job(1, "Morning Brief", t0.Add(time.Hour), "")
	s.job(3, "Call Analysis", t0.Add(3*time.Hour), "")
	s.job(5, "Morning Brief", t0.Add(5*time.Hour), "Three meetings today.")
	in := s.failing(IntOpen)
	if len(in) != 1 || in[0].Title != "Call Analysis" {
		t.Fatalf("items = %+v, want only Call Analysis left", in)
	}
	s.job(7, "Call Analysis", t0.Add(7*time.Hour), "[SILENT]")
	if in := s.failing(IntOpen); len(in) != 0 {
		t.Errorf("items = %+v, want none", in)
	}
	if done := s.failing(IntResolved); len(done) != 1 || done[0].Resolution != "next_run_succeeded" {
		t.Errorf("cleared = %+v", done)
	}
	// It fails again the same day: that is news again.
	s.job(9, "Call Analysis", t0.Add(9*time.Hour), "")
	if in := s.failing(IntOpen); len(in) != 1 || in[0].Title != "Call Analysis" {
		t.Errorf("items = %+v, want one again", in)
	}
}

// TestAJobWithNoNameYet: Hermes titles a job's session after it ran, so one
// that failed can have no name. It is still a job, not a message of yours,
// and the next job that works takes it off.
func TestAJobWithNoNameYet(t *testing.T) {
	s := newSim(t)
	s.hermesRoster(t0, nil)
	unnamed := jobRow(1, "", t0, map[string]any{"role": "user", "content": "Write the brief."})
	delete(unnamed["session"].(map[string]any), "title")
	s.hermes(t0, unnamed)
	end := t0.Add(time.Minute)
	failed := jobRow(2, "", end, map[string]any{"role": "assistant", "content": "Your request was not processed.", "display_kind": "failed_turn"})
	delete(failed["session"].(map[string]any), "title")
	failed["session"].(map[string]any)["id"] = "cron_1" // one run, one session
	s.hermes(end, failed)
	s.job(3, "Call Analysis", t0.Add(2*time.Hour), "")
	if in := s.failing(IntOpen); len(in) != 1 || in[0].Title != "2 jobs, 2 runs" {
		t.Fatalf("items = %+v, want both jobs", in)
	}
	s.job(5, "Morning Brief", t0.Add(3*time.Hour), "Three meetings.")
	if in := s.failing(IntOpen); len(in) != 1 || in[0].Title != "Call Analysis" {
		t.Errorf("items = %+v, want only Call Analysis", in)
	}
}

// TestADismissedFailureStaysQuietForTheDay: Dismiss means the person knows.
// Each new failure that day would be the same news.
func TestADismissedFailureStaysQuietForTheDay(t *testing.T) {
	s := newSim(t)
	s.hermesRoster(t0, nil)
	s.job(1, "Morning Brief", t0.Add(time.Hour), "")
	in := s.failing(IntOpen)[0]
	s.feed(Input{At: t0.Add(2 * time.Hour), Kind: InputCommand, Provider: "hermes", BotID: "hermes-agent",
		Command: &CommandInput{Kind: CommandDismiss, InterruptID: in.ID}})
	s.job(3, "Morning Brief", t0.Add(3*time.Hour), "")
	if in := s.failing(IntOpen); len(in) != 0 {
		t.Fatalf("items = %+v, want none after a dismiss", in)
	}
	s.job(5, "Morning Brief", t0.Add(26*time.Hour), "")
	if in := s.failing(IntOpen); len(in) != 1 {
		t.Errorf("items = %+v, want one the next day", in)
	}
}

// TestAFailedMessageSaysWhy: a run the person started, whose end says why.
func TestAFailedMessageSaysWhy(t *testing.T) {
	s := newSim(t)
	s.hermesRoster(t0, nil)
	s.hermes(t0, hermesMessage(1, "user", "Clean the build folder.", t0))
	s.hermes(t0.Add(time.Minute), map[string]any{"kind": "run_end", "id": "end:" + hermesRun, "run_id": hermesRun, "session_id": "semper-1", "status": "failed",
		"seen_at_ms": t0.Add(time.Minute).UnixMilli(), "event": map[string]any{"error": "HTTP 429: The usage limit has been reached"}})
	in := s.failing(IntOpen)
	if len(in) != 1 || in[0].Title != "HTTP 429: The usage limit has been reached" {
		t.Fatalf("items = %+v, want the reason", in)
	}
	if got := fmt.Sprint(s.runs()[0].State); got != RunFailed {
		t.Errorf("run = %s", got)
	}
}

// TestAReasonIsShortAndHoldsNoKey: what a provider says about a failure is
// its own text, and can carry anything.
func TestAReasonIsShortAndHoldsNoKey(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{limit, "HTTP 429: The usage limit has been reached"},
		{"openai.RateLimitError: slow down.", "slow down"},
		{"The sync\n  did not finish.", "The sync did not finish"},
		{"401: invalid key ghp_abcdefghijklmnopqrstuvwxyz0123", ""},
		{"", ""},
		{strings.Repeat("a", 300), strings.Repeat("a", 200) + "..."},
	} {
		if got := cleanWhy(tt.in); got != tt.want {
			t.Errorf("cleanWhy(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
