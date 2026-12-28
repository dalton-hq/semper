package versioncheck

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/usage"
)

func TestUsageIsTheOneRequest(t *testing.T) {
	tool := Usage("0.1.0")
	if err := tool.Check(); err != nil {
		t.Fatal(err)
	}
	if len(tool.Hosts) != 1 || tool.Hosts[0].Host != Host {
		t.Errorf("hosts %+v, the policy allows %s only", tool.Hosts, Host)
	}
	if len(tool.Reads) != 1 || tool.Reads[0].Key != "GET "+LatestPath || len(tool.Writes) != 0 {
		t.Errorf("calls %+v, want the one GET", tool.Reads)
	}
	got := map[string]string{}
	for _, h := range tool.Identity {
		got[h.Name] = h.Value
	}
	if got["User-Agent"] != "semper/0.1.0" || got["Accept"] != accept || len(got) != 2 {
		t.Errorf("identity %v", got)
	}
	// The policy itself allows exactly these headers.
	req, _ := http.NewRequest(http.MethodGet, LatestURL, nil)
	for k, v := range got {
		req.Header.Set(k, v)
	}
	if err := (Policy{}).Check(req); err != nil {
		t.Errorf("the declared request does not pass the policy: %v", err)
	}
	for _, w := range []string{usage.Duration(DefaultFirstDelay), usage.Every(DefaultEvery)} {
		if !contains(tool.Reads[0].When, w) {
			t.Errorf("%q does not say %q", tool.Reads[0].When, w)
		}
	}
}

func TestTheCheckIsCounted(t *testing.T) {
	f := newFakeGitHub(t, func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(releaseJSON)) })
	m := usage.NewMeter(time.Now)
	c, err := NewClient(ClientOptions{URL: f.srv.URL + LatestPath, Policy: Policy{AllowLoopback: true}, Meter: m})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c.Latest(context.Background())
	snap := m.Snapshot()
	if len(snap) != 1 || snap[0].Tool != UsageTool || snap[0].Key != "GET "+LatestPath || snap[0].N != 1 {
		t.Errorf("counts = %+v", snap)
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
