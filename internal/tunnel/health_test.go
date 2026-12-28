package tunnel

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/usage"
)

// What cloudflared printed on a Mac on 2026-12-14: it lost the
// network at 20:00 while the lid was closed, and by 20:12 Cloudflare had
// deleted the quick tunnel. cloudflared then repeats the last two lines
// forever, and its /quicktunnel still names the dead address.
const (
	unreachableLog = "2026-12-14T20:00:04Z ERR Failed to dial a quic connection error=\"failed to dial to edge with quic: sendmsg: network is unreachable\" connIndex=0 event=0\n" +
		"2026-12-14T20:00:04Z INF Retrying connection in up to 2s connIndex=0 event=0\n"
	notFoundLog = "2026-12-14T20:12:31Z ERR Register tunnel error from server side error=\"Unauthorized: Tunnel not found\" connIndex=0 event=0 ip=198.41.192.27\n" +
		"2026-12-14T20:12:31Z INF Retrying connection in up to 32s connIndex=0 event=0 ip=198.41.192.27\n"
)

// Cloudflare deleted the tunnel only when cloudflared's log says "Tunnel
// not found": never for a lost network, a retry, or Cloudflare's 429.
func TestTunnelGoneReadsCloudflaredsLog(t *testing.T) {
	for _, tc := range []struct {
		name, log string
		want      bool
	}{
		{"the lines as seen", "ERR Register tunnel error from server side error=\"Unauthorized: Tunnel not found\" connIndex=0 ...\nINF Retrying connection in up to 32s ...\n", true},
		{"with time stamps", notFoundLog, true},
		{"after a lost network", unreachableLog + notFoundLog + notFoundLog, true},
		{"the network is unreachable", unreachableLog, false},
		{"a retry alone", "2026-12-14T20:12:31Z INF Retrying connection in up to 32s connIndex=0 event=0 ip=198.41.192.27\n", false},
		{"connected", "2026-12-14T19:00:01Z INF Registered tunnel connection connIndex=0 event=0 location=fra08 protocol=quic\n", false},
		{"Cloudflare's 429", "quick tunnel provisioning failed with status 429: [10000] Tunnelstore request failed\n", false},
		{"no log", "", false},
	} {
		if got := tunnelGone(tc.log); got != tc.want {
			t.Errorf("%s: tunnelGone = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// /ready says how many connections to Cloudflare cloudflared holds: 200
// with one or more, 503 with none, both an answer. Anything else is a miss.
func TestReadyReadsTheConnections(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		want    int
		wantErr bool
	}{
		{"connected", 200, `{"status":200,"readyConnections":4,"connectorId":"5f0c0a3e-0d5b-4a8e-9f61-2b7b1d2c9a10"}`, 4, false},
		{"none, as seen", 503, `{"status":503,"readyConnections":0,"connectorId":"5f0c0a3e-0d5b-4a8e-9f61-2b7b1d2c9a10"}`, 0, false},
		{"not found", 404, `404 page not found`, 0, true},
		{"not JSON", 200, `ok`, 0, true},
		{"no count", 200, `{"status":200}`, 0, true},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/ready" {
				t.Errorf("%s: %s %s, want GET /ready", tc.name, r.Method, r.URL.Path)
			}
			w.WriteHeader(tc.status)
			fmt.Fprint(w, tc.body)
		}))
		u, _ := url.Parse(srv.URL)
		port, _ := strconv.Atoi(u.Port())
		meter := usage.NewMeter(time.Now)
		m := New(Options{Home: t.TempDir(), Runner: newFakeRunner(t), Meter: meter, Logger: slog.New(slog.DiscardHandler)})
		got, err := m.ready(context.Background(), port)
		srv.Close()
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Errorf("%s: ready = %d, %v; want %d, error %v", tc.name, got, err, tc.want, tc.wantErr)
		}
		if n := countOf(meter, ReadyCall); n != 1 {
			t.Errorf("%s: counted %d reads of /ready, want 1", tc.name, n)
		}
	}
	m := New(Options{Home: t.TempDir(), Runner: newFakeRunner(t), Logger: slog.New(slog.DiscardHandler)})
	if _, err := m.ready(context.Background(), 0); err == nil {
		t.Error("no metrics port: no error")
	}
}

func countOf(m *usage.Meter, key string) int64 {
	for _, c := range m.Snapshot() {
		if c.Tool == UsageTool && c.Key == key {
			return c.N
		}
	}
	return 0
}

// The backstop is longer than the 12 minutes Cloudflare kept a
// tunnel without a connection: one that can still come back is never
// replaced by it.
func TestTheBackstopOutlastsCloudflaresWait(t *testing.T) {
	if DefaultDeadAfter != 15*time.Minute {
		t.Errorf("DefaultDeadAfter = %v, want 15 min", DefaultDeadAfter)
	}
	if m := New(Options{Home: t.TempDir()}); m.o.DeadAfter != DefaultDeadAfter {
		t.Errorf("the default is %v", m.o.DeadAfter)
	}
}

// A tunnel that loses its connection to Cloudflare says so and keeps its
// address while it may come back: after a Wi-Fi drop or a sleep, however
// long. Semper starts a new one, with a new address, only once cloudflared's
// log says Cloudflare deleted it, or after DeadAfter of Semper's own time
// with no connection. A sleep's hours never count toward it.
func TestALostConnection(t *testing.T) {
	const old, next = "brave-otter.trycloudflare.com", "calm-heron.trycloudflare.com"
	for _, tc := range []struct {
		name string
		// real counts with the real clock, for the backstop; else the
		// clock moves only when the case moves it.
		real bool
		dead time.Duration
		// do happens while the tunnel is up, with no connection, on the fake.
		do       func(t *testing.T, f *fakeRunner, c *clock, m *Manager)
		replaced bool
	}{
		{name: "Cloudflare deleted it", do: func(t *testing.T, f *fakeRunner, c *clock, m *Manager) {
			f.drop(4101, unreachableLog+notFoundLog)
		}, replaced: true},
		{name: "a wake after a long sleep, and Cloudflare deleted it", do: func(t *testing.T, f *fakeRunner, c *clock, m *Manager) {
			f.drop(4101, unreachableLog)
			waitState(t, m, "reconnecting", func(s State) bool { return s.Phase == Reconnecting })
			c.add(8 * time.Hour)
			f.say(4101, notFoundLog)
		}, replaced: true},
		{name: "a Wi-Fi drop comes back", do: func(t *testing.T, f *fakeRunner, c *clock, m *Manager) {
			f.drop(4101, unreachableLog)
			reconnecting(t, m, old)
			c.add(5 * time.Minute)
			time.Sleep(50 * time.Millisecond) // a few reads with no connection
			f.back(4101)
		}},
		{name: "a long sleep comes back", do: func(t *testing.T, f *fakeRunner, c *clock, m *Manager) {
			f.drop(4101, unreachableLog)
			reconnecting(t, m, old)
			c.add(8 * time.Hour) // the Mac slept: Semper's watch did not run
			time.Sleep(80 * time.Millisecond)
			reconnecting(t, m, old) // never counted as 8 hours without a connection
			f.back(4101)
		}},
		{name: "no connection past the backstop", real: true, dead: 60 * time.Millisecond, do: func(t *testing.T, f *fakeRunner, c *clock, m *Manager) {
			f.drop(4101, unreachableLog)
		}, replaced: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			r := newFakeRunner(t, "up:"+old, "up:"+next)
			c := &clock{t: time.Date(2026, 12, 14, 19, 0, 0, 0, time.UTC)}
			now := c.now
			if tc.real {
				now = time.Now
			}
			m := newManagerAfter(t, home, r, nil, now, tc.dead)
			m.Ensure(context.Background(), Door{Port: 7725})
			waitState(t, m, "the address", func(s State) bool { return s.Phase == Up })
			tc.do(t, r, c, m)
			if !tc.replaced {
				st := waitState(t, m, "connected again", func(s State) bool { return s.Phase == Up })
				if st.Host != old || st.Previous != "" || !st.ChangedAt.IsZero() {
					t.Errorf("after it came back: %+v", st)
				}
				time.Sleep(30 * time.Millisecond)
				if len(r.stops()) != 0 || r.startCount() != 1 {
					t.Errorf("stops %v, starts %d: a tunnel that came back was replaced", r.stops(), r.startCount())
				}
				return
			}
			st := waitState(t, m, "a new address", func(s State) bool { return s.Phase == Up && s.Host == next })
			if st.Previous != old || st.ChangedAt.IsZero() {
				t.Errorf("after the change: %+v", st)
			}
			if !tc.real && !st.ChangedAt.Equal(c.now()) {
				t.Errorf("changed at %v, want %v", st.ChangedAt, c.now())
			}
			if !slices.Equal(r.stops(), []int{4101}) || r.Alive(4101) {
				t.Errorf("stops = %v, want the dead tunnel stopped", r.stops())
			}
			if rec := recordOf(t, home); rec.Host != next || rec.Previous != old || rec.Pid != 4102 {
				t.Errorf("record = %+v", rec)
			}
		})
	}
}

// reconnecting waits for the tunnel to say it lost its connection, with its
// address kept.
func reconnecting(t *testing.T, m *Manager, host string) {
	t.Helper()
	st := waitState(t, m, "reconnecting", func(s State) bool { return s.Phase == Reconnecting })
	if st.Host != host || st.Words != ReconnectingWords {
		t.Errorf("while reconnecting: %+v", st)
	}
}

// A restart of Semper reuses a recorded tunnel that only lost its
// connection, and says so; one whose log says Cloudflare deleted it is
// stopped, and a new one starts, with a new address.
func TestARestartLooksAtTheTunnelsLog(t *testing.T) {
	const old, next = "brave-otter.trycloudflare.com", "calm-heron.trycloudflare.com"
	for _, tc := range []struct {
		name     string
		log      string
		replaced bool
	}{
		{"Cloudflare deleted it while Semper was away", unreachableLog + notFoundLog, true},
		{"it only lost its connection", unreachableLog, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			r := newFakeRunner(t, "up:"+old, "up:"+next)
			m := newManager(t, home, r, nil, time.Now)
			m.Ensure(context.Background(), Door{Port: 7725})
			waitState(t, m, "the address", func(s State) bool { return s.Phase == Up })
			m.Close()
			r.drop(4101, tc.log)

			m2 := newManager(t, home, r, nil, time.Now)
			m2.Ensure(context.Background(), Door{Port: 7725})
			if !tc.replaced {
				reconnecting(t, m2, old)
				if len(r.stops()) != 0 || r.startCount() != 1 {
					t.Errorf("stops %v, starts %d: the tunnel was not reused", r.stops(), r.startCount())
				}
				return
			}
			st := waitState(t, m2, "a new address", func(s State) bool { return s.Phase == Up && s.Host == next })
			if st.Previous != old || st.ChangedAt.IsZero() {
				t.Errorf("after the restart: %+v", st)
			}
			if !slices.Equal(r.stops(), []int{4101}) {
				t.Errorf("stops = %v, want the deleted tunnel stopped", r.stops())
			}
		})
	}
}

// While it runs, Semper reads /ready, counted for Settings, Usage, and no
// longer /quicktunnel.
func TestTheWatchReadsReady(t *testing.T) {
	meter := usage.NewMeter(time.Now)
	r := newFakeRunner(t, "up:brave-otter.trycloudflare.com")
	m := New(Options{Home: t.TempDir(), Runner: r, Find: func() string { return testBin }, Meter: meter,
		Poll: 5 * time.Millisecond, Watch: 5 * time.Millisecond, Logger: slog.New(slog.DiscardHandler)})
	t.Cleanup(m.Close)
	m.Ensure(context.Background(), Door{Port: 7725})
	waitState(t, m, "the address", func(s State) bool { return s.Phase == Up })
	asked := countOf(meter, MetricsCall)
	deadline := time.Now().Add(5 * time.Second)
	for countOf(meter, ReadyCall) < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("read /ready %d times", countOf(meter, ReadyCall))
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := countOf(meter, MetricsCall); got != asked {
		t.Errorf("read /quicktunnel %d more times while it runs", got-asked)
	}
}
