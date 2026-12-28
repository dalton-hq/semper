package daemon

import (
	"context"
	"time"

	"github.com/dalton-hq/semper/internal/provider/claude"
	"github.com/dalton-hq/semper/internal/provider/claude/claudemock"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	"github.com/dalton-hq/semper/internal/provider/endpoint"
	"github.com/dalton-hq/semper/internal/provider/hermes"
	"github.com/dalton-hq/semper/internal/provider/hermes/hermesmock"
	"github.com/dalton-hq/semper/internal/provider/routines"
	"github.com/dalton-hq/semper/internal/provider/routines/routinesmock"
	"github.com/dalton-hq/semper/internal/secrets"
)

// NewHermesMock starts the fake Hermes Agent on a loopback port with its demo
// and returns the Hermes adapter pointed at it. The mock's key is not a
// secret, and the loopback policy lets the adapter reach it like a real
// Hermes on this computer. Close the server when done.
func NewHermesMock(ctx context.Context, now time.Time) (*hermes.Adapter, *hermesmock.Server, error) {
	return hermesMock(ctx, now, hermesmock.Demo, hermesmock.DemoProfile)
}

// NewHermesBotsMock is NewHermesMock for --scenario bots, with a second
// profile, mailroom (DECISIONS 405).
func NewHermesBotsMock(ctx context.Context, now time.Time) (*hermes.Adapter, *hermesmock.Server, error) {
	return hermesMock(ctx, now, hermesmock.DemoBots, hermesmock.DemoProfile, hermesmock.BotsProfile)
}

// hermesMock starts the fake with this seed. The first profile is the default
// one, at the server's own address.
func hermesMock(ctx context.Context, now time.Time, seed func(*hermesmock.Server, time.Time), profiles ...string) (*hermes.Adapter, *hermesmock.Server, error) {
	m := hermesmock.NewServer()
	seed(m, now)
	var ps []hermes.Profile
	for i, id := range profiles {
		at := m.URL()
		if i > 0 {
			at = m.ProfileURL(id)
		}
		ep, err := endpoint.Parse(at)
		if err != nil {
			m.Close()
			return nil, nil, err
		}
		ps = append(ps, hermes.Profile{ID: id, Endpoint: ep, Key: hermesmock.Key, SessionID: "semper-demo"})
	}
	a := hermes.New(ps, hermes.Options{Registry: secrets.NewRegistry()})
	if err := a.Connect(ctx); err != nil {
		m.Close()
		return nil, nil, err
	}
	// The mock's agent moves on when it is called; tick it so a run's live
	// events (an approval, the end) reach Semper's follower on their own.
	go func() {
		t := time.NewTicker(250 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				m.Tick()
			}
		}
	}()
	return a, m, nil
}

// NewClaudeMock starts the fake Claude Managed Agents API on a loopback port
// with its demo and returns the Claude adapter pointed at it. The mock's key
// is not a secret; the loopback exception to the Anthropic-only policy is
// set here in code and nowhere else. Close the server when done.
func NewClaudeMock(ctx context.Context, now time.Time) (*claude.Adapter, *claudemock.Server, error) {
	m := claudemock.NewServer(claudemock.Key)
	claudemock.Demo(m, now)
	a, err := claude.New(claudemock.Key, claude.Options{BaseURL: m.URL(), Policy: claudeapi.Policy{AllowLoopback: true}, Registry: secrets.NewRegistry()})
	if err == nil {
		err = a.Connect(ctx)
	}
	if err != nil {
		m.Close()
		return nil, nil, err
	}
	return a, m, nil
}

// NewRoutinesMock starts the fake routine fire endpoint with the demo's
// routines and returns the routines adapter pointed at it. Close the server
// when done.
func NewRoutinesMock() (*routines.Adapter, *routinesmock.Server, error) {
	m := routinesmock.NewServer()
	routinesmock.Demo(m)
	var rs []routines.Routine
	for _, r := range routinesmock.DemoRoutines {
		rs = append(rs, routines.Routine{ID: r.ID, Name: r.Name, Token: r.Token})
	}
	a, err := routines.New(rs, routines.Options{BaseURL: m.URL(), Policy: claudeapi.Policy{AllowLoopback: true}, Registry: secrets.NewRegistry()})
	if err != nil {
		m.Close()
		return nil, nil, err
	}
	return a, m, nil
}
