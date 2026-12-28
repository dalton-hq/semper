package ask

import (
	"strings"
	"testing"
	"time"
)

var (
	jerusalem, _ = time.LoadLocation("Asia/Jerusalem")
	newYork, _   = time.LoadLocation("America/New_York")
	// A Wednesday morning; the person last looked at 23:10 the night before.
	now       = time.Date(2026, 11, 18, 9, 5, 0, 0, jerusalem)
	lastVisit = time.Date(2026, 11, 17, 23, 10, 0, 0, jerusalem)
)

func demoContext() Context {
	return Context{
		Now: now, Loc: jerusalem, LastVisit: lastVisit,
		Agents: []Named{{"claude:blog", "blog"}, {"claude:muninn", "muninn"}, {"claude:triage", "triage"},
			{"claude:standup", "standup"}, {"hermes:builder", "Builder"}},
		Groups: []Named{{"grp_launch", "Launch team"}},
	}
}

func at(y int, m time.Month, d, h, min int, loc *time.Location) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, loc)
}

func TestParseReadsTheKindAndTheWindow(t *testing.T) {
	midnight := at(2026, 11, 18, 0, 0, jerusalem)
	for _, tt := range []struct {
		text       string
		kind       Kind
		start, end time.Time // zero start: no window
		window     string
		agents     []string
		group      string
		words      []string
	}{
		{text: "what needs me?", kind: NeedsYou},
		{text: "Anything for me?", kind: NeedsYou},
		{text: "what's waiting for me", kind: NeedsYou},
		{text: "what did everyone do overnight?", kind: Since, start: lastVisit, end: now, window: "Since you last looked (23:10 yesterday)"},
		{text: "what happened since I left", kind: Since, start: lastVisit, end: now, window: "Since you last looked (23:10 yesterday)"},
		{text: "what happened today?", kind: Since, start: midnight, end: now, window: "Today"},
		{text: "catch me up", kind: Since, start: lastVisit, end: now, window: "Since you last looked (23:10 yesterday)"},
		{text: "what did blog do today", kind: Agent, start: midnight, end: now, window: "Today", agents: []string{"claude:blog"}},
		{text: "What did Blog do yesterday?", kind: Agent, start: at(2026, 11, 17, 0, 0, jerusalem), end: midnight, window: "Yesterday", agents: []string{"claude:blog"}},
		{text: "what did muninn do this week", kind: Agent, start: at(2026, 11, 16, 0, 0, jerusalem), end: now, window: "This week", agents: []string{"claude:muninn"}},
		{text: "what did builder do last week", kind: Agent, start: at(2026, 11, 9, 0, 0, jerusalem), end: at(2026, 11, 16, 0, 0, jerusalem), window: "Last week", agents: []string{"hermes:builder"}},
		{text: "what happened since Monday?", kind: Since, start: at(2026, 11, 16, 0, 0, jerusalem), end: now, window: "Since Monday"},
		{text: "anything since wednesday", kind: Since, start: midnight, end: now, window: "Since Wednesday"},
		{text: "what happened in the last 3 hours", kind: Since, start: now.Add(-3 * time.Hour), end: now, window: "Last 3 hours"},
		{text: "what happened in the past hour", kind: Since, start: now.Add(-time.Hour), end: now, window: "Last hour"},
		{text: "what happened in the past 2 days", kind: Since, start: now.Add(-48 * time.Hour), end: now, window: "Last 2 days"},
		{text: "who is stuck?", kind: Stuck},
		{text: "anyone blocked?", kind: Stuck},
		{text: "is triage stuck?", kind: Stuck, agents: []string{"claude:triage"}},
		{text: "who is working now?", kind: Working},
		{text: "how is Launch team?", kind: Group, start: lastVisit, end: now, window: "Since you last looked (23:10 yesterday)", group: "grp_launch"},
		{text: "what did the launch team do this week", kind: Group, start: at(2026, 11, 16, 0, 0, jerusalem), end: now, window: "This week", group: "grp_launch"},
		{text: "which agents missed a deadline this week", kind: Deadlines, start: at(2026, 11, 16, 0, 0, jerusalem), end: now, window: "This week"},
		{text: "did the digest go out?", kind: Deadlines, start: now.Add(-7 * 24 * time.Hour), end: now, window: "Last 7 days", words: []string{"digest"}},
		{text: "what was late?", kind: Deadlines, start: now.Add(-7 * 24 * time.Hour), end: now, window: "Last 7 days"},
		{text: "did standup miss its deadline today", kind: Deadlines, start: midnight, end: now, window: "Today", agents: []string{"claude:standup"}},
		{text: "what did agents ship today?", kind: Made, start: midnight, end: now, window: "Today"},
		{text: "any PRs?", kind: Made, start: lastVisit, end: now, window: "Since you last looked (23:10 yesterday)"},
		{text: "anything about the pricing page?", kind: Find, start: now.Add(-7 * 24 * time.Hour), end: now, window: "Last 7 days", words: []string{"pricing", "page"}},
		{text: "find OOMKilled", kind: Find, start: now.Add(-7 * 24 * time.Hour), end: now, window: "Last 7 days", words: []string{"oomkilled"}},
		{text: "/ask who is stuck", kind: Stuck},
		{text: "tell me a joke", kind: Unknown, words: []string{"tell", "joke"}},
		{text: "   ", kind: Unknown},
	} {
		t.Run(tt.text, func(t *testing.T) {
			q := Parse(tt.text, demoContext())
			if q.Kind != tt.kind {
				t.Fatalf("kind = %s, want %s", q.Kind, tt.kind)
			}
			if !q.Start.Equal(tt.start) || (!tt.start.IsZero() && !q.End.Equal(tt.end)) || q.Window != tt.window {
				t.Errorf("window = %v to %v %q, want %v to %v %q", q.Start, q.End, q.Window, tt.start, tt.end, tt.window)
			}
			if strings.Join(q.Agents, ",") != strings.Join(tt.agents, ",") || q.Group != tt.group {
				t.Errorf("agents %v group %q, want %v %q", q.Agents, q.Group, tt.agents, tt.group)
			}
			if strings.Join(q.Words, ",") != strings.Join(tt.words, ",") {
				t.Errorf("words = %v, want %v", q.Words, tt.words)
			}
		})
	}
}

func TestWindowsFollowTheTimeZoneAcrossDaylightSaving(t *testing.T) {
	// New York leaves daylight saving time on Sunday 1 Nov 2026 at 02:00.
	sunday := Context{Now: at(2026, 11, 1, 12, 0, newYork), Loc: newYork}
	q := Parse("what happened yesterday", sunday)
	if want := at(2026, 10, 31, 0, 0, newYork); !q.Start.Equal(want) || !q.End.Equal(at(2026, 11, 1, 0, 0, newYork)) {
		t.Errorf("yesterday = %v to %v", q.Start, q.End)
	}
	if q = Parse("what happened today", sunday); q.End.Sub(q.Start) != 13*time.Hour {
		t.Errorf("today on the change = %v, want 13 h since local midnight", q.End.Sub(q.Start))
	}
	wednesday := Context{Now: at(2026, 11, 4, 12, 0, newYork), Loc: newYork}
	if q = Parse("what happened this week", wednesday); !q.Start.Equal(at(2026, 11, 2, 0, 0, newYork)) {
		t.Errorf("this week starts %v, want Monday 00:00 in New York", q.Start)
	}
	// The same instant reads as another day in another zone.
	if q = Parse("what happened today", Context{Now: at(2026, 11, 4, 12, 0, newYork), Loc: jerusalem}); q.Start.In(jerusalem).Hour() != 0 || q.Start.In(jerusalem).Day() != 4 {
		t.Errorf("today in Jerusalem starts %v", q.Start.In(jerusalem))
	}
}

func TestWithoutALastVisitOvernightIsTwelveHours(t *testing.T) {
	c := demoContext()
	c.LastVisit = time.Time{}
	q := Parse("what happened overnight", c)
	if !q.Start.Equal(now.Add(-12*time.Hour)) || q.Window != "Since you last looked (21:05 yesterday)" {
		t.Errorf("window = %v %q", q.Start, q.Window)
	}
}

func TestAWindowNeverReachesPastThirtyDays(t *testing.T) {
	q := Parse("what happened in the last 90 days", demoContext())
	if !q.Start.Equal(now.Add(-30*24*time.Hour)) || q.Window != "Last 30 days" {
		t.Errorf("window = %v %q, want the last 30 days", q.Start, q.Window)
	}
}

// TestAboutOneAgent: /ask in an agent's thread (DECISIONS 211) is about that
// agent, unless the question names another agent or a group.
func TestAboutOneAgent(t *testing.T) {
	c := demoContext()
	c.About = "claude:blog"
	for _, tt := range []struct {
		text   string
		kind   Kind
		agents []string
		group  string
	}{
		{"what happened", Agent, []string{"claude:blog"}, ""},
		{"is it stuck", Stuck, []string{"claude:blog"}, ""},
		{"anything new", Agent, []string{"claude:blog"}, ""},
		{"what did triage do", Agent, []string{"claude:triage"}, ""},
		{"how is Launch team", Group, nil, "grp_launch"},
	} {
		q := Parse(tt.text, c)
		if q.Kind != tt.kind || strings.Join(q.Agents, ",") != strings.Join(tt.agents, ",") || q.Group != tt.group {
			t.Errorf("%q = %s %v %q, want %s %v %q", tt.text, q.Kind, q.Agents, q.Group, tt.kind, tt.agents, tt.group)
		}
	}
	if q := Parse("", c); q.Kind != Unknown {
		t.Errorf("empty = %s", q.Kind)
	}
}
