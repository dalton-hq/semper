package hermes

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/endpoint"
	"github.com/dalton-hq/semper/internal/provider/hermes/hermesmock"
	"github.com/dalton-hq/semper/internal/secrets"
)

// Stop for Hermes Agent (DECISIONS 204): POST /v1/runs/{id}/stop, which
// Hermes documents and lists as run_stop in /v1/capabilities, once for each
// run Semper started that still works. Tested on hermesmock only.

func TestStopIsOnWhenHermesSaysItStopsRuns(t *testing.T) {
	e := newEnv(t)
	if !e.a.Capabilities().Stop {
		t.Error("a Hermes that lists run_stop: Stop is off")
	}
	if New(nil, Options{}).Capabilities().Stop {
		t.Error("no profile: Stop is on")
	}

	m := hermesmock.NewServer()
	t.Cleanup(m.Close)
	m.NoStop = true
	ep, err := endpoint.Parse(m.URL())
	if err != nil {
		t.Fatal(err)
	}
	old := newEnvOn(t, m, ep, Options{})
	if old.a.Capabilities().Stop {
		t.Error("a Hermes without run_stop: Stop is on")
	}
	if _, err := old.a.StopRun(context.Background(), botID); !errors.Is(err, provider.ErrRefused) {
		t.Errorf("stop on a Hermes without run_stop = %v, want refused", err)
	}
	if n := m.Stops("default"); n != 0 {
		t.Errorf("stops sent = %d, want none", n)
	}
}

func TestStopStopsTheRunsSemperStartedOnce(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if ran, err := e.a.StopRun(ctx, botID); ran || err != nil {
		t.Fatalf("nothing running = %v, %v; want false, nil", ran, err)
	}
	if n := e.m.Stops("default"); n != 0 {
		t.Fatalf("stops sent with nothing running = %d", n)
	}

	e.send("n1", "Please clean the build folder.") // waits on an approval
	e.clock.Add(3 * time.Second)
	if bots, _ := e.a.ListBots(ctx); !bots[0].Running {
		t.Fatal("the run does not work")
	}
	ran, err := e.a.StopRun(ctx, botID)
	if !ran || err != nil {
		t.Fatalf("stop = %v, %v; want true, nil", ran, err)
	}
	if n := e.m.Stops("default"); n != 1 {
		t.Errorf("stops sent = %d, want 1", n)
	}
	e.clock.Add(time.Second)
	bots, err := e.a.ListBots(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if bots[0].Running || bots[0].AwaitingUser {
		t.Errorf("after the stop: %+v, want neither working nor waiting", bots[0])
	}
	if ran, err := e.a.StopRun(ctx, botID); ran || err != nil {
		t.Errorf("a second stop = %v, %v; want nothing to stop", ran, err)
	}
	if n := e.m.Stops("default"); n != 1 {
		t.Errorf("stops sent = %d, want still 1", n)
	}
}

func TestAStopWhoseAnswerIsLostIsNeverSentAgain(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.send("n1", "Please clean the build folder.")
	e.clock.Add(3 * time.Second)
	if _, err := e.a.ListBots(ctx); err != nil {
		t.Fatal(err)
	}
	e.m.FailStops(500)
	ran, err := e.a.StopRun(ctx, botID)
	if !ran || err == nil || errors.Is(err, provider.ErrRefused) {
		t.Fatalf("a 500 = %v, %v; want unknown, not refused", ran, err)
	}
	e.m.FailStops(409)
	if ran, err := e.a.StopRun(ctx, botID); ran || err != nil {
		t.Errorf("a run Hermes says is not active = %v, %v; want nothing to stop", ran, err)
	}
	e.m.FailStops(404)
	if ran, err := e.a.StopRun(ctx, botID); ran || !errors.Is(err, provider.ErrRefused) {
		t.Errorf("a run Hermes no longer has = %v, %v; want refused", ran, err)
	}
}

// After a restart of the computer Semper can be up before Hermes (DECISIONS 326).
func TestAHermesThatStartsAfterSemperIsAskedWhatItSupports(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	late := New(e.a.Profiles(), Options{Registry: secrets.NewRegistry()})
	e.m.FailNext(http.StatusServiceUnavailable)
	if err := late.Connect(ctx); err == nil {
		t.Fatal("Connect to a Hermes that is not up worked")
	}
	if late.Capabilities().Stop {
		t.Error("Stop is on before Hermes said anything")
	}
	if _, err := late.ListBots(ctx); err != nil {
		t.Fatal(err)
	}
	if !late.Capabilities().Stop {
		t.Error("Hermes is up and lists run_stop, but Stop stayed off")
	}

	// Away and back, on a Hermes that can no longer stop runs: asked again.
	e.m.FailNext(http.StatusServiceUnavailable)
	if _, err := late.ListBots(ctx); err == nil {
		t.Fatal("a failing Hermes listed its agents")
	}
	e.m.NoStop = true
	if _, err := late.ListBots(ctx); err != nil {
		t.Fatal(err)
	}
	if late.Capabilities().Stop {
		t.Error("Stop stayed on for a Hermes that no longer lists run_stop")
	}
}

func TestHermesForgetsStopAndSafeResendsUntilAdvertisedAgain(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	check := func(when string, advertised bool) {
		t.Helper()
		if got := e.a.Capabilities().Stop; got != advertised {
			t.Errorf("%s: Stop = %v, want %v", when, got, advertised)
		}
		want := provider.DeliveryUnknown
		if advertised {
			want = provider.DeliveryNotFound
		}
		if got, err := e.a.SendStatus(ctx, botID, "unknown"); err != nil || got != want {
			t.Errorf("%s: send status = %v, %v, want %v", when, got, err, want)
		}
	}
	disconnect := func() {
		t.Helper()
		e.m.FailNext(http.StatusServiceUnavailable)
		if _, err := e.a.ListBots(ctx); !errors.Is(err, provider.ErrUnavailable) {
			t.Fatalf("roster = %v, want unavailable", err)
		}
	}

	check("connected", true)
	disconnect()
	check("offline", false)
	e.m.FailNext(http.StatusNotFound) // an older Hermes without /v1/capabilities
	if _, err := e.a.ListBots(ctx); err != nil {
		t.Fatal(err)
	}
	check("back without capabilities", false)
	if _, err := e.a.StopRun(ctx, botID); !errors.Is(err, provider.ErrRefused) {
		t.Errorf("stop without capabilities = %v, want refused", err)
	}
	disconnect()
	if _, err := e.a.ListBots(ctx); err != nil {
		t.Fatal(err)
	}
	check("back with capabilities", true)
}
