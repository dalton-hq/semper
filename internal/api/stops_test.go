package api

import (
	"context"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

// Stops through the API (DECISIONS 180, 181).

var t17 = time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)

// fakeControl stands in for the daemon: it records what the person decided
// through the writer, as the daemon does, and says whether the remote switch
// reaches this Semper.
type fakeControl struct {
	w       *engine.Writer
	remote  bool
	mu      sync.Mutex
	allowed []string
}

func (f *fakeControl) AllowAgain(ctx context.Context, p provider.ID, scope string) (bool, error) {
	f.mu.Lock()
	f.allowed = append(f.allowed, string(p)+" "+scope)
	f.mu.Unlock()
	return f.w.RecordAllowAgain(ctx, p, scope)
}

func (f *fakeControl) StartWaiting(context.Context, provider.ID) (bool, error) { return false, nil }

func (f *fakeControl) RemoteApplies() bool { return f.remote }

func stopsEnv(t *testing.T, remote bool, set func(*ServiceOptions)) (*env, *fakeControl) {
	t.Helper()
	ctl := &fakeControl{remote: remote}
	e := newEnv(t, t17, func(o *ServiceOptions) {
		o.Stops = ctl
		if set != nil {
			set(o)
		}
	})
	ctl.w = e.w
	*e.clock = t17
	return e, ctl
}

func theStatus(t *testing.T, e *env) *semperv1.ProviderStatus {
	t.Helper()
	res, err := e.client.GetProviderStatus(context.Background(), connect.NewRequest(&semperv1.GetProviderStatusRequest{}))
	if err != nil || len(res.Msg.Providers) != 1 {
		t.Fatalf("status = %v, %v; want one provider", res, err)
	}
	return res.Msg.Providers[0]
}

func TestARefusedKindOfCallShowsAsAStop(t *testing.T) {
	e, _ := stopsEnv(t, true, nil)
	ctx := context.Background()
	if _, err := e.w.RecordStop(ctx, "testbot", engine.StopInput{Stop: provider.Stop{Cause: provider.StopRefused, Method: "POST /send",
		What: "sends", Status: 403, Message: "Forbidden"}}); err != nil {
		t.Fatal(err)
	}
	st := theStatus(t, e)
	if st.Health == semperv1.ProviderHealth_PROVIDER_HEALTH_STOPPED {
		t.Error("a refused send stopped every call")
	}
	if len(st.Stops) != 1 {
		t.Fatalf("stops = %v", st.Stops)
	}
	s := st.Stops[0]
	if s.Cause != "refused" || s.Scope != "sends" || s.What != "sends" || s.Method != "POST /send" || s.Status != 403 ||
		s.Message != "Forbidden" || !s.CanAllowAgain || !s.Since.AsTime().Equal(t17) {
		t.Errorf("stop = %+v", s)
	}

	// A refused read stops every call.
	if _, err := e.w.RecordStop(ctx, "testbot", engine.StopInput{Stop: provider.Stop{Cause: provider.StopRefused, All: true, Method: "GET /agents", What: "reads", Status: 403}}); err != nil {
		t.Fatal(err)
	}
	if st := theStatus(t, e); st.Health != semperv1.ProviderHealth_PROVIDER_HEALTH_STOPPED || st.Reason != "refused" || len(st.Stops) != 2 {
		t.Errorf("status = %v %q, stops %v", st.Health, st.Reason, st.Stops)
	}
}

func TestTheRemoteSwitchShowsOnlyWhileItCanReachThisSemper(t *testing.T) {
	for _, remote := range []bool{true, false} {
		e, _ := stopsEnv(t, remote, nil)
		if _, err := e.w.RecordStop(context.Background(), "testbot", engine.StopInput{Stop: provider.Stop{Cause: provider.StopRemote, All: true, Message: "paused"}}); err != nil {
			t.Fatal(err)
		}
		st := theStatus(t, e)
		stopped := st.Health == semperv1.ProviderHealth_PROVIDER_HEALTH_STOPPED && st.Reason == "remote" && len(st.Stops) == 1 &&
			st.Stops[0].Message == "paused" && !st.Stops[0].CanAllowAgain
		if stopped != remote {
			t.Errorf("check on %v: status = %v %q, stops %v", remote, st.Health, st.Reason, st.Stops)
		}
	}
}

func TestAllowProviderAgain(t *testing.T) {
	e, ctl := stopsEnv(t, true, nil)
	ctx := context.Background()
	if _, err := e.w.RecordStop(ctx, "testbot", engine.StopInput{Stop: provider.Stop{Cause: provider.StopRefused, Method: "POST /send", What: "sends", Status: 403}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.client.AllowProviderAgain(ctx, connect.NewRequest(&semperv1.AllowProviderAgainRequest{Provider: "testbot"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("no scope: %v", err)
	}
	res, err := e.client.AllowProviderAgain(ctx, connect.NewRequest(&semperv1.AllowProviderAgainRequest{Provider: "testbot", Scope: "sends"}))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Msg.Status.GetStops()) != 0 || len(ctl.allowed) != 1 || ctl.allowed[0] != "testbot sends" {
		t.Errorf("status = %v, allowed %v", res.Msg.Status, ctl.allowed)
	}
	if _, err := e.client.AllowProviderAgain(ctx, connect.NewRequest(&semperv1.AllowProviderAgainRequest{Provider: "testbot", Scope: "sends"})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("turning on what is on: %v, want failed precondition", err)
	}
}
