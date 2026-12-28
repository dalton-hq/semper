package engine

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/secrets"
)

// An agent whose runs fail (DECISIONS 322). A provider can mark a turn as
// failed with no report from the agent: Hermes's failed_turn, a scheduled job
// it could not run. One cause often fails every job, many times a day, so an
// agent has one failed_run item for all of them: it names what fails, grows
// with each failure, says why once the provider does, and clears when each
// job works again.
//
// The item keeps what it knows in its details: the reason first, then one
// line per job with how many runs failed.

const (
	failWhy     = "Why"
	failMessage = "A message" // a run no job started
	failJob     = "A job"     // a scheduled run whose session has no name yet
	// failQuiet is how long a dismissed item stays away while its runs keep
	// failing: the person knows.
	failQuiet = 24 * time.Hour
	failDays  = 31 // how far back the last item is looked for
	maxWhy    = 200
)

// starterOf is the routine whose session an entry is from: by its name when
// the provider gives that, else by its id, once the roster has it.
func (r *reducer) starterOf(f fact.Fact) *RunStarter {
	if f.Routine != "" {
		return r.routineNamed(f.Routine)
	}
	if f.RoutineID == "" {
		return nil
	}
	b, _ := r.m.Bot(r.in.Provider, r.in.BotID)
	for _, rt := range b.Routines {
		if rt.ID == f.RoutineID {
			return &RunStarter{Kind: StarterRoutine, ID: rt.ID, Name: rt.Name}
		}
	}
	return nil
}

// routineNamed is the bot's routine by its name, as what started a run. A
// name the roster does not have, a job removed since, stays as the name.
func (r *reducer) routineNamed(name string) *RunStarter {
	out := &RunStarter{Kind: StarterRoutine, Name: name}
	if b, ok := r.m.Bot(r.in.Provider, r.in.BotID); ok {
		for _, rt := range b.Routines {
			if rt.Name == name {
				out.ID = rt.ID
			}
		}
	}
	return out
}

func failingName(run RunRow) string {
	if run.StartedBy != nil && run.StartedBy.Kind == StarterRoutine && run.StartedBy.Name != "" {
		return run.StartedBy.Name
	}
	if run.Trigger == string(fact.TriggerSchedule) {
		return failJob
	}
	return failMessage
}

func failingID(p provider.ID, botID string, day time.Time) string {
	return ID("int", KindFailedRun, "failing", string(p), botID, day.UTC().Format(time.DateOnly))
}

// isFailing tells this item from one a report raised, which has no details.
func isFailing(in InterruptRow) bool {
	return in.Kind == KindFailedRun && len(in.Details) > 0 && in.Details[0].Key == failWhy
}

func (r *reducer) failingItem(botID string) (InterruptRow, bool) {
	for _, in := range r.m.ActiveInterrupts(r.in.Provider, botID) {
		if isFailing(in) {
			return in, true
		}
	}
	return InterruptRow{}, false
}

// runFails puts a failed run on the agent's item, or raises it.
func (r *reducer) runFails(run RunRow, f fact.Fact) {
	why := cleanWhy(f.FailedWhy)
	in, ok := r.failingItem(run.BotID)
	if !ok {
		if r.failureDismissed(run, f.At) {
			return
		}
		in = InterruptRow{ID: failingID(run.Provider, run.BotID, f.At), Kind: KindFailedRun, Provider: run.Provider, BotID: run.BotID,
			State: IntOpen, CreatedAt: f.At, Details: []Detail{{Key: failWhy}}}
	}
	in.RunID = run.ID
	in.Details = countFailure(in.Details, failingName(run))
	if why == "" && failingName(run) == failMessage && in.Details[0].Value == "" {
		why = cleanWhy(f.Text) // no job list will say more
	}
	if why != "" {
		in.Details[0].Value = why
	}
	in = r.failingWords(in)
	if ok {
		r.emit(Event{Type: EvInterruptUpdated, Interrupt: &in, Reason: "failed again"})
		r.touch(in.BotID)
		return
	}
	r.emit(Event{Type: EvInterruptRaised, Interrupt: &in})
	r.touch(in.BotID)
}

// failureDismissed reports whether the person dismissed the agent's last
// item less than a day ago.
func (r *reducer) failureDismissed(run RunRow, at time.Time) bool {
	for d := 0; d < failDays; d++ {
		if in, ok := r.m.Interrupt(failingID(run.Provider, run.BotID, at.AddDate(0, 0, -d))); ok {
			return in.State == IntDismissed && in.ResolvedAt != nil && at.Sub(*in.ResolvedAt) < failQuiet
		}
	}
	return false
}

// runWorks takes a job that ran again off the agent's item. The last one
// clears it. A job that failed before it had a name goes with the next job
// that works: nothing later could name it.
func (r *reducer) runWorks(run RunRow, at time.Time) {
	in, ok := r.failingItem(run.BotID)
	if !ok {
		return
	}
	name := failingName(run)
	left := []Detail{in.Details[0]}
	for _, d := range in.Details[1:] {
		if d.Key == name || d.Key == failJob && run.Trigger == string(fact.TriggerSchedule) {
			continue
		}
		left = append(left, d)
	}
	switch {
	case len(left) == len(in.Details):
		return
	case len(left) == 1:
		r.clear(in, "next_run_succeeded", at)
		return
	}
	in.Details = left
	in = r.failingWords(in)
	r.emit(Event{Type: EvInterruptUpdated, Interrupt: &in, Reason: "one works again"})
	r.touch(in.BotID)
}

// whyItFails reads the reason again when the roster's routines changed: a
// provider can say it only there, after the run (Hermes's job list).
func (r *reducer) whyItFails(botID string) {
	cur, ok := r.failingItem(botID)
	if !ok {
		return
	}
	next := cur
	next.Details = append([]Detail(nil), cur.Details...)
	next = r.failingWords(next)
	if next.Title == cur.Title {
		return
	}
	r.emit(Event{Type: EvInterruptUpdated, Interrupt: &next, Reason: "why it fails"})
}

// failingWords fills the reason from the newest failed run of the jobs on
// the item, when the provider gives one, and writes the title.
func (r *reducer) failingWords(in InterruptRow) InterruptRow {
	jobs := map[string]bool{}
	for _, d := range in.Details[1:] {
		jobs[d.Key] = true
	}
	var newest time.Time
	if b, ok := r.m.Bot(in.Provider, in.BotID); ok {
		for _, rt := range b.Routines {
			if !jobs[rt.Name] || len(rt.Runs) == 0 {
				continue
			}
			last := rt.Runs[0]
			for _, run := range rt.Runs[1:] {
				if run.At.After(last.At) {
					last = run
				}
			}
			if why := cleanWhy(last.Error); last.State == provider.RunFailed && why != "" && last.At.After(newest) {
				newest, in.Details[0].Value = last.At, why
			}
		}
	}
	in.Title = failingTitle(in.Details)
	return in
}

// failingTitle is "Morning Brief. HTTP 429: ...", "Morning Brief, 3 runs.
// ...", "5 jobs, 21 runs. ...", "2 messages. ...", or the reason alone for one
// message.
func failingTitle(details []Detail) string {
	why, runs, jobs, name, message := details[0].Value, 0, 0, "", false
	for _, d := range details[1:] {
		runs += failedRuns(d)
		if d.Key == failMessage {
			message = true
			continue
		}
		jobs, name = jobs+1, d.Key
	}
	what := ""
	switch {
	case jobs == 0 && runs == 1 && why != "":
		return why
	case jobs == 0 && runs > 1:
		what, runs = fmt.Sprintf("%d messages", runs), 1
	case jobs == 0:
		what = failMessage
	case jobs == 1 && message:
		what = name + " and a message"
	case jobs == 1:
		what = name
	case message:
		what = fmt.Sprintf("%d jobs and a message", jobs)
	default:
		what = fmt.Sprintf("%d jobs", jobs)
	}
	if runs > 1 {
		what += fmt.Sprintf(", %d runs", runs)
	}
	if why == "" {
		return what
	}
	return what + ". " + why
}

func countFailure(details []Detail, name string) []Detail {
	out := append([]Detail(nil), details...)
	for i := 1; i < len(out); i++ {
		if out[i].Key == name {
			out[i].Value = fmt.Sprintf("%d runs", failedRuns(out[i])+1)
			return out
		}
	}
	return append(out, Detail{Key: name, Value: "1 run"})
}

func failedRuns(d Detail) int {
	n, _, _ := strings.Cut(d.Value, " ")
	i, err := strconv.Atoi(n)
	if err != nil {
		return 1
	}
	return i
}

// errorClass is the name of the exception a reason starts with, which tells
// a person nothing: "RuntimeError: ".
var errorClass = regexp.MustCompile(`^(?:[A-Za-z_][\w.]*)?(?:Error|Exception): +`)

// cleanWhy is a reason on one line, short, without the exception's name and
// the final period. One that looks like it holds a key is not shown.
func cleanWhy(why string) string {
	why = strings.Join(strings.Fields(fact.Sanitize(why)), " ")
	why = strings.TrimSuffix(errorClass.ReplaceAllString(why, ""), ".")
	if secrets.LooksLikeCredential(why, nil) {
		return ""
	}
	if r := []rune(why); len(r) > maxWhy {
		why = strings.TrimSpace(string(r[:maxWhy])) + "..."
	}
	return why
}
