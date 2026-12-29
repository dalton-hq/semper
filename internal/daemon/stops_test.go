package daemon

import (
	"context"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/engine/enginetest"
	"github.com/dalton-hq/semper/internal/versioncheck"
)

// Stops in the running daemon (DECISIONS 180, 181).

func statusOf(t *testing.T, client semperv1connect.SemperServiceClient, id string) *semperv1.ProviderStatus {
	t.Helper()
	res, err := client.GetProviderStatus(context.Background(), connect.NewRequest(&semperv1.GetProviderStatusRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range res.Msg.Providers {
		if p.Provider == id {
			return p
		}
	}
	return nil
}

// stopDaemon stops a daemon and waits for it, leaving its error for the
// cleanup that waits too.
func stopDaemon(t *testing.T, r *running) {
	t.Helper()
	r.cancel()
	select {
	case err := <-r.errc:
		r.errc <- err
	case <-time.After(10 * time.Second):
		t.Fatal("daemon did not stop")
	}
}

func waitStatus(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("after 15 s: %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestARefusalStopsAProviderUntilThePersonTurnsItBackOn: the refusal is an
// input, the status says STOPPED with why, nothing more reaches the
// provider, also after a restart, and turning it back on tries again.
func TestARefusalStopsAProviderUntilThePersonTurnsItBackOn(t *testing.T) {
	dir := shortDir(t)
	bot := newTestbot(enginetest.Prompt("u1", "Sort the inbox"))
	r := start(t, dir, bot.only)
	client := apiClient(r, signIn(t, r))
	ctx := context.Background()
	waitFor(t, client, "the provider read", func(s *semperv1.GetSnapshotResponse) bool { return providerOK(s, "testbot") })
	bot.mu.Lock()
	bot.refusing = true
	bot.mu.Unlock()
	if _, err := client.RetryProvider(ctx, connect.NewRequest(&semperv1.RetryProviderRequest{Provider: "testbot"})); err != nil {
		t.Fatal(err)
	}
	var st *semperv1.ProviderStatus
	stopped := func() bool {
		st = statusOf(t, client, "testbot")
		return st.Health == semperv1.ProviderHealth_PROVIDER_HEALTH_STOPPED && len(st.Stops) == 1
	}
	waitStatus(t, "the provider stopped", stopped)
	if st.Reason != "refused" || st.Stops[0].Scope != "all" || st.Stops[0].What != "reads" || st.Stops[0].Status != 403 || !st.Stops[0].CanAllowAgain {
		t.Fatalf("status = %v %q, stops %v", st.Health, st.Reason, st.Stops)
	}
	reads := bot.rosterReads()
	if _, err := client.RetryProvider(ctx, connect.NewRequest(&semperv1.RetryProviderRequest{Provider: "testbot"})); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if after := bot.rosterReads(); after != reads {
		t.Errorf("%d reads reached the provider after the refusal", after-reads)
	}

	// A restart keeps it stopped: the refusal is on record.
	stopDaemon(t, r)
	bot.mu.Lock()
	bot.off, bot.refusing = false, false
	bot.mu.Unlock()
	r = start(t, dir, bot.only)
	client = apiClient(r, signIn(t, r))
	waitStatus(t, "still stopped after a restart", stopped)
	if after := bot.rosterReads(); after != reads {
		t.Errorf("%d reads reached the provider after a restart", after-reads)
	}

	if _, err := client.AllowProviderAgain(ctx, connect.NewRequest(&semperv1.AllowProviderAgainRequest{Provider: "testbot", Scope: "all"})); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, "the provider read again", func() bool {
		st := statusOf(t, client, "testbot")
		return st.Health == semperv1.ProviderHealth_PROVIDER_HEALTH_OK && len(st.Stops) == 0 && bot.rosterReads() > reads
	})
}

// fakeVersions is the version check, with the remote switch in the test's hands.
type fakeVersions struct {
	mu      sync.Mutex
	enabled bool
	watch   func(map[string]string)
}

func (f *fakeVersions) Status() versioncheck.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	return versioncheck.Status{Version: "0.1.0", Release: true, Enabled: f.enabled}
}
func (f *fakeVersions) SetEnabled(on bool) (versioncheck.Status, error) {
	f.mu.Lock()
	f.enabled = on
	f.mu.Unlock()
	return f.Status(), nil
}
func (f *fakeVersions) CheckNow(context.Context) (versioncheck.Status, error) { return f.Status(), nil }
func (f *fakeVersions) Run(ctx context.Context)                               { <-ctx.Done() }
func (f *fakeVersions) WatchProvidersOff(w func(map[string]string)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.watch = w
}
func (f *fakeVersions) RemoteSwitchApplies() bool { return f.Status().Enabled }
func (f *fakeVersions) hear(off map[string]string) {
	f.mu.Lock()
	w := f.watch
	f.mu.Unlock()
	w(off)
}
