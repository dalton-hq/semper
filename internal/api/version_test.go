package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/versioncheck"
)

// fakeVersions is the daemon's checker, as the API sees it.
type fakeVersions struct {
	status  versioncheck.Status
	saveErr error
	sets    []bool
	asked   int
	askErr  error
}

func (f *fakeVersions) Status() versioncheck.Status { return f.status }

func (f *fakeVersions) SetEnabled(on bool) (versioncheck.Status, error) {
	if f.saveErr != nil {
		return f.status, f.saveErr
	}
	f.sets = append(f.sets, on)
	f.status.Enabled = on
	return f.status, nil
}

func (f *fakeVersions) CheckNow(context.Context) (versioncheck.Status, error) {
	f.asked++
	return f.status, f.askErr
}

func TestVersionStatus(t *testing.T) {
	checked := time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)
	published := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		in   versioncheck.Status
		want *semperv1.VersionStatus
	}{
		{"a newer release", versioncheck.Status{Version: "0.1.0", Release: true, Enabled: true, CheckedAt: checked,
			Newer: &versioncheck.Release{Tag: "v0.1.1", Version: "0.1.1", Name: "Semper 0.1.1", PublishedAt: published}},
			&semperv1.VersionStatus{Version: "0.1.0", ReleaseBuild: true, CheckEnabled: true, CheckedAt: ts(checked),
				Newer: &semperv1.NewRelease{Version: "0.1.1", Name: "Semper 0.1.1", Url: versioncheck.ReleasePage, PublishedAt: ts(published)}}},
		{"how to update it", versioncheck.Status{Version: "0.1.0", Release: true, Enabled: true, UpdateCommand: "semper update"},
			&semperv1.VersionStatus{Version: "0.1.0", ReleaseBuild: true, CheckEnabled: true, UpdateCommand: "semper update"}},
		{"current", versioncheck.Status{Version: "0.1.1", Release: true, Enabled: true, CheckedAt: checked},
			&semperv1.VersionStatus{Version: "0.1.1", ReleaseBuild: true, CheckEnabled: true, CheckedAt: ts(checked)}},
		{"not checked yet", versioncheck.Status{Version: "0.1.0", Release: true, Enabled: true},
			&semperv1.VersionStatus{Version: "0.1.0", ReleaseBuild: true, CheckEnabled: true}},
		{"a dev build", versioncheck.Status{Version: "dev", Enabled: true, WhyNot: versioncheck.WhyNotDev},
			&semperv1.VersionStatus{Version: "dev", CheckEnabled: true, WhyNot: versioncheck.WhyNotDev}},
		{"switched off", versioncheck.Status{Version: "0.1.0", Release: true},
			&semperv1.VersionStatus{Version: "0.1.0", ReleaseBuild: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := &fakeVersions{status: tt.in}
			e := newEnv(t, time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) { o.Versions = v })
			res, err := e.client.GetVersionStatus(context.Background(), connect.NewRequest(&semperv1.GetVersionStatusRequest{}))
			if err != nil {
				t.Fatal(err)
			}
			if got := res.Msg.Status; got.String() != tt.want.String() {
				t.Errorf("status = %v\nwant     %v", got, tt.want)
			}
		})
	}
}

func TestSetVersionCheck(t *testing.T) {
	v := &fakeVersions{status: versioncheck.Status{Version: "0.1.0", Release: true, Enabled: true}}
	e := newEnv(t, time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) { o.Versions = v })
	ctx := context.Background()
	res, err := e.client.SetVersionCheck(ctx, connect.NewRequest(&semperv1.SetVersionCheckRequest{Enabled: false}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Msg.Status.CheckEnabled || len(v.sets) != 1 || v.sets[0] {
		t.Errorf("status = %v, sets = %v: want off", res.Msg.Status, v.sets)
	}
	v.saveErr = errors.New("write config: disk full")
	_, err = e.client.SetVersionCheck(ctx, connect.NewRequest(&semperv1.SetVersionCheckRequest{Enabled: true}))
	if connect.CodeOf(err) != connect.CodeInternal {
		t.Errorf("a failed save = %v, want internal", err)
	}
}

func TestCheckVersion(t *testing.T) {
	v := &fakeVersions{status: versioncheck.Status{Version: "0.1.0", Release: true, Enabled: true,
		Newer: &versioncheck.Release{Tag: "v0.1.1", Version: "0.1.1"}}}
	e := newEnv(t, time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) { o.Versions = v })
	ctx := context.Background()
	res, err := e.client.CheckVersion(ctx, connect.NewRequest(&semperv1.CheckVersionRequest{}))
	if err != nil || v.asked != 1 || res.Msg.Status.GetNewer().GetVersion() != "0.1.1" {
		t.Fatalf("CheckVersion = %v, %v after %d checks", res, err, v.asked)
	}
	for _, tt := range []struct {
		err  error
		want string
	}{
		{errors.New("dial tcp: no route to host"), "GitHub did not answer. Check your connection, then try again."},
		{versioncheck.ErrRateLimited, "GitHub asked Semper to wait. Try again in an hour."},
		{versioncheck.ErrNoRelease, "GitHub has no release of Semper to compare with."},
	} {
		v.askErr = tt.err
		_, err := e.client.CheckVersion(ctx, connect.NewRequest(&semperv1.CheckVersionRequest{}))
		var ce *connect.Error
		if !errors.As(err, &ce) || ce.Code() != connect.CodeUnavailable || ce.Message() != tt.want {
			t.Errorf("%v: %v, want %q", tt.err, err, tt.want)
		}
	}
}

func TestVersionWithoutAChecker(t *testing.T) {
	e := newEnv(t, time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC), nil)
	ctx := context.Background()
	if _, err := e.client.GetVersionStatus(ctx, connect.NewRequest(&semperv1.GetVersionStatusRequest{})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("GetVersionStatus = %v, want unimplemented", err)
	}
	if _, err := e.client.SetVersionCheck(ctx, connect.NewRequest(&semperv1.SetVersionCheckRequest{Enabled: true})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("SetVersionCheck = %v, want unimplemented", err)
	}
	if _, err := e.client.CheckVersion(ctx, connect.NewRequest(&semperv1.CheckVersionRequest{})); connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("CheckVersion = %v, want unimplemented", err)
	}
}
