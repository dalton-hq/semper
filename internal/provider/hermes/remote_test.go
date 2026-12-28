package hermes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/endpoint"
	"github.com/dalton-hq/semper/internal/provider/endpoint/endpointtest"
	"github.com/dalton-hq/semper/internal/provider/hermes/hermesmock"
	"github.com/dalton-hq/semper/internal/provider/providertest"
	"github.com/dalton-hq/semper/internal/secrets"
)

// A Hermes on another machine (DECISIONS 109): hermesmock over https with a
// certificate for hermes.test, signed by an authority only the test trusts,
// dialed on loopback. Nothing here reaches the network or a real Hermes.

// remoteMock serves the mock over TLS and returns where it is, as the person
// would type it, with the test's trust.
func remoteMock(t *testing.T) (*hermesmock.Server, string, endpoint.Trust) {
	t.Helper()
	ca, err := endpointtest.NewAuthority()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := ca.ValidLeaf(endpointtest.Host)
	if err != nil {
		t.Fatal(err)
	}
	m := hermesmock.NewTLSServer(cert)
	t.Cleanup(m.Close)
	_, port, _ := net.SplitHostPort(m.Addr())
	return m, "https://" + endpointtest.Host + ":" + port, ca.Trust(m.Addr())
}

func remoteEndpoint(t *testing.T, base string, trust endpoint.Trust) endpoint.Endpoint {
	t.Helper()
	ep, err := endpoint.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	if !ep.Remote() {
		t.Fatalf("%s is not on another machine", ep)
	}
	return ep.WithTrust(trust)
}

// newRemoteEnv is newEnv with Hermes on another machine. The adapter logs
// into log, without the redacting handler, so a test sees whatever it says.
func newRemoteEnv(t *testing.T, log *bytes.Buffer) *env {
	t.Helper()
	m, base, trust := remoteMock(t)
	return newEnvOn(t, m, remoteEndpoint(t, base, trust), Options{Logger: slog.New(slog.NewTextHandler(log, nil))})
}

func TestRemoteContract(t *testing.T) {
	providertest.Run(t, func(t *testing.T) providertest.Harness {
		m, base, trust := remoteMock(t)
		return newHarnessOn(t, m, func(id string) endpoint.Endpoint { return remoteEndpoint(t, base+"/p/"+id, trust) })
	})
}

// TestRemoteDoesWhatLocalDoes: reads, a send, an approval answered once, a
// clarify, the live run events and jobs as routines, all over https.
func TestRemoteDoesWhatLocalDoes(t *testing.T) {
	var log bytes.Buffer
	e := newRemoteEnv(t, &log)

	bots, err := e.a.ListBots(context.Background())
	if err != nil || len(bots) != 1 || bots[0].ID != botID || bots[0].Name != "Hermes" {
		t.Fatalf("roster = %+v, %v", bots, err)
	}

	e, a, id := approvalFlowOn(t, e)
	if err := answer(e, a, id, provider.AnswerApprove, nil, ""); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(e.m.Choices) != "[once]" {
		t.Errorf("choices sent = %v, want only once", e.m.Choices)
	}
	if got := texts(e.fetch(id)); !strings.Contains(got, "Rebuilt.") {
		t.Errorf("thread after approve = %q", got)
	}

	e.send("n2", "which one should I use?")
	e.clock.Add(3 * time.Second)
	if as := asks(e.fetch()); len(as) != 1 || !as[0].AllowCustom {
		t.Errorf("clarify = %+v", as)
	}

	changed := e.follow()
	e.send("n3", "Please fail this one.")
	// The run n3 started: the clarify run from n2 is followed too and never
	// ends, so picking "a followed run" would wait on the wrong one.
	run := ""
	waitFor(t, "the run is followed", func() bool {
		for _, p := range e.a.all() {
			p.mu.Lock()
			if rid := p.byNonce["n3"]; rid != "" && p.runs[rid] != nil && p.runs[rid].following {
				run = rid
			}
			p.mu.Unlock()
		}
		return run != ""
	})
	e.clock.Add(3 * time.Second)
	e.m.Tick()
	e.waitChanged(changed)
	waitFor(t, "following stops", func() bool { return !e.a.following(run) })
	var why string
	for _, f := range notes(e.fetch()) {
		if strings.HasPrefix(f.EntryID, "end:") {
			why = f.Text
		}
	}
	if why != "Run failed: The model provider timed out after 3 retries." {
		t.Errorf("the run's end = %q, want Hermes's reason from the stream", why)
	}

	e.seedJobs()
	e.clock.Add(time.Minute) // jobs are read with the roster at most once a minute
	if r := e.routines()[daily]; r.Name != "Daily report" {
		t.Errorf("routine = %+v", r)
	}
	if err := e.act(daily, provider.RoutineRunNow); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(e.m.JobCalls()); got != "[run "+daily+"]" {
		t.Errorf("job calls = %s", got)
	}

	if strings.Contains(log.String(), hermesmock.Key) {
		t.Errorf("the adapter logged the key: %s", log.String())
	}
}

// TestRemoteRefusesABadCertificate: Hermes behind a certificate this computer
// does not trust is never sent the key, and the problem has a name the
// poller and Settings can say.
func TestRemoteRefusesABadCertificate(t *testing.T) {
	m, base, _ := remoteMock(t)
	other, err := endpointtest.NewAuthority()
	if err != nil {
		t.Fatal(err)
	}
	ep := remoteEndpoint(t, base, other.Trust(m.Addr())) // trusts another authority only
	m.AddProfile("default", "hermes-agent", hermesmock.Key)
	var log bytes.Buffer
	a := New([]Profile{{ID: botID, Endpoint: ep, Key: hermesmock.Key, SessionID: "semper-test"}},
		Options{Registry: secrets.NewRegistry(), Logger: slog.New(slog.NewTextHandler(&log, nil))})

	errs := map[string]error{"connect": a.Connect(context.Background())}
	_, errs["roster"] = a.ListBots(context.Background())
	_, errs["discover"] = Discover(context.Background(), ep, hermesmock.Key, secrets.NewRegistry())
	for what, err := range errs {
		var cert *provider.CertificateError
		if !errors.Is(err, provider.ErrUnavailable) || !errors.As(err, &cert) ||
			cert.Problem != "its certificate is not signed by an authority this computer trusts" {
			t.Errorf("%s: err = %v, want unavailable with the certificate problem named", what, err)
		}
		if err != nil && strings.Contains(fmt.Sprintf("%v %+v", err, err), hermesmock.Key) {
			t.Errorf("%s: the error carries the key", what)
		}
	}
	if n := m.Requests(); n != 0 {
		t.Errorf("%d requests reached Hermes: the key was sent", n)
	}
	if strings.Contains(log.String(), hermesmock.Key) {
		t.Errorf("the adapter logged the key: %s", log.String())
	}
}

// TestRemoteTimeouts: a call to Hermes on another machine gets longer than one
// on this computer; a run's stream has no overall limit on either and watches
// for silence instead.
func TestRemoteTimeouts(t *testing.T) {
	local, _ := endpoint.Parse("http://127.0.0.1:8642")
	far, _ := endpoint.Parse("https://hermes.example.com")
	for _, tt := range []struct {
		ep   endpoint.Endpoint
		want time.Duration
	}{{local, DefaultTimeout}, {far, RemoteTimeout}} {
		c := NewClient(tt.ep, "hk-timeout-test-0123456789", secrets.NewRegistry())
		if c.hc.Timeout != tt.want || c.sc.Timeout != 0 || c.idle != StreamIdle {
			t.Errorf("%s: call %s, stream %s, idle %s; want %s, none, %s", tt.ep, c.hc.Timeout, c.sc.Timeout, c.idle, tt.want, StreamIdle)
		}
	}
	if RemoteTimeout <= DefaultTimeout {
		t.Errorf("RemoteTimeout %s is not longer than DefaultTimeout %s", RemoteTimeout, DefaultTimeout)
	}
}

// TestRemoteJobTimesAreNotGuessed: a job's cron runs in Hermes's own zone
// unless the job pins one, and a time without an offset is in that zone too.
// On this computer that is the local zone; on another machine Semper does not
// know it, so it says so and drops such a time instead of guessing.
func TestRemoteJobTimesAreNotGuessed(t *testing.T) {
	raw := json.RawMessage(`{"id":"a1b2c3d4e5f6","name":"Daily report","prompt":"Report.","enabled":true,"state":"scheduled",
		"schedule":{"kind":"cron","expr":"0 7 * * *","display":"0 7 * * *"},
		"next_run_at":"2026-11-16T07:00:00","last_run_at":"2026-11-15T07:00:00+00:00"}`)
	local, ok := jobRoutine(raw, time.Local)
	if !ok || local.TimeZone != "" || local.NextRunAt == nil || local.LastRunAt == nil {
		t.Errorf("on this computer = %+v, want the local zone for both times", local)
	}
	far, ok := jobRoutine(raw, nil)
	if !ok || far.Schedule != "0 7 * * *" || far.TimeZone != HermesZone || far.NextRunAt != nil {
		t.Errorf("on another machine = %+v, want the cron in Hermes's zone and no guessed next run", far)
	}
	if far.LastRunAt == nil || !far.LastRunAt.Equal(time.Date(2026, 11, 15, 7, 0, 0, 0, time.UTC)) {
		t.Errorf("a time with an offset is kept: %v", far.LastRunAt)
	}
	pinned := json.RawMessage(strings.Replace(string(raw), `"state"`, `"timezone":"Europe/Berlin","state"`, 1))
	if r, _ := jobRoutine(pinned, nil); r.TimeZone != "Europe/Berlin" {
		t.Errorf("a pinned zone = %q, want it kept", r.TimeZone)
	}
}
