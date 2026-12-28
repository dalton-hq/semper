package duty

import (
	"strings"
	"testing"
	"time"
)

var from = utc("2026-11-13T09:00:00Z")

func good() Spec {
	return Spec{ID: "blog-daily", Name: "Daily post drafted", Schedule: "0 10 * * *", TimeZone: "Asia/Jerusalem",
		Grace: 15 * time.Minute, Lookback: 12 * time.Hour, Expect: ExpectReceiptOK}
}

func TestCheckTakesAGoodDuty(t *testing.T) {
	if err := good().Check(from); err != nil {
		t.Fatal(err)
	}
	s := good()
	s.Grace, s.Expect, s.TimeZone = 0, ExpectAnyActivity, "UTC"
	if err := s.Check(from); err != nil {
		t.Errorf("grace 0, any activity, UTC: %v", err)
	}
}

func TestCheckRefusesWhatCannotWorkInOneSentence(t *testing.T) {
	cases := []struct {
		name string
		edit func(*Spec)
		want string
	}{
		{"no id", func(s *Spec) { s.ID = "" }, "id"},
		{"upper case id", func(s *Spec) { s.ID = "Blog" }, "id"},
		{"spaces in the id", func(s *Spec) { s.ID = "blog daily" }, "id"},
		{"long id", func(s *Spec) { s.ID = strings.Repeat("a", 49) }, "id"},
		{"null id", func(s *Spec) { s.ID = "null" }, `"null"`},
		{"no name", func(s *Spec) { s.Name = "  " }, "name"},
		{"long name", func(s *Spec) { s.Name = strings.Repeat("a", 81) }, "name"},
		{"bad cron", func(s *Spec) { s.Schedule = "0 25 * * *" }, "hour"},
		{"never due", func(s *Spec) { s.Schedule = "0 0 30 2 *" }, "never comes due"},
		{"too often", func(s *Spec) { s.Schedule = "*/5 * * * *" }, "15 minutes"},
		{"no zone", func(s *Spec) { s.TimeZone = "" }, "time zone"},
		{"unknown zone", func(s *Spec) { s.TimeZone = "Mars/Base" }, "time zone"},
		{"local zone", func(s *Spec) { s.TimeZone = "Local" }, "time zone"},
		{"negative grace", func(s *Spec) { s.Grace = -time.Minute }, "Grace"},
		{"long grace", func(s *Spec) { s.Grace = 25 * time.Hour }, "Grace"},
		{"grace past the next due time", func(s *Spec) { s.Schedule, s.Grace = "0 * * * *", time.Hour }, "between due times"},
		{"no lookback", func(s *Spec) { s.Lookback = 0 }, "Lookback"},
		{"long lookback", func(s *Spec) { s.Lookback = 8 * 24 * time.Hour }, "Lookback"},
		{"no expect", func(s *Spec) { s.Expect = "" }, "counts"},
	}
	for _, c := range cases {
		s := good()
		c.edit(&s)
		err := s.Check(from)
		if err == nil {
			t.Errorf("%s: took it", c.name)
			continue
		}
		if _, ok := err.(Problem); !ok {
			t.Errorf("%s: %T, want a Problem", c.name, err)
		}
		msg := err.Error()
		if !strings.Contains(msg, c.want) {
			t.Errorf("%s: %q, want it to mention %q", c.name, msg, c.want)
		}
		if !strings.HasSuffix(msg, ".") || strings.Contains(msg, ". ") {
			t.Errorf("%s: %q, want one sentence", c.name, msg)
		}
	}
}

func TestCheckIDMatchesTheReceiptSlug(t *testing.T) {
	for _, id := range []string{"a", "blog-daily", "inbox-sweep", "x1", strings.Repeat("z", 48), "-odd-"} {
		if err := CheckID(id); err != nil {
			t.Errorf("CheckID(%q): %v", id, err)
		}
	}
}

func TestSlugMakesAnIDFromAName(t *testing.T) {
	cases := map[string]string{
		"Daily post drafted":      "daily-post-drafted",
		"  Team notes in Slack! ": "team-notes-in-slack",
		"Café 9:00 check":         "caf-9-00-check",
		"null":                    "null-deadline",
		"!!!":                     "",
		strings.Repeat("ab ", 30): strings.TrimSuffix(strings.Repeat("ab-", 16), "-"),
	}
	for name, want := range cases {
		if got := Slug(name); got != want {
			t.Errorf("Slug(%q) = %q, want %q", name, got, want)
		}
		if got := Slug(name); got != "" {
			if err := CheckID(got); err != nil {
				t.Errorf("Slug(%q) = %q is not a valid id: %v", name, got, err)
			}
		}
	}
}

func TestNextDueListsTheNextFive(t *testing.T) {
	loc := zone(t, "America/New_York")
	s := mustParse(t, "0 9 * * *")
	got := NextDue(s, loc, utc("2026-03-06T12:00:00Z"), 5)
	sameTimes(t, got, "2026-03-06T14:00:00Z", "2026-03-07T14:00:00Z", "2026-03-08T13:00:00Z", "2026-03-09T13:00:00Z", "2026-03-10T13:00:00Z")
	if got := NextDue(mustParse(t, "0 0 30 2 *"), loc, from, 5); len(got) != 0 {
		t.Errorf("never due: %v", got)
	}
}

func TestAWindowStartsAtTheLookbackOrThePreviousDueTime(t *testing.T) {
	jer := zone(t, "Asia/Jerusalem")
	// Daily at 10:00, lookback 12 h, grace 15 min: (22:00 the day before, 10:15].
	daily := mustParse(t, "0 10 * * *")
	w := WindowOf(daily, jer, utc("2026-11-13T08:00:00Z"), 15*time.Minute, 12*time.Hour)
	if !w.Start.Equal(utc("2026-11-12T20:00:00Z")) || !w.End.Equal(utc("2026-11-13T08:15:00Z")) {
		t.Errorf("daily window = %s to %s", w.Start, w.End)
	}
	// Hourly with the same lookback: it starts at the previous due time.
	hourly := mustParse(t, "0 * * * *")
	w = WindowOf(hourly, jer, utc("2026-11-13T08:00:00Z"), 15*time.Minute, 12*time.Hour)
	if !w.Start.Equal(utc("2026-11-13T07:00:00Z")) || !w.End.Equal(utc("2026-11-13T08:15:00Z")) {
		t.Errorf("hourly window = %s to %s", w.Start, w.End)
	}
	if !w.Holds(utc("2026-11-13T08:15:00Z")) || w.Holds(utc("2026-11-13T07:00:00Z")) || !w.Holds(utc("2026-11-13T07:00:01Z")) {
		t.Error("a window holds (start, end]")
	}
}

func TestDueTimesHoldingATimeAreEarliestFirst(t *testing.T) {
	hourly := mustParse(t, "0 * * * *")
	// 08:05 is in 08:00's grace and in 09:00's lookback.
	got := Holding(hourly, time.UTC, utc("2026-11-13T08:05:00Z"), 15*time.Minute, 12*time.Hour)
	sameTimes(t, got, "2026-11-13T08:00:00Z", "2026-11-13T09:00:00Z")
	// 08:20 is past 08:00's grace: only 09:00.
	got = Holding(hourly, time.UTC, utc("2026-11-13T08:20:00Z"), 15*time.Minute, 12*time.Hour)
	sameTimes(t, got, "2026-11-13T09:00:00Z")
	// Daily at 10:00 with a 2 h lookback: 07:00 is in no window.
	if got := Holding(mustParse(t, "0 10 * * *"), time.UTC, utc("2026-11-13T07:00:00Z"), 15*time.Minute, 2*time.Hour); len(got) != 0 {
		t.Errorf("07:00 is in %v", got)
	}
}

func TestPreviewShowsTheNextTimesOrWhy(t *testing.T) {
	due, desc, err := Preview("0 17 * * fri", "Europe/London", from, 5)
	if err != nil || desc != "Every Friday by 17:00" || len(due) != 5 || !due[0].Equal(utc("2026-11-13T17:00:00Z")) {
		t.Errorf("Preview = %v, %q, %v", due, desc, err)
	}
	for _, c := range [][2]string{{"0 25 * * *", "UTC"}, {"0 9 * * *", "Nowhere/Land"}, {"0 0 30 2 *", "UTC"}, {"*/10 * * * *", "UTC"}} {
		if due, _, err := Preview(c[0], c[1], from, 5); err == nil || len(due) != 0 {
			t.Errorf("Preview(%q, %q) = %v, %v; want why not", c[0], c[1], due, err)
		}
	}
}
