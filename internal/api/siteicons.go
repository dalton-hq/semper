package api

import (
	"context"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/siteicon"
)

// SiteIcons is the daemon's site icon fetcher, as the API sees it: its
// switch, kept in config.toml (DECISIONS 195). The icons themselves are served
// at siteicon.Path, never through an RPC.
type SiteIcons interface {
	Status() siteicon.Status
	SetEnabled(on bool) (siteicon.Status, error)
}

// GetSiteIcons answers whether links show their site's icon.
func (s *Service) GetSiteIcons(_ context.Context, _ *connect.Request[semperv1.GetSiteIconsRequest]) (*connect.Response[semperv1.GetSiteIconsResponse], error) {
	if s.opt.SiteIcons == nil {
		return nil, refuse(connect.CodeUnimplemented, "This Semper shows no site icons.")
	}
	return connect.NewResponse(&semperv1.GetSiteIconsResponse{SiteIcons: toSiteIcons(s.opt.SiteIcons.Status())}), nil
}

// SetSiteIcons turns site icons on or off and keeps the choice.
func (s *Service) SetSiteIcons(_ context.Context, req *connect.Request[semperv1.SetSiteIconsRequest]) (*connect.Response[semperv1.SetSiteIconsResponse], error) {
	if s.opt.SiteIcons == nil {
		return nil, refuse(connect.CodeUnimplemented, "This Semper cannot change site icons.")
	}
	st, err := s.opt.SiteIcons.SetEnabled(req.Msg.Enabled)
	if err != nil {
		return nil, internal("site icons setting", err)
	}
	return connect.NewResponse(&semperv1.SetSiteIconsResponse{SiteIcons: toSiteIcons(st)}), nil
}

func toSiteIcons(st siteicon.Status) *semperv1.SiteIcons {
	return &semperv1.SiteIcons{Enabled: st.Enabled, WhyNot: st.WhyNot}
}
