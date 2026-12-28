package duty

import (
	"strings"
	"time"
	"unicode/utf8"
)

// What counts as doing the duty (ARCHITECTURE 8.4).
const (
	ExpectReceiptOK   = "receipt_ok"   // a run closed succeeded with a report naming the duty
	ExpectAnyActivity = "any_activity" // any message from the agent
)

// Limits and defaults. The defaults match the duties table (0001_init.sql).
const (
	MaxID           = 48
	MaxName         = 80
	DefaultGrace    = 15 * time.Minute
	DefaultLookback = 12 * time.Hour
	MaxGrace        = 24 * time.Hour
	MinLookback     = time.Minute
	MaxLookback     = 7 * 24 * time.Hour
	// MinGap is the shortest time between due times: each due time is a timer
	// input, and a deadline every few minutes is a monitor, not a deadline.
	MinGap = 15 * time.Minute
	// gapSample is how many due times Check looks at for the shortest gap.
	gapSample = 48
)

// Spec is a duty as the person defines it.
type Spec struct {
	ID       string
	Name     string
	Schedule string // 5-field cron
	TimeZone string // IANA
	Grace    time.Duration
	Lookback time.Duration
	Expect   string
}

// CheckID says whether an id can name a duty: the receipt's slug,
// [a-z0-9-]{1,48}, and never "null", which a report may write for no duty
// .
func CheckID(id string) error {
	if id == "null" {
		return Problem(`"null" cannot be a deadline id: pick another.`)
	}
	if id == "" || len(id) > MaxID {
		return idProblem
	}
	for i := 0; i < len(id); i++ {
		if c := id[i]; !('a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-') {
			return idProblem
		}
	}
	return nil
}

var idProblem = Problem("The deadline id must be 1 to 48 lower-case letters, digits or dashes.")

// Slug makes an id from a name: lower case, a dash for anything else, at most
// 48 characters. It is empty when the name has no letter or digit.
func Slug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if 'a' <= r && r <= 'z' || '0' <= r && r <= '9' {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			dash = false
			continue
		}
		dash = true
	}
	out := b.String()
	if len(out) > MaxID {
		out = strings.TrimRight(out[:MaxID], "-")
	}
	if out == "null" {
		out = "null-deadline"
	}
	return out
}

// LoadZone reads an IANA time zone. "Local" is refused: a duty means the same
// time wherever Semper runs.
func LoadZone(name string) (*time.Location, error) {
	if name == "" {
		return nil, Problem("Pick a time zone for the deadline.")
	}
	loc, err := time.LoadLocation(name)
	if err != nil || name == "Local" {
		return nil, problemf("Semper does not know the time zone %q: use a name like Europe/London.", name)
	}
	return loc, nil
}

// Check says whether the duty can be saved, as one plain sentence. from is
// the time its schedule is read from: now.
func (s Spec) Check(from time.Time) error {
	if err := CheckID(s.ID); err != nil {
		return err
	}
	name := strings.TrimSpace(s.Name)
	if name == "" {
		return Problem("Give the deadline a name.")
	}
	if utf8.RuneCountInString(name) > MaxName {
		return problemf("Keep the name to %d characters.", MaxName)
	}
	sched, err := Parse(s.Schedule)
	if err != nil {
		return err
	}
	loc, err := LoadZone(s.TimeZone)
	if err != nil {
		return err
	}
	switch s.Expect {
	case ExpectReceiptOK, ExpectAnyActivity:
	default:
		return Problem("Say what counts: a report that names the deadline, or any message from the agent.")
	}
	if s.Grace < 0 || s.Grace > MaxGrace {
		return Problem("Grace must be from 0 minutes to 24 hours.")
	}
	if s.Lookback < MinLookback || s.Lookback > MaxLookback {
		return Problem("Lookback must be from 1 minute to 7 days.")
	}
	_, gap, err := upcoming(sched, loc, from)
	if err != nil {
		return err
	}
	if gap != 0 && s.Grace >= gap {
		return Problem("Grace must be shorter than the time between due times.")
	}
	return nil
}

// upcoming lists the next due times and the shortest gap between them. It
// refuses a schedule that never comes due or comes due too often.
func upcoming(sched *Schedule, loc *time.Location, from time.Time) ([]time.Time, time.Duration, error) {
	due := NextDue(sched, loc, from, gapSample)
	if len(due) == 0 {
		return nil, 0, Problem("This schedule never comes due: check the day and the month.")
	}
	gap := time.Duration(0)
	for i := 1; i < len(due); i++ {
		if d := due[i].Sub(due[i-1]); gap == 0 || d < gap {
			gap = d
		}
	}
	if gap != 0 && gap < MinGap {
		return nil, 0, Problem("Due times must be at least 15 minutes apart.")
	}
	return due, gap, nil
}

// Preview is what the form shows before saving: the next n due times and the
// schedule in words (empty when it is not a preset), or why it cannot work.
func Preview(schedule, zone string, from time.Time, n int) ([]time.Time, string, error) {
	sched, err := Parse(schedule)
	if err != nil {
		return nil, "", err
	}
	loc, err := LoadZone(zone)
	if err != nil {
		return nil, "", err
	}
	due, _, err := upcoming(sched, loc, from)
	if err != nil {
		return nil, "", err
	}
	if len(due) > n {
		due = due[:n]
	}
	return due, sched.Describe(), nil
}

// NextDue lists up to n due times after from.
func NextDue(s *Schedule, loc *time.Location, from time.Time, n int) []time.Time {
	out := []time.Time{}
	at := from
	for len(out) < n {
		at = s.Next(at, loc)
		if at.IsZero() {
			break
		}
		out = append(out, at)
	}
	return out
}

// Window is the range of times that count for one due time: (Start, End].
type Window struct {
	Due, Start, End time.Time
}

// Holds reports whether t is inside the window.
func (w Window) Holds(t time.Time) bool { return t.After(w.Start) && !t.After(w.End) }

// WindowOf is the window of due time t: from t - lookback, or from the
// previous due time when that is later, so windows never stack up; to t + grace.
func WindowOf(s *Schedule, loc *time.Location, t time.Time, grace, lookback time.Duration) Window {
	start := t.Add(-lookback)
	if prev := s.Prev(t, loc); !prev.IsZero() && prev.After(start) {
		start = prev
	}
	return Window{Due: t, Start: start, End: t.Add(grace)}
}

// Holding lists the due times whose window holds t, earliest first: at most
// the one whose grace t is in and the next one.
func Holding(s *Schedule, loc *time.Location, t time.Time, grace, lookback time.Duration) []time.Time {
	var out []time.Time
	for due := s.Next(t.Add(-grace).Add(-time.Nanosecond), loc); !due.IsZero(); due = s.Next(due, loc) {
		w := WindowOf(s, loc, due, grace, lookback)
		if !w.Start.Before(t) {
			break
		}
		if w.Holds(t) {
			out = append(out, due)
		}
	}
	return out
}
