package duty

import (
	"strings"
	"testing"
	"time"
)

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func mustParse(t *testing.T, expr string) *Schedule {
	t.Helper()
	s, err := Parse(expr)
	if err != nil {
		t.Fatalf("Parse(%q): %v", expr, err)
	}
	return s
}

// next lists n due times after from.
func next(t *testing.T, expr string, loc *time.Location, from time.Time, n int) []time.Time {
	t.Helper()
	s := mustParse(t, expr)
	out := make([]time.Time, 0, n)
	at := from
	for i := 0; i < n; i++ {
		at = s.Next(at, loc)
		if at.IsZero() {
			t.Fatalf("%q has no due time after %s", expr, from)
		}
		out = append(out, at)
	}
	return out
}

func utc(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t.UTC()
}

func sameTimes(t *testing.T, got []time.Time, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d times, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if !got[i].Equal(utc(want[i])) {
			t.Errorf("time %d = %s, want %s", i, got[i].UTC().Format(time.RFC3339), want[i])
		}
	}
}

func TestParseRefusesBadSchedulesInOneSentence(t *testing.T) {
	cases := map[string]string{
		"":              "5 fields",
		"0 10 * *":      "5 fields",
		"0 10 * * * *":  "5 fields",
		"60 10 * * *":   "minute",
		"0 24 * * *":    "hour",
		"0 10 0 * *":    "day of month",
		"0 10 * 13 *":   "month",
		"0 10 * * 8":    "day of week",
		"0 10 * * mon-": "day of week",
		"*/0 * * * *":   "step",
		"5-1 * * * *":   "minute",
		"a 10 * * *":    "minute",
		"@daily":        "5 fields",
		"0 10 ** * *":   "day of month",
	}
	for expr, want := range cases {
		_, err := Parse(expr)
		if err == nil {
			t.Errorf("Parse(%q) took it", expr)
			continue
		}
		msg := err.Error()
		if !strings.Contains(msg, want) {
			t.Errorf("Parse(%q) = %q, want it to mention %q", expr, msg, want)
		}
		if !strings.HasSuffix(msg, ".") || strings.Count(msg, ". ") > 0 {
			t.Errorf("Parse(%q) = %q, want one sentence", expr, msg)
		}
	}
}

func TestParseTakesListsRangesStepsAndNames(t *testing.T) {
	for _, expr := range []string{"0 10 * * *", "30 8 * * 1-5", "0 9 * * MON", "0 9 * * sun,sat", "*/15 * * * *",
		"0 9-17/2 * * *", "0 0 1 jan *", "0 12 * * 7", "5,35 */3 1-15 * *", "0 6/6 * * *"} {
		if _, err := Parse(expr); err != nil {
			t.Errorf("Parse(%q): %v", expr, err)
		}
	}
}

func TestNextInUTC(t *testing.T) {
	sameTimes(t, next(t, "0 10 * * *", time.UTC, utc("2026-11-13T09:00:00Z"), 3),
		"2026-11-13T10:00:00Z", "2026-11-14T10:00:00Z", "2026-11-15T10:00:00Z")
	// Strictly after: a due time equal to from is not next.
	sameTimes(t, next(t, "0 10 * * *", time.UTC, utc("2026-11-13T10:00:00Z"), 1), "2026-11-14T10:00:00Z")
	// Weekdays from a Friday afternoon (13 Nov 2026 is a Friday).
	sameTimes(t, next(t, "30 8 * * 1-5", time.UTC, utc("2026-11-13T09:00:00Z"), 2), "2026-11-16T08:30:00Z", "2026-11-17T08:30:00Z")
	// 7 is Sunday too.
	sameTimes(t, next(t, "0 12 * * 7", time.UTC, utc("2026-11-13T00:00:00Z"), 1), "2026-11-15T12:00:00Z")
	// Steps and lists.
	sameTimes(t, next(t, "*/20 9 * * *", time.UTC, utc("2026-11-13T08:00:00Z"), 4),
		"2026-11-13T09:00:00Z", "2026-11-13T09:20:00Z", "2026-11-13T09:40:00Z", "2026-11-14T09:00:00Z")
}

func TestDayOfMonthOrDayOfWeekWhenBothAreSet(t *testing.T) {
	// Like cron: the 1st of the month, or any Monday. 16 Nov 2026 is a Monday.
	sameTimes(t, next(t, "0 9 1 * 1", time.UTC, utc("2026-11-13T00:00:00Z"), 3),
		"2026-11-16T09:00:00Z", "2026-11-23T09:00:00Z", "2026-11-30T09:00:00Z")
	sameTimes(t, next(t, "0 9 1 * 1", time.UTC, utc("2026-11-30T10:00:00Z"), 1), "2026-12-01T09:00:00Z")
	// One of them a star: only the other counts.
	sameTimes(t, next(t, "0 9 * * 1", time.UTC, utc("2026-11-30T10:00:00Z"), 1), "2026-12-07T09:00:00Z")
}

func TestNextAcrossDSTInNewYork(t *testing.T) {
	ny := zone(t, "America/New_York")
	// Clocks go forward at 02:00 on 8 Mar 2026: 09:00 stays 09:00 local.
	sameTimes(t, next(t, "0 9 * * *", ny, utc("2026-03-07T00:00:00Z"), 3),
		"2026-03-07T14:00:00Z", "2026-03-08T13:00:00Z", "2026-03-09T13:00:00Z")
	// 02:30 does not exist on 8 Mar: that day is skipped.
	sameTimes(t, next(t, "30 2 * * *", ny, utc("2026-03-07T00:00:00Z"), 2),
		"2026-03-07T07:30:00Z", "2026-03-09T06:30:00Z")
	// Clocks go back at 02:00 on 1 Nov 2026: 01:30 happens twice and counts once, the first time.
	sameTimes(t, next(t, "30 1 * * *", ny, utc("2026-10-31T12:00:00Z"), 2),
		"2026-11-01T05:30:00Z", "2026-11-02T06:30:00Z")
	// Every 30 minutes through the repeated hour: no time twice, none missing.
	sameTimes(t, next(t, "*/30 * * * *", ny, utc("2026-11-01T04:00:00Z"), 5),
		"2026-11-01T04:30:00Z", "2026-11-01T05:00:00Z", "2026-11-01T05:30:00Z", "2026-11-01T07:00:00Z", "2026-11-01T07:30:00Z")
	// From inside the second 01:xx, the 01:30 already passed.
	sameTimes(t, next(t, "30 1 * * *", ny, utc("2026-11-01T06:15:00Z"), 1), "2026-11-02T06:30:00Z")
}

func TestNextAcrossDSTInJerusalem(t *testing.T) {
	jer := zone(t, "Asia/Jerusalem")
	// Clocks go forward at 02:00 on Friday 27 Mar 2026.
	sameTimes(t, next(t, "0 10 * * *", jer, utc("2026-03-26T00:00:00Z"), 3),
		"2026-03-26T08:00:00Z", "2026-03-27T07:00:00Z", "2026-03-28T07:00:00Z")
	sameTimes(t, next(t, "30 2 * * *", jer, utc("2026-03-26T00:00:00Z"), 2),
		"2026-03-26T00:30:00Z", "2026-03-27T23:30:00Z")
	// Clocks go back at 02:00 on Sunday 25 Oct 2026: 01:30 once, the first time.
	sameTimes(t, next(t, "30 1 * * *", jer, utc("2026-10-24T12:00:00Z"), 2),
		"2026-10-24T22:30:00Z", "2026-10-25T23:30:00Z")
	// Weekdays in Israel are Sunday to Thursday.
	sameTimes(t, next(t, "0 9 * * 0-4", jer, utc("2026-10-22T12:00:00Z"), 2),
		"2026-10-25T07:00:00Z", "2026-10-26T07:00:00Z")
}

func TestPrevIsNextBackwards(t *testing.T) {
	ny := zone(t, "America/New_York")
	for _, expr := range []string{"0 9 * * *", "30 2 * * *", "30 1 * * *", "*/30 * * * *", "0 9 1 * 1", "15 */3 * * 1-5"} {
		s := mustParse(t, expr)
		at := utc("2026-10-28T00:00:00Z")
		var times []time.Time
		for i := 0; i < 40; i++ {
			at = s.Next(at, ny)
			times = append(times, at)
		}
		for i := len(times) - 1; i > 0; i-- {
			if got := s.Prev(times[i], ny); !got.Equal(times[i-1]) {
				t.Errorf("%q: Prev(%s) = %s, want %s", expr, times[i].UTC(), got.UTC(), times[i-1].UTC())
			}
		}
	}
}

func TestAScheduleThatNeverComesDueHasNoNext(t *testing.T) {
	s := mustParse(t, "0 0 30 2 *")
	if got := s.Next(utc("2026-01-01T00:00:00Z"), time.UTC); !got.IsZero() {
		t.Errorf("Next = %s, want none", got)
	}
	if got := s.Prev(utc("2026-01-01T00:00:00Z"), time.UTC); !got.IsZero() {
		t.Errorf("Prev = %s, want none", got)
	}
	// A leap day comes due, years apart.
	sameTimes(t, next(t, "0 0 29 2 *", time.UTC, utc("2026-01-01T00:00:00Z"), 1), "2028-02-29T00:00:00Z")
}

func TestDescribeSaysThePresetsInWords(t *testing.T) {
	cases := map[string]string{
		"0 10 * * *":    "Every day by 10:00",
		"30 8 * * 1-5":  "Every weekday by 08:30",
		"0 17 * * 5":    "Every Friday by 17:00",
		"0 9 * * 0":     "Every Sunday by 09:00",
		"0 9 * * 7":     "Every Sunday by 09:00",
		"15 * * * *":    "Every hour, at 15 past",
		"0 */2 * * *":   "Every 2 hours",
		"0 9 1 * *":     "",
		"*/15 * * * *":  "",
		"0 9 * * 1,3,5": "",
	}
	for expr, want := range cases {
		if got := mustParse(t, expr).Describe(); got != want {
			t.Errorf("Describe(%q) = %q, want %q", expr, got, want)
		}
	}
}
