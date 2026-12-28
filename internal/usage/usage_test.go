package usage

import (
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestMeterCountsPerToolAndCall(t *testing.T) {
	now := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	m := NewMeter(func() time.Time { return now })
	m.Count("hermes", "GET /api/jobs")
	now = now.Add(15 * time.Second)
	m.Count("hermes", "GET /api/jobs")
	m.Count("hermes", "GET /v1/models")

	got := m.Snapshot()
	want := []Count{
		{Tool: "hermes", Key: "GET /api/jobs", N: 2, Last: now},
		{Tool: "hermes", Key: "GET /v1/models", N: 1, Last: now},
	}
	if len(got) != len(want) {
		t.Fatalf("Snapshot() = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("Snapshot()[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
	if s := m.Started(); !s.Equal(now.Add(-15 * time.Second)) {
		t.Errorf("Started() = %v, want the time the meter was made", s)
	}
}

func TestMeterLastMinute(t *testing.T) {
	now := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	m := NewMeter(func() time.Time { return now })
	for i := 0; i < 3; i++ {
		m.Count("hermes", "GET /api/jobs")
	}
	now = now.Add(30 * time.Second)
	m.Count("hermes", "GET /api/sessions")
	m.Count("claude", "GET /v1/agents")
	if n := m.LastMinute("hermes"); n != 4 {
		t.Errorf("LastMinute(hermes) = %d, want 4", n)
	}
	now = now.Add(31 * time.Second) // the first three are now over a minute old
	if n := m.LastMinute("hermes"); n != 1 {
		t.Errorf("LastMinute(hermes) after a minute = %d, want 1", n)
	}
	now = now.Add(10 * time.Minute)
	if n := m.LastMinute("hermes"); n != 0 {
		t.Errorf("LastMinute(hermes) much later = %d, want 0", n)
	}
	if n := m.LastMinute("nobody"); n != 0 {
		t.Errorf("LastMinute(nobody) = %d, want 0", n)
	}
}

func TestMeterIsSafeForManyGoroutines(t *testing.T) {
	m := NewMeter(time.Now)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				m.Count("hermes", "GET /api/jobs")
				_ = m.Snapshot()
				_ = m.LastMinute("hermes")
			}
		}()
	}
	wg.Wait()
	if got := m.Snapshot()[0].N; got != 1000 {
		t.Errorf("count = %d, want 1000", got)
	}
}

func TestMeterKeepsAtMostMaxKeys(t *testing.T) {
	m := NewMeter(time.Now)
	for i := 0; i < MaxKeys+50; i++ {
		m.Count("hermes", "GET /x/"+strconv.Itoa(i))
	}
	snap := m.Snapshot()
	if len(snap) != MaxKeys+1 {
		t.Fatalf("kept %d keys, want %d and one for the rest", len(snap), MaxKeys+1)
	}
	var rest int64
	for _, c := range snap {
		if c.Key == OtherKey {
			rest = c.N
		}
	}
	if rest != 50 {
		t.Errorf("the rest = %d, want 50", rest)
	}
}

func TestCounterUsesItsToolAndRoutes(t *testing.T) {
	m := NewMeter(time.Now)
	c := Counter{Meter: m, Tool: "claude", Routes: []string{"GET /v1/sessions/{id}/events", "GET /v1/sessions", "POST /v1/sessions"}}
	c.Route("GET", "/v1/sessions/sesn_01abc/events")
	c.Route("GET", "/v1/sessions")
	c.Route("POST", "/v1/sessions/")
	c.Call("anything")
	keys := map[string]int64{}
	for _, n := range m.Snapshot() {
		if n.Tool != "claude" {
			t.Errorf("counted under %q, want claude", n.Tool)
		}
		keys[n.Key] = n.N
	}
	for _, k := range []string{"GET /v1/sessions/{id}/events", "GET /v1/sessions", "POST /v1/sessions", "anything"} {
		if keys[k] != 1 {
			t.Errorf("count of %q = %d, want 1 (all: %v)", k, keys[k], keys)
		}
	}
}

func TestZeroCounterCountsIntoDefaultAsUnnamed(t *testing.T) {
	before := countOf(Default, Unnamed, "GET /v1/zero-counter-test")
	var c Counter
	c.Route("GET", "/v1/zero-counter-test")
	if got := countOf(Default, Unnamed, "GET /v1/zero-counter-test"); got != before+1 {
		t.Errorf("a client built without a counter counted %d, want %d under %q: a call is never hidden", got, before+1, Unnamed)
	}
}

func countOf(m *Meter, tool, key string) int64 {
	for _, c := range m.Snapshot() {
		if c.Tool == tool && c.Key == key {
			return c.N
		}
	}
	return 0
}

func TestRouteKey(t *testing.T) {
	routes := []string{
		"GET /v1/runs/{id}",
		"GET /v1/runs/{id}/events",
		"POST /v1/runs/{id}/{answer}",
		"GET /api/sessions",
		"GET /api/sessions/{id}/messages",
		"POST /v1/claude_code/routines/{id}/fire",
	}
	tests := []struct {
		method, path, want string
	}{
		{"GET", "/v1/runs/run_1", "GET /v1/runs/{id}"},
		{"GET", "/v1/runs/run_1/events", "GET /v1/runs/{id}/events"},
		{"POST", "/v1/runs/run_1/approval", "POST /v1/runs/{id}/{answer}"},
		{"get", "/api/sessions", "GET /api/sessions"},
		{"GET", "/api/sessions/abc/messages", "GET /api/sessions/{id}/messages"},
		{"POST", "/v1/claude_code/routines/trig_01/fire", "POST /v1/claude_code/routines/{id}/fire"},
		{"GET", "/api/sessions?limit=1", "GET /api/sessions"},
		// Not declared: the path stays, ids in it shortened, so it shows and the list stays short.
		{"DELETE", "/v1/runs/run_1", "DELETE /v1/runs/{…}"},
		{"GET", "/api/jobs", "GET /api/jobs"},
		{"GET", "/v2/a1b2/c", "GET /v2/{…}/c"},
	}
	for _, tt := range tests {
		if got := RouteKey(tt.method, tt.path, routes); got != tt.want {
			t.Errorf("RouteKey(%s %s) = %q, want %q", tt.method, tt.path, got, tt.want)
		}
	}
}

func TestEveryWords(t *testing.T) {
	tests := []struct {
		d    time.Duration
		want string
	}{
		{2 * time.Second, "every 2 s"},
		{15 * time.Second, "every 15 s"},
		{time.Minute, "every minute"},
		{5 * time.Minute, "every 5 min"},
		{90 * time.Second, "every 90 s"},
		{time.Hour, "every hour"},
		{24 * time.Hour, "once a day"},
		{10 * time.Minute, "every 10 min"},
	}
	for _, tt := range tests {
		if got := Every(tt.d); got != tt.want {
			t.Errorf("Every(%v) = %q, want %q", tt.d, got, tt.want)
		}
	}
	if got := Duration(30 * time.Second); got != "30 s" {
		t.Errorf("Duration(30s) = %q", got)
	}
}

func TestToolKeysAreDeclaredOnce(t *testing.T) {
	tool := Tool{ID: "x", Reads: []Call{{Key: "a"}, {Key: "b"}}, Writes: []Call{{Key: "c"}}}
	if err := tool.Check(); err != nil {
		t.Errorf("Check() = %v, want nil", err)
	}
	tool.Writes = append(tool.Writes, Call{Key: "a"})
	if err := tool.Check(); err == nil {
		t.Error("Check() passed a key declared twice")
	}
	if err := (Tool{ID: "x", Reads: []Call{{Key: ""}}}).Check(); err == nil {
		t.Error("Check() passed a call with no key")
	}
	if err := (Tool{}).Check(); err == nil {
		t.Error("Check() passed a tool with no id")
	}
}

func TestKeysListsEveryDeclaredCall(t *testing.T) {
	tool := Tool{ID: "x", Reads: []Call{{Key: "a"}}, Writes: []Call{{Key: "b"}, {Key: "c", Uncounted: true}}}
	got := tool.Keys()
	if len(got) != 3 || !got["a"] || !got["b"] || !got["c"] {
		t.Errorf("Keys() = %v", got)
	}
}

// TestWhereNamesWhatThisSemperUses: the declarations name the defaults; a
// Semper with another home, keychain service, Claude folder or hooks port
// is named as it is (DECISIONS 234, 272). The zero Where keeps them.
func TestWhereNamesWhatThisSemperUses(t *testing.T) {
	lab := Where{Home: "~/.semper-lab", Keychain: "semper@/Users/me/.semper-lab", ClaudeDir: "~/.semper-lab/claude", HooksPort: 17727}
	for _, tt := range []struct {
		in, path, service, address string
	}{
		{in: "~/.semper", path: "~/.semper-lab"},
		{in: "~/.semper/semper.db", path: "~/.semper-lab/semper.db"},
		{in: "~/.semperx/semper.db", path: "~/.semperx/semper.db"}, // another folder: kept
		{in: "~/.claude", path: "~/.semper-lab/claude"},
		{in: "~/.claude/projects/*/*.jsonl", path: "~/.semper-lab/claude/projects/*/*.jsonl"},
		{in: "GET /v1/models", path: "GET /v1/models"},
		{in: "semper", service: "semper@/Users/me/.semper-lab"},
		{in: "Another App Keys", service: "Another App Keys"}, // another app's: kept
		{in: "127.0.0.1:7727/hooks/<hook id>", address: "127.0.0.1:17727/hooks/<hook id>"},
		{in: "~/.semper/semper.sock", address: "~/.semper-lab/semper.sock"},
		{in: "127.0.0.1:7724", address: "127.0.0.1:7724"},
	} {
		switch {
		case tt.path != "":
			if got := lab.Path(tt.in); got != tt.path {
				t.Errorf("Path(%q) = %q, want %q", tt.in, got, tt.path)
			}
		case tt.service != "":
			if got := lab.Service(tt.in); got != tt.service {
				t.Errorf("Service(%q) = %q, want %q", tt.in, got, tt.service)
			}
		default:
			if got := lab.Address(tt.in); got != tt.address {
				t.Errorf("Address(%q) = %q, want %q", tt.in, got, tt.address)
			}
		}
		var none Where
		if none.Path(tt.in) != tt.in || none.Service(tt.in) != tt.in || none.Address(tt.in) != tt.in {
			t.Errorf("the zero Where changed %q", tt.in)
		}
	}
}

// TestWhereNamesTheDemosThrowawayDatabase: the mock demo keeps its database,
// and the attachments beside it, in a folder of its own, not in the home
// (DECISIONS 272).
func TestWhereNamesTheDemosThrowawayDatabase(t *testing.T) {
	demo := Where{Home: "/srv/semper", Data: "/tmp/semper-demo1"}
	for in, want := range map[string]string{
		"~/.semper/semper.db":       "/tmp/semper-demo1/semper.db",
		"~/.semper/attachments":     "/tmp/semper-demo1/attachments",
		"~/.semper/attachments/a/b": "/tmp/semper-demo1/attachments/a/b",
		"~/.semper/config.toml":     "/srv/semper/config.toml",
		"~/.semper":                 "/srv/semper",
	} {
		if got := demo.Path(in); got != want {
			t.Errorf("Path(%q) = %q, want %q", in, got, want)
		}
	}
	// Its hooks door opens on a free port: Usage names none it does not know.
	free := Where{HooksPort: -1}
	if got := free.Address("127.0.0.1:7727/hooks/<hook id>"); got != "127.0.0.1:<a free port>/hooks/<hook id>" {
		t.Errorf("Address = %q, want a free port", got)
	}
}
