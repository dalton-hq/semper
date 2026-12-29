package api

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/versioncheck"
)

// Versions is the daemon's check for a newer Semper (DECISIONS 157). It keeps
// what it learned in memory and its switch in config.toml; it never writes to
// the store.
type Versions interface {
	Status() versioncheck.Status
	SetEnabled(on bool) (versioncheck.Status, error)
	CheckNow(ctx context.Context) (versioncheck.Status, error)
}

// GetVersionStatus answers which Semper runs and what the last check
// learned. It never asks GitHub itself.
func (s *Service) GetVersionStatus(_ context.Context, _ *connect.Request[semperv1.GetVersionStatusRequest]) (*connect.Response[semperv1.GetVersionStatusResponse], error) {
	if s.opt.Versions == nil {
		return nil, refuse(connect.CodeUnimplemented, "This Semper does not say its version here.")
	}
	return connect.NewResponse(&semperv1.GetVersionStatusResponse{Status: toVersionStatus(s.opt.Versions.Status())}), nil
}

// SetVersionCheck turns the daily check on or off and keeps the choice.
func (s *Service) SetVersionCheck(_ context.Context, req *connect.Request[semperv1.SetVersionCheckRequest]) (*connect.Response[semperv1.SetVersionCheckResponse], error) {
	if s.opt.Versions == nil {
		return nil, refuse(connect.CodeUnimplemented, "This Semper cannot change how it checks for new versions.")
	}
	st, err := s.opt.Versions.SetEnabled(req.Msg.Enabled)
	if err != nil {
		return nil, internal("version check setting", err)
	}
	return connect.NewResponse(&semperv1.SetVersionCheckResponse{Status: toVersionStatus(st)}), nil
}

// CheckVersion asks GitHub at once, for Settings' Check now (DECISIONS 406).
func (s *Service) CheckVersion(ctx context.Context, _ *connect.Request[semperv1.CheckVersionRequest]) (*connect.Response[semperv1.CheckVersionResponse], error) {
	if s.opt.Versions == nil {
		return nil, refuse(connect.CodeUnimplemented, "This Semper does not check for new versions.")
	}
	st, err := s.opt.Versions.CheckNow(ctx)
	switch {
	case errors.Is(err, versioncheck.ErrRateLimited):
		return nil, refuse(connect.CodeUnavailable, "GitHub asked Semper to wait. Try again in an hour.")
	case errors.Is(err, versioncheck.ErrNoRelease):
		return nil, refuse(connect.CodeUnavailable, "GitHub has no release of Semper to compare with.")
	case err != nil:
		return nil, refuse(connect.CodeUnavailable, "GitHub did not answer. Check your connection, then try again.")
	}
	return connect.NewResponse(&semperv1.CheckVersionResponse{Status: toVersionStatus(st)}), nil
}

func toVersionStatus(st versioncheck.Status) *semperv1.VersionStatus {
	out := &semperv1.VersionStatus{
		Version: st.Version, ReleaseBuild: st.Release, CheckEnabled: st.Enabled, WhyNot: st.WhyNot, CheckedAt: ts(st.CheckedAt), UpdateCommand: st.UpdateCommand,
	}
	if r := st.Newer; r != nil {
		out.Newer = &semperv1.NewRelease{Version: r.Version, Name: r.Name, Url: versioncheck.ReleasePage, PublishedAt: ts(r.PublishedAt)}
	}
	return out
}
