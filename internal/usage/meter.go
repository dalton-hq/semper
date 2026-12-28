// Package usage is how Semper says what it uses and talks to (DECISIONS 183):
// each integration declares its calls in its own package, beside the code that
// makes them (Tool), and each client counts every call it makes at its one
// choke point (Meter). Settings, Usage reads both through GetUsage.
//
// Nothing here is stored or goes through the reducer: the counts live in
// memory and start again when Semper does. A call no declaration names still
// counts, and the page shows it under "Not described yet".
//
// The package is a leaf: it imports only the standard library, so every
// client can count without pulling anything else in.
package usage

import (
	"cmp"
	"slices"
	"strings"
	"sync"
	"time"
)

// MaxKeys is how many calls one tool keeps counts for. Past it, new calls
// count under OtherKey, so a bug that makes a new key per call cannot grow the
// meter without end.
const MaxKeys = 200

// OtherKey counts a tool's calls past MaxKeys.
const OtherKey = "(other calls)"

// Unnamed is the tool a client counts under when it was built without a
// Counter: still counted, and shown as not described.
const Unnamed = "unnamed"

// Count is one call's tally since the meter started.
type Count struct {
	Tool, Key string
	N         int64
	Last      time.Time
}

type tally struct {
	n    int64
	last time.Time
}

// window is one tool's calls in the last minute, by second.
type window struct {
	sec [60]int64 // calls in the second whose Unix time modulo 60 is the index
	at  [60]int64 // the Unix second each slot holds
}

func (w *window) add(now time.Time) {
	s := now.Unix()
	i := s % 60
	if w.at[i] != s {
		w.at[i], w.sec[i] = s, 0
	}
	w.sec[i]++
}

func (w *window) total(now time.Time) int {
	s := now.Unix()
	var n int64
	for i := range w.sec {
		if s-w.at[i] < 60 && w.at[i] <= s {
			n += w.sec[i]
		}
	}
	return int(n)
}

// Meter counts calls per tool and call, in memory. It is safe for many
// goroutines.
type Meter struct {
	now   func() time.Time
	start time.Time

	mu     sync.Mutex
	calls  map[string]map[string]*tally
	minute map[string]*window
}

// NewMeter starts a meter now.
func NewMeter(now func() time.Time) *Meter {
	if now == nil {
		now = time.Now
	}
	return &Meter{now: now, start: now(), calls: map[string]map[string]*tally{}, minute: map[string]*window{}}
}

// Default is the meter every client counts into unless it was given another:
// one per process, so its counts are "since Semper started".
var Default = NewMeter(time.Now)

// Started is when the meter started.
func (m *Meter) Started() time.Time { return m.start }

// Count records one call of key by tool.
func (m *Meter) Count(tool, key string) {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	keys := m.calls[tool]
	if keys == nil {
		keys = map[string]*tally{}
		m.calls[tool] = keys
	}
	t := keys[key]
	if t == nil {
		if len(keys) >= MaxKeys {
			key = OtherKey
		}
		if t = keys[key]; t == nil {
			t = &tally{}
			keys[key] = t
		}
	}
	t.n++
	t.last = now
	w := m.minute[tool]
	if w == nil {
		w = &window{}
		m.minute[tool] = w
	}
	w.add(now)
}

// Snapshot returns every count, by tool and then by key.
func (m *Meter) Snapshot() []Count {
	m.mu.Lock()
	out := make([]Count, 0, len(m.calls)*4)
	for tool, keys := range m.calls {
		for key, t := range keys {
			out = append(out, Count{Tool: tool, Key: key, N: t.n, Last: t.last})
		}
	}
	m.mu.Unlock()
	slices.SortFunc(out, func(a, b Count) int {
		return cmp.Or(cmp.Compare(a.Tool, b.Tool), cmp.Compare(a.Key, b.Key))
	})
	return out
}

// LastMinute is how many calls tool made in the last 60 seconds.
func (m *Meter) LastMinute(tool string) int {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	if w := m.minute[tool]; w != nil {
		return w.total(now)
	}
	return 0
}

// Counter is how one client counts: the tool it is, the meter, and the routes
// its declaration names, so a call by route is counted under its declared
// pattern ("GET /v1/sessions/{id}/events"), never under an id. The zero
// Counter counts into Default as Unnamed: a client someone forgot to name
// still shows.
type Counter struct {
	Meter  *Meter
	Tool   string
	Routes []string
}

func (c Counter) meter() *Meter {
	if c.Meter == nil {
		return Default
	}
	return c.Meter
}

func (c Counter) tool() string {
	if c.Tool == "" {
		return Unnamed
	}
	return c.Tool
}

// Call counts one call by its method name.
func (c Counter) Call(key string) { c.meter().Count(c.tool(), key) }

// Route counts one HTTP call, matched to a declared route.
func (c Counter) Route(method, path string) { c.Call(RouteKey(method, path, c.Routes)) }

// RouteKey is the declared route an HTTP call matches ("GET /v1/runs/{id}"):
// the same method and the same segments, a {name} segment matching any one. A
// call that matches none keeps its path, with each segment that holds a digit
// shortened to "{…}", so it shows and one key per id cannot pile up. The query
// never counts.
func RouteKey(method, path string, routes []string) string {
	method = strings.ToUpper(method)
	path, _, _ = strings.Cut(path, "?")
	segs := split(path)
	for _, r := range routes {
		m, p, ok := strings.Cut(r, " ")
		if !ok || m != method {
			continue
		}
		if match(split(p), segs) {
			return r
		}
	}
	for i, s := range segs {
		if strings.ContainsAny(s, "0123456789") && !apiVersion(s) {
			segs[i] = "{…}"
		}
	}
	return method + " /" + strings.Join(segs, "/")
}

// apiVersion reports a path's version segment, such as "v1", which is no id.
func apiVersion(s string) bool {
	if len(s) < 2 || s[0] != 'v' {
		return false
	}
	return strings.Trim(s[1:], "0123456789") == ""
}

func split(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

func match(pattern, segs []string) bool {
	if len(pattern) != len(segs) {
		return false
	}
	for i, p := range pattern {
		if strings.HasPrefix(p, "{") && strings.HasSuffix(p, "}") {
			if segs[i] == "" {
				return false
			}
			continue
		}
		if p != segs[i] {
			return false
		}
	}
	return true
}
