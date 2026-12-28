package hermes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/poller"
	"github.com/dalton-hq/semper/internal/provider/endpoint"
	"github.com/dalton-hq/semper/internal/usage"
	"github.com/dalton-hq/semper/internal/usage/usagetest"
)

func TestUsageDeclaresEveryRouteAndNoOther(t *testing.T) {
	tool := Usage(poller.UsageCadence())
	if err := tool.Check(); err != nil {
		t.Fatal(err)
	}
	usagetest.CheckRoutes(t, ".", tool, []string{"/v1/", "/api/", "/health"})
	if tool.ID != string(ID) {
		t.Errorf("id %q", tool.ID)
	}
	if !strings.Contains(tool.Hosts[0].Host, DefaultURL) {
		t.Errorf("the host does not name the default address %s", DefaultURL)
	}
}

func TestUsageCadencesAreThePollers(t *testing.T) {
	tool := Usage(poller.UsageCadence())
	when := map[string]string{}
	for _, c := range tool.Reads {
		when[c.Key] = c.When
	}
	for k, w := range map[string]string{
		"GET /v1/models": usage.Every(poller.RosterEvery),
		"GET /api/jobs":  usage.Every(jobsEvery),
		"GET /health":    usage.Every(poller.VersionEvery),
	} {
		if !strings.Contains(when[k], w) {
			t.Errorf("%s: %q does not say %q", k, when[k], w)
		}
	}
}

// Every call the adapter makes against the mock is counted under a declared
// route: none is "not described yet".
func TestEveryCallCountsUnderADeclaredRoute(t *testing.T) {
	m := usage.NewMeter(time.Now)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`{}`)) }))
	defer srv.Close()
	ep, err := endpoint.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	c := NewClient(ep, "hermes-test-key-0000", nil)
	c.count.Meter = m
	var models struct{}
	if err := c.do(context.Background(), "GET", "/v1/models", nil, nil, "", &models); err != nil {
		t.Fatal(err)
	}
	_ = c.do(context.Background(), "GET", "/v1/runs/run_123", nil, nil, "", nil)
	_ = c.do(context.Background(), "POST", "/v1/runs/run_123/stop", nil, nil, "", nil)
	keys := tool(t).Keys()
	for _, n := range m.Snapshot() {
		if n.Tool != string(ID) {
			t.Errorf("counted under %q", n.Tool)
		}
		if !keys[n.Key] {
			t.Errorf("%s is counted and not declared", n.Key)
		}
	}
	if len(m.Snapshot()) != 3 {
		t.Errorf("counts = %+v, want three routes", m.Snapshot())
	}
}

func tool(t *testing.T) usage.Tool { t.Helper(); return Usage(poller.UsageCadence()) }
