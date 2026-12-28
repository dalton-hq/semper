package daemon

import (
	"context"
	"time"

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/provider/grokofficial"
	"github.com/dalton-hq/semper/internal/versioncheck"
)

// Stops in the running daemon (DECISIONS 180, 181).
//
// A provider that refused Semper itself tells the daemon through
// provider.Halter, after it switched the refused calls off; the daemon
// records the refusal as an input. On start, and after every change (the
// person turns a kind of call back on, the latest release turns a provider
// off or drops the line, the version check is turned on or off), the
// daemon tells the provider what is off, from the store.

// PendingSpec is a provider an earlier start saved that could not start now,
// such as one whose key is gone from the keychain (DECISIONS 319). Open
// connects it: on start, and again on Retry.
type PendingSpec struct {
	ID               provider.ID
	CredentialSource string
	Open             func(ctx context.Context) (ProviderSpec, error)
}

// remoteSwitchable are the providers the remote switch can stop: those whose
// adapter implements provider.Halter. Each has its own line:
// "grokbot-official" is Grok Bot's official mode (its webhook sends and its
// path on the door), and each connector platform's line closes its own path
// and stops its sends (DECISIONS 198); no line stops another. A line naming any other provider
// is ignored, so Semper never shows a stop it cannot keep.
var remoteSwitchable = []provider.ID{grokofficial.ID, mcpconn.DuetID, mcpconn.DotsID, mcpconn.MuseID, mcpconn.RakazoID, mcpconn.OtherID}

// remoteSwitch is a version check that hears the remote switch
// (versioncheck.Checker).
type remoteSwitch interface {
	WatchProvidersOff(func(off map[string]string))
	RemoteSwitchApplies() bool
}

// remoteApplies reports whether the remote switch reaches this Semper: only
// while it checks for new versions.
func (rs *runners) remoteApplies() bool {
	return rs.remote != nil && rs.remote.RemoteSwitchApplies()
}

// halt wires a provider that stops itself to the record: what it reports is
// recorded, and what is off on record is applied before it runs.
func (rs *runners) halt(ctx context.Context, p provider.ID, h provider.Halter) {
	h.OnRefused(func(st provider.Stop) {
		changed, err := rs.w.RecordStop(rs.ctx, p, engine.StopInput{Stop: st})
		if err != nil {
			rs.log.Warn("could not record a refusal; the calls stay off until Semper restarts", "provider", p, "err", err)
			return
		}
		if changed {
			rs.log.Warn("the provider refused Semper: Semper stopped these calls and will not try another way",
				"provider", p, "method", st.Method, "status", st.Status, "every_call", st.All)
		}
	})
	rs.setStops(ctx, p, h)
}

// setStops tells a provider what is off on record. The remote switch counts
// only while it can reach this Semper.
func (rs *runners) setStops(ctx context.Context, p provider.ID, h provider.Halter) {
	rows, err := engine.ProviderStops(ctx, rs.db.Reader(), p)
	if err != nil {
		rs.log.Warn("could not read what is stopped", "provider", p, "err", err)
		return
	}
	remote := rs.remoteApplies()
	var stops []provider.Stop
	for _, r := range rows {
		if r.Cause == provider.StopRemote && !remote {
			continue
		}
		stops = append(stops, r.AsStop())
	}
	h.SetStops(stops)
}

// applyStops tells a running provider what is off now, then lets its poller
// read again: with intent when the person acted, else without waking
// sleeping agents.
func (rs *runners) applyStops(ctx context.Context, p provider.ID, intent bool) {
	r, ok := rs.get(p)
	if !ok {
		return
	}
	h, ok := r.spec.Provider.(provider.Halter)
	if !ok {
		return
	}
	rs.setStops(ctx, p, h)
	if intent {
		r.poller.Retry(time.Now())
	} else {
		r.poller.Restart()
	}
}

// applyAll tells every running provider what is off now: after the version
// check was turned on or off.
func (rs *runners) applyAll(ctx context.Context) {
	rs.mu.Lock()
	ids := make([]provider.ID, 0, len(rs.byID))
	for p := range rs.byID {
		ids = append(ids, p)
	}
	rs.mu.Unlock()
	for _, p := range ids {
		rs.applyStops(ctx, p, false)
	}
}

// remoteOff records what the latest release turns off, or no longer does,
// and applies it.
func (rs *runners) remoteOff(ctx context.Context, off map[string]string) {
	for _, p := range remoteSwitchable {
		reason, on := off[string(p)]
		rows, err := engine.ProviderStops(ctx, rs.db.Reader(), p)
		if err != nil {
			rs.log.Warn("could not read what is stopped", "provider", p, "err", err)
			continue
		}
		var cur *engine.StopRow
		for i := range rows {
			if rows[i].Cause == provider.StopRemote {
				cur = &rows[i]
			}
		}
		var in *engine.StopInput
		switch {
		case on && (cur == nil || cur.Message != reason):
			in = &engine.StopInput{Stop: provider.Stop{Cause: provider.StopRemote, All: true, Message: reason}}
		case !on && cur != nil:
			in = &engine.StopInput{Stop: provider.Stop{Cause: provider.StopRemote}, Lifted: true}
		default:
			continue
		}
		if _, err := rs.w.RecordStop(ctx, p, *in); err != nil {
			rs.log.Warn("could not record the remote switch", "provider", p, "err", err)
			continue
		}
		if on {
			rs.log.Warn("the latest Semper release turns this provider off for every Semper", "provider", p, "reason", reason)
		} else {
			rs.log.Info("the latest Semper release no longer turns this provider off", "provider", p)
		}
		rs.applyStops(ctx, p, false)
	}
}

// wait keeps a provider that did not start, and tries it once more. One that
// still cannot start says why in its status; the daemon runs on.
func (rs *runners) wait(ctx context.Context, ps PendingSpec) {
	rs.mu.Lock()
	rs.pending[ps.ID] = ps
	rs.mu.Unlock()
	if _, err := rs.open(ctx, ps.ID); err != nil {
		rs.log.Warn("the provider did not start", "provider", ps.ID, "err", err)
	}
}

// open starts a pending provider. False when none waits.
func (rs *runners) open(ctx context.Context, p provider.ID) (bool, error) {
	rs.mu.Lock()
	ps, ok := rs.pending[p]
	rs.mu.Unlock()
	if !ok {
		return false, nil
	}
	spec, err := ps.Open(ctx)
	if err != nil {
		rs.svc.AddProvider(api.ProviderInfo{ID: p, CredentialSource: ps.CredentialSource, Problem: err.Error()}, nil)
		return true, err
	}
	return true, rs.start(ctx, spec)
}

// stopControl is the daemon's api.StopControl.
type stopControl struct{ rs *runners }

func (c stopControl) AllowAgain(ctx context.Context, p provider.ID, scope string) (bool, error) {
	changed, err := c.rs.w.RecordAllowAgain(ctx, p, scope)
	if changed {
		c.rs.applyStops(ctx, p, true) // the person's click: the same route, tried again
	}
	return changed, err
}

func (c stopControl) RemoteApplies() bool { return c.rs.remoteApplies() }

func (c stopControl) StartWaiting(ctx context.Context, p provider.ID) (bool, error) {
	return c.rs.open(ctx, p)
}

// switchedVersions is the version check as the API sees it: turning it on
// or off also changes whether the remote switch applies.
type switchedVersions struct {
	Versions
	after func()
}

func (v switchedVersions) SetEnabled(on bool) (st versioncheck.Status, err error) {
	st, err = v.Versions.SetEnabled(on)
	if err == nil {
		v.after()
	}
	return st, err
}
