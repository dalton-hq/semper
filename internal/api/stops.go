package api

import (
	"context"
	"errors"
	"strings"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

// Stops (DECISIONS 180, 181). A provider that refused Semper itself is
// stopped, a kind of call or every call, until the person turns it back on
// after reading why, and the latest release can switch a provider off for
// every Semper whose check is on. The daemon records each as an input and
// tells the provider; the API says what is in force.

// StopControl is the daemon's side of stops: it records the input, then
// tells the provider.
type StopControl interface {
	// AllowAgain records the person turning a refused kind of call back on
	// and tells the provider; false when it was not off.
	AllowAgain(ctx context.Context, p provider.ID, scope string) (bool, error)
	// RemoteApplies reports whether the remote switch can reach this Semper:
	// only while it checks for new versions.
	RemoteApplies() bool
	// StartWaiting starts a provider that is set up but could not start, such
	// as when its key was gone from the keychain. False when none waits.
	StartWaiting(ctx context.Context, p provider.ID) (bool, error)
}

// Reasons ProviderStatus.reason carries for PROVIDER_HEALTH_STOPPED.
const (
	stoppedRefused = "refused"
	stoppedRemote  = "remote"
)

// AllowProviderAgain turns a refused kind of call back on.
func (s *Service) AllowProviderAgain(ctx context.Context, req *connect.Request[semperv1.AllowProviderAgainRequest]) (*connect.Response[semperv1.AllowProviderAgainResponse], error) {
	p, scope := provider.ID(req.Msg.Provider), strings.TrimSpace(req.Msg.Scope)
	switch {
	case p == "" || scope == "":
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("name the provider and what to turn back on"))
	case s.opt.Stops == nil:
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("this Semper cannot turn calls back on while it runs"))
	}
	changed, err := s.opt.Stops.AllowAgain(ctx, p, scope)
	if err != nil {
		return nil, internal("allow again", err)
	}
	if !changed {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("that is not stopped"))
	}
	st, err := s.status(ctx, p)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&semperv1.AllowProviderAgainResponse{Status: st}), nil
}

// withStops adds what is stopped to a provider's status, and says STOPPED
// when nothing is called: it could not start, or a refused read or the remote
// switch stopped every call.
func (s *Service) withStops(ctx context.Context, q engine.Queryer, st *semperv1.ProviderStatus, info ProviderInfo) error {
	rows, err := engine.ProviderStops(ctx, q, provider.ID(st.Provider))
	if err != nil {
		return internal("stops", err)
	}
	remote := s.opt.Stops != nil && s.opt.Stops.RemoteApplies()
	all := ""
	for _, r := range rows {
		if r.Cause == provider.StopRemote && !remote {
			continue // the check is off: the remote switch cannot reach this Semper
		}
		st.Stops = append(st.Stops, &semperv1.ProviderStop{Cause: r.Cause, Scope: r.Scope, What: r.What, Method: r.Method,
			Status: int32(r.Status), Message: r.Message, Since: ts(r.Since), CanAllowAgain: r.Cause == provider.StopRefused})
		if r.Scope == engine.StopScopeAll && (all == "" || r.Cause == provider.StopRemote) {
			all = map[string]string{provider.StopRefused: stoppedRefused, provider.StopRemote: stoppedRemote}[r.Cause]
		}
	}
	switch {
	case info.Problem != "":
		st.Health, st.Reason = semperv1.ProviderHealth_PROVIDER_HEALTH_STOPPED, info.Problem
	case all != "":
		st.Health, st.Reason = semperv1.ProviderHealth_PROVIDER_HEALTH_STOPPED, all
	}
	return nil
}
