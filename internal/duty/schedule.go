// Package duty holds what a deadline (a duty, DESIGN 4 and ARCHITECTURE 8.4)
// needs that does not touch the store: its 5-field cron schedule, evaluated in
// the duty's time zone, and the rules a duty must pass before it is saved.
// Everything here is pure, so the reducer can use it.
package duty

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	// The time zone database, built in: Windows has none of its own, and a
	// replay should not depend on the machine's copy (DECISIONS 062).
	_ "time/tzdata"
)

// maxDays is how far Next and Prev look: past two leap days, so "0 0 29 2 *" is found.
const maxDays = 366*8 + 2

// Schedule is a parsed 5-field cron expression: minute, hour, day of month,
// month and day of week. Like cron, when both the day of month and the day of
// week are restricted, a day matches either one.
type Schedule struct {
	expr                     string
	fields                   [5]string
	minute, hour, dom, month uint64 // bit n set: value n matches
	dow                      uint64 // 0 is Sunday; 7 is folded into 0
	domStar, dowStar         bool
}

type fieldSpec struct {
	name     string
	min, max int
	names    map[string]int
}

var (
	monthNames = map[string]int{"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6, "jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12}
	dayNames   = map[string]int{"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6}
	specs      = [5]fieldSpec{
		{"minute", 0, 59, nil},
		{"hour", 0, 23, nil},
		{"day of month", 1, 31, nil},
		{"month", 1, 12, monthNames},
		{"day of week", 0, 7, dayNames},
	}
)

const fieldsHelp = "The schedule needs 5 fields: minute, hour, day of month, month and day of week."

// Problem is a reason a duty cannot be saved, as one plain sentence for the
// person: the API and the CLI show it as it is.
type Problem string

func (p Problem) Error() string { return string(p) }

func problemf(format string, args ...any) Problem { return Problem(fmt.Sprintf(format, args...)) }

// Parse reads a 5-field cron expression. Its error is one plain sentence.
func Parse(expr string) (*Schedule, error) {
	f := strings.Fields(expr)
	if len(f) != 5 {
		return nil, Problem(fieldsHelp)
	}
	s := &Schedule{expr: strings.Join(f, " ")}
	copy(s.fields[:], f)
	bits := make([]uint64, 5)
	for i, spec := range specs {
		b, err := parseField(f[i], spec)
		if err != nil {
			return nil, err
		}
		bits[i] = b
	}
	s.minute, s.hour, s.dom, s.month, s.dow = bits[0], bits[1], bits[2], bits[3], bits[4]
	if s.dow&(1<<7) != 0 {
		s.dow = s.dow&^(1<<7) | 1
	}
	s.domStar, s.dowStar = strings.HasPrefix(f[2], "*"), strings.HasPrefix(f[4], "*")
	return s, nil
}

// String is the schedule as written, with single spaces.
func (s *Schedule) String() string { return s.expr }

func parseField(field string, spec fieldSpec) (uint64, error) {
	var out uint64
	for _, item := range strings.Split(field, ",") {
		b, err := parseItem(item, spec)
		if err != nil {
			return 0, err
		}
		out |= b
	}
	return out, nil
}

func parseItem(item string, spec fieldSpec) (uint64, error) {
	bad := func() error {
		return problemf("The %s %q is not valid: use a number from %d to %d, a range like 1-5, a list or */n.", spec.name, item, spec.min, spec.max)
	}
	if item == "" {
		return 0, bad()
	}
	rng, stepText, hasStep := strings.Cut(item, "/")
	step := 1
	if hasStep {
		n, err := strconv.Atoi(stepText)
		if err != nil || n < 1 {
			return 0, problemf("The step in the %s %q must be a whole number above 0.", spec.name, item)
		}
		step = n
	}
	lo, hi := spec.min, spec.max
	switch {
	case rng == "*":
	case strings.Contains(rng, "-"):
		a, b, _ := strings.Cut(rng, "-")
		var err error
		if lo, err = value(a, spec); err != nil {
			return 0, bad()
		}
		if hi, err = value(b, spec); err != nil {
			return 0, bad()
		}
		if lo > hi {
			return 0, problemf("The %s range %q runs backwards: write the smaller number first.", spec.name, item)
		}
	default:
		v, err := value(rng, spec)
		if err != nil {
			return 0, bad()
		}
		lo = v
		if !hasStep {
			hi = v
		}
	}
	if lo < spec.min || hi > spec.max {
		return 0, problemf("The %s %q is out of range: use %d to %d.", spec.name, item, spec.min, spec.max)
	}
	var out uint64
	for v := lo; v <= hi; v += step {
		out |= 1 << uint(v)
	}
	return out, nil
}

func value(text string, spec fieldSpec) (int, error) {
	if v, ok := spec.names[strings.ToLower(text)]; ok {
		return v, nil
	}
	v, err := strconv.Atoi(text)
	if err != nil || text == "" || text[0] == '+' || text[0] == '-' {
		return 0, fmt.Errorf("not a number")
	}
	return v, nil // the caller checks the range
}

func has(bits uint64, v int) bool { return bits&(1<<uint(v)) != 0 }

// dayMatches reports whether a calendar day matches (cron's day rules).
func (s *Schedule) dayMatches(day time.Time) bool {
	if !has(s.month, int(day.Month())) {
		return false
	}
	dom, dow := has(s.dom, day.Day()), has(s.dow, int(day.Weekday()))
	switch {
	case s.domStar || s.dowStar:
		return dom && dow
	default:
		return dom || dow
	}
}

// Next is the first due time strictly after `after`, read in loc. A local time
// that does not exist (clocks going forward) is skipped; one that happens
// twice (clocks going back) counts once, the first time (ARCHITECTURE 8.4).
// It is the zero time when the schedule never comes due.
func (s *Schedule) Next(after time.Time, loc *time.Location) time.Time {
	la := after.In(loc)
	day := time.Date(la.Year(), la.Month(), la.Day(), 0, 0, 0, 0, time.UTC)
	for i := 0; i < maxDays; i, day = i+1, day.AddDate(0, 0, 1) {
		if !s.dayMatches(day) {
			continue
		}
		for h := 0; h < 24; h++ {
			if !has(s.hour, h) {
				continue
			}
			for m := 0; m < 60; m++ {
				if !has(s.minute, m) {
					continue
				}
				if t, ok := localInstant(day, h, m, loc); ok && t.After(after) {
					return t
				}
			}
		}
	}
	return time.Time{}
}

// Prev is the last due time strictly before `before`, by the same rules as Next.
func (s *Schedule) Prev(before time.Time, loc *time.Location) time.Time {
	lb := before.In(loc)
	day := time.Date(lb.Year(), lb.Month(), lb.Day(), 0, 0, 0, 0, time.UTC)
	for i := 0; i < maxDays; i, day = i+1, day.AddDate(0, 0, -1) {
		if !s.dayMatches(day) {
			continue
		}
		for h := 23; h >= 0; h-- {
			if !has(s.hour, h) {
				continue
			}
			for m := 59; m >= 0; m-- {
				if !has(s.minute, m) {
					continue
				}
				if t, ok := localInstant(day, h, m, loc); ok && t.Before(before) {
					return t
				}
			}
		}
	}
	return time.Time{}
}

// localInstant is the instant a wall-clock time on a calendar day happens in
// loc: false when that time does not exist there, the earlier one when it
// happens twice. It tries each UTC offset the zone uses around that day.
func localInstant(day time.Time, hour, minute int, loc *time.Location) (time.Time, bool) {
	naive := time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, time.UTC)
	var best time.Time
	found := false
	seen := map[int]bool{}
	for _, probe := range []time.Duration{-36 * time.Hour, -12 * time.Hour, 0, 12 * time.Hour, 36 * time.Hour} {
		_, off := naive.Add(probe).In(loc).Zone()
		if seen[off] {
			continue
		}
		seen[off] = true
		t := naive.Add(-time.Duration(off) * time.Second)
		lt := t.In(loc)
		if lt.Day() != day.Day() || lt.Month() != day.Month() || lt.Year() != day.Year() || lt.Hour() != hour || lt.Minute() != minute {
			continue
		}
		if !found || t.Before(best) {
			best, found = t, true
		}
	}
	return best, found
}

var dayWords = [7]string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}

// Describe says the schedule in words for the presets of DESIGN 7.6 (every
// day at, weekdays at, every week on), and a few other common ones. It is
// empty for anything else: show the schedule as written.
func (s *Schedule) Describe() string {
	minute, hour, dom, month, dow := s.fields[0], s.fields[1], s.fields[2], s.fields[3], s.fields[4]
	if dom != "*" || month != "*" {
		return ""
	}
	m, okM := plainNumber(minute, 59)
	h, okH := plainNumber(hour, 23)
	if okM && okH {
		at := fmt.Sprintf("%02d:%02d", h, m)
		switch {
		case dow == "*":
			return "Every day by " + at
		case dow == "1-5":
			return "Every weekday by " + at
		}
		if d, ok := dayOfWeek(dow); ok {
			return "Every " + dayWords[d] + " by " + at
		}
		return ""
	}
	if dow != "*" || !okM {
		return ""
	}
	if hour == "*" {
		return fmt.Sprintf("Every hour, at %d past", m)
	}
	if n, ok := strings.CutPrefix(hour, "*/"); ok {
		if every, ok := plainNumber(n, 23); ok && every > 1 && m == 0 {
			return fmt.Sprintf("Every %d hours", every)
		}
	}
	return ""
}

func plainNumber(text string, max int) (int, bool) {
	v, err := strconv.Atoi(text)
	if err != nil || text == "" || text[0] < '0' || text[0] > '9' || v > max {
		return 0, false
	}
	return v, true
}

func dayOfWeek(text string) (int, bool) {
	if v, ok := dayNames[strings.ToLower(text)]; ok {
		return v, true
	}
	v, ok := plainNumber(text, 7)
	return v % 7, ok
}
