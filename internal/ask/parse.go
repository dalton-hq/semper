// Package ask answers questions about what agents did and what needs you
// from Semper's own data ("Ask Semper"). It
// never sends anything to an agent and has no model: Parse reads the
// question with plain rules, and Answer lists rows taken from runs, asks,
// deadlines and artifacts, so nothing is made up. Both are pure: the clock,
// the time zone and the data come in as arguments.
package ask

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Kind is what a question asks about.
type Kind string

const (
	NeedsYou  Kind = "needs_you" // "what needs me?"
	Since     Kind = "since"     // "what did everyone do overnight?"
	Stuck     Kind = "stuck"     // "who is stuck?"
	Working   Kind = "working"   // "who is working now?"
	Agent     Kind = "agent"     // "what did blog do today?"
	Group     Kind = "group"     // "how is Launch team?"
	Deadlines Kind = "deadlines" // "which agents missed a deadline this week?"
	Made      Kind = "made"      // "what did agents ship today?"
	Find      Kind = "find"      // "anything about the pricing page?"
	Unknown   Kind = "unknown"
)

// Named is an agent (by bot key) or a saved group (by id) with its name, to
// find in a question.
type Named struct{ Key, Name string }

// Context is what Parse needs besides the text.
type Context struct {
	Now       time.Time
	Loc       *time.Location // the person's time zone; nil is UTC
	LastVisit time.Time      // "overnight" and "since I left"; zero is 12 h before Now
	Agents    []Named
	Groups    []Named
	// About is the agent the question is about when it names none: /ask in
	// that agent's thread (DECISIONS 211). Empty asks about everyone.
	About string
}

// Query is a question as Semper understood it.
type Query struct {
	Kind  Kind
	Text  string
	Start time.Time // zero: about now, no window
	End   time.Time
	// Window says the window in words, so a wrong guess shows: "Since you
	// last looked (23:10 yesterday)", "Today", "Last 3 hours".
	Window string
	Agents []string // bot keys the question names
	Group  string   // the saved group it names
	Words  []string // what to look for (find, deadlines, unknown)
}

const (
	defaultVisit = 12 * time.Hour
	defaultDays  = 7
	maxDays      = 30
)

var (
	reNeeds     = regexp.MustCompile(`\b(needs? (me|my|you)|need me|for me|waiting (on|for) me|my attention|what do i need)\b`)
	reDeadlines = regexp.MustCompile(`\b(deadlines?|late|on time|miss(ed|es)?|overdue|go out|went out|due)\b`)
	reStuck     = regexp.MustCompile(`\b(stuck|blocked|failing|failed|fails?|broken|errors?|problems?|issues? with|wrong)\b`)
	reWorking   = regexp.MustCompile(`\b(working|busy|running|doing now|right now|at work|active now)\b`)
	reMade      = regexp.MustCompile(`\b(ship(ped|s)?|made|built|created|published|posted|opened|prs?|pull requests?|links?|artifacts?|docs?|documents?)\b`)
	reFind      = regexp.MustCompile(`^(anything|something|any news|news)\b.*\babout\b|^(find|search( for)?|look for|look up)\b|\bmentions? of\b`)
	reSince     = regexp.MustCompile(`\b(what (did|has|have|was)|what happened|happened|did everyone|catch me up|recap|summary|summari[sz]e|update me|overnight|what.s new|how is|how are|how was|how did)\b`)

	reVisit    = regexp.MustCompile(`\b(overnight|since i left|since i last looked|since last time|while i was away|since my last visit)\b`)
	reHours    = regexp.MustCompile(`\b(last|past) (?:(\d+|an?|one|two|three|four|five|six|twelve) ?)?(hours?|hrs?)\b`)
	reDays     = regexp.MustCompile(`\b(last|past) (\d+|an?|one|two|three|four|five|six|seven) ?(days?|d)\b`)
	reToday    = regexp.MustCompile(`\b(today|this morning|tonight)\b`)
	reYest     = regexp.MustCompile(`\b(yesterday|last night)\b`)
	reThisWeek = regexp.MustCompile(`\bthis week\b`)
	reLastWeek = regexp.MustCompile(`\blast week\b`)
	reSinceDay = regexp.MustCompile(`\bsince (monday|tuesday|wednesday|thursday|friday|saturday|sunday)\b`)
	reWord     = regexp.MustCompile(`[\p{L}\p{N}][\p{L}\p{N}'_-]*`)
)

var numbers = map[string]int{"a": 1, "an": 1, "one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7, "twelve": 12}

// stop are words that say how a question is asked, not what it is about.
var stop = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`a an the and or of on in at to for from with about by is are was were be been being
		do does did done doing have has had what whats what's who which when where why how any anything something anyone
		everyone everybody all agents agent my me i you your it its it's this that these those there their them they
		find search look up mentions mention news show give please can could would will just still now
		today yesterday tonight morning week last past since hours hour days day overnight left
		deadline deadlines late missed miss misses due overdue go went out time
		so get got some much many`) {
		stop[w] = true
	}
}

// Parse reads a question with plain rules: the kind from its words, the
// window from its time words, and the agents and group it names.
func Parse(text string, c Context) Query {
	if c.Loc == nil {
		c.Loc = time.UTC
	}
	now := c.Now.In(c.Loc)
	raw := strings.TrimSpace(text)
	if l := strings.ToLower(raw); strings.HasPrefix(l, "/ask") {
		raw = strings.TrimSpace(raw[len("/ask"):])
	}
	t := strings.ToLower(raw)
	q := Query{Kind: Unknown, Text: raw}
	if t == "" {
		return q
	}
	q.Agents = named(t, c.Agents)
	if g := named(t, c.Groups); len(g) > 0 {
		q.Group = g[0]
	}
	if len(q.Agents) == 0 && q.Group == "" && c.About != "" {
		q.Agents = []string{c.About}
	}
	start, words, hasWindow := window(t, now, c)

	switch {
	case reNeeds.MatchString(t):
		q.Kind = NeedsYou
	case reDeadlines.MatchString(t):
		q.Kind = Deadlines
	case reStuck.MatchString(t):
		q.Kind = Stuck
	case reWorking.MatchString(t) && !hasWindow:
		q.Kind = Working
	case reMade.MatchString(t):
		q.Kind = Made
	case reFind.MatchString(t):
		q.Kind = Find
	case q.Group != "":
		q.Kind = Group
	case len(q.Agents) > 0:
		q.Kind = Agent
	case reSince.MatchString(t) || hasWindow:
		q.Kind = Since
	}
	if q.Kind == Since && q.Group != "" {
		q.Kind = Group
	} else if q.Kind == Since && len(q.Agents) > 0 {
		q.Kind = Agent
	}

	switch q.Kind {
	case Since, Agent, Group, Made:
		if !hasWindow {
			start, words = visit(now, c)
		}
	case Deadlines, Find:
		if !hasWindow {
			start, words = now.Add(-defaultDays*24*time.Hour), fmt.Sprintf("Last %d days", defaultDays)
		}
	default:
		start, words = time.Time{}, ""
	}
	if !start.IsZero() {
		q.Start, q.End, q.Window = start, now, words
		if words == "Yesterday" {
			q.End = midnight(now)
		} else if words == "Last week" {
			q.End = weekStart(now)
		}
	}
	if q.Kind == Find || q.Kind == Deadlines || q.Kind == Unknown {
		q.Words = keywords(t, c)
	}
	return q
}

// named returns the keys of the names the text holds as whole words, in
// the order they are listed.
func named(t string, list []Named) []string {
	var out []string
	for _, n := range list {
		name := strings.ToLower(strings.TrimSpace(n.Name))
		if name == "" {
			continue
		}
		re, err := regexp.Compile(`(^|[^\p{L}\p{N}])` + regexp.QuoteMeta(name) + `($|[^\p{L}\p{N}])`)
		if err == nil && re.MatchString(t) {
			out = append(out, n.Key)
		}
	}
	return out
}

func visit(now time.Time, c Context) (time.Time, string) {
	from := c.LastVisit
	if from.IsZero() || !from.Before(c.Now) {
		from = c.Now.Add(-defaultVisit)
	}
	from = from.In(now.Location())
	return from, "Since you last looked (" + DayClock(from, now) + ")"
}

// window finds the time words: the start of the window and its words.
func window(t string, now time.Time, c Context) (time.Time, string, bool) {
	clamp := func(d time.Duration) time.Duration {
		if d > maxDays*24*time.Hour {
			return maxDays * 24 * time.Hour
		}
		return d
	}
	switch {
	case reVisit.MatchString(t):
		s, w := visit(now, c)
		return s, w, true
	case reHours.MatchString(t):
		n := count(reHours.FindStringSubmatch(t)[2])
		if n == 1 {
			return now.Add(-time.Hour), "Last hour", true
		}
		d := clamp(time.Duration(n) * time.Hour)
		return now.Add(-d), fmt.Sprintf("Last %d hours", int(d.Hours())), true
	case reDays.MatchString(t):
		n := count(reDays.FindStringSubmatch(t)[2])
		if n > maxDays {
			n = maxDays
		}
		if n == 1 {
			return now.Add(-24 * time.Hour), "Last day", true
		}
		return now.Add(-time.Duration(n) * 24 * time.Hour), fmt.Sprintf("Last %d days", n), true
	case reSinceDay.MatchString(t):
		day := reSinceDay.FindStringSubmatch(t)[1]
		return since(now, day), "Since " + strings.ToUpper(day[:1]) + day[1:], true
	case reYest.MatchString(t):
		return midnight(now).AddDate(0, 0, -1), "Yesterday", true
	case reToday.MatchString(t):
		return midnight(now), "Today", true
	case reThisWeek.MatchString(t):
		return weekStart(now), "This week", true
	case reLastWeek.MatchString(t):
		return weekStart(now).AddDate(0, 0, -7), "Last week", true
	}
	return time.Time{}, "", false
}

func count(s string) int {
	if s == "" {
		return 1
	}
	if n, ok := numbers[s]; ok {
		return n
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 1
	}
	return n
}

func midnight(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// weekStart is Monday 00:00 of t's week.
func weekStart(t time.Time) time.Time {
	back := (int(t.Weekday()) + 6) % 7
	return midnight(t).AddDate(0, 0, -back)
}

var weekdays = map[string]time.Weekday{"sunday": time.Sunday, "monday": time.Monday, "tuesday": time.Tuesday,
	"wednesday": time.Wednesday, "thursday": time.Thursday, "friday": time.Friday, "saturday": time.Saturday}

// since is 00:00 of the most recent day with that name, today included.
func since(now time.Time, day string) time.Time {
	back := (int(now.Weekday()) - int(weekdays[day]) + 7) % 7
	return midnight(now).AddDate(0, 0, -back)
}

// keywords are the words a question is about: not how it is asked, and not
// the agents and groups it names.
func keywords(t string, c Context) []string {
	names := map[string]bool{}
	for _, n := range append(append([]Named{}, c.Agents...), c.Groups...) {
		for _, w := range strings.Fields(strings.ToLower(n.Name)) {
			names[w] = true
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, w := range reWord.FindAllString(t, -1) {
		w = strings.Trim(w, "'-_")
		if w == "" || stop[w] || names[w] || seen[w] || strings.HasPrefix(w, "/") {
			continue
		}
		seen[w] = true
		out = append(out, w)
	}
	return out
}

// DayClock is a time as the person reads it in their zone: "09:05 today",
// "23:10 yesterday", "Mon 09:05" within the week, else "3 Nov 09:05".
func DayClock(t, now time.Time) string {
	t = t.In(now.Location())
	clock := t.Format("15:04")
	d := midnight(now).Sub(midnight(t))
	switch {
	case d <= 0 && t.YearDay() == now.YearDay() && t.Year() == now.Year():
		return clock + " today"
	case d > 0 && d <= 26*time.Hour && midnight(t).Equal(midnight(now).AddDate(0, 0, -1)):
		return clock + " yesterday"
	case d > 0 && d < 6*24*time.Hour:
		return t.Format("Mon") + " " + clock
	}
	return t.Format("2 Jan") + " " + clock
}
