package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/siteicon"
)

// fakeSiteIcons is the daemon's fetcher, as the API sees it.
type fakeSiteIcons struct {
	status  siteicon.Status
	saveErr error
	sets    []bool
}

func (f *fakeSiteIcons) Status() siteicon.Status { return f.status }

func (f *fakeSiteIcons) SetEnabled(on bool) (siteicon.Status, error) {
	if f.saveErr != nil {
		return f.status, f.saveErr
	}
	f.sets = append(f.sets, on)
	f.status.Enabled = on
	return f.status, nil
}

func TestSiteIconsSwitch(t *testing.T) {
	f := &fakeSiteIcons{status: siteicon.Status{Enabled: true}}
	e := newEnv(t, time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) { o.SiteIcons = f })
	ctx := context.Background()
	got, err := e.client.GetSiteIcons(ctx, connect.NewRequest(&semperv1.GetSiteIconsRequest{}))
	if err != nil || !got.Msg.SiteIcons.Enabled {
		t.Fatalf("get = %v, %v", got, err)
	}
	set, err := e.client.SetSiteIcons(ctx, connect.NewRequest(&semperv1.SetSiteIconsRequest{Enabled: false}))
	if err != nil || set.Msg.SiteIcons.Enabled || len(f.sets) != 1 || f.sets[0] {
		t.Fatalf("set = %v, %v, sets %v", set, err, f.sets)
	}
	f.saveErr = errors.New("write config: disk full")
	if _, err := e.client.SetSiteIcons(ctx, connect.NewRequest(&semperv1.SetSiteIconsRequest{Enabled: true})); connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("err = %v, want internal", err)
	}
}

func TestSiteIconsInTheDemo(t *testing.T) {
	f := &fakeSiteIcons{status: siteicon.Status{Enabled: true, WhyNot: "The demo shows no site icons."}}
	e := newEnv(t, time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) { o.SiteIcons = f })
	got, err := e.client.GetSiteIcons(context.Background(), connect.NewRequest(&semperv1.GetSiteIconsRequest{}))
	if err != nil || got.Msg.SiteIcons.WhyNot == "" {
		t.Fatalf("get = %v, %v", got, err)
	}
}

func TestSiteIconsUnset(t *testing.T) {
	e := newEnv(t, time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC), nil)
	if _, err := e.client.GetSiteIcons(context.Background(), connect.NewRequest(&semperv1.GetSiteIconsRequest{})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Fatalf("err = %v", err)
	}
}
