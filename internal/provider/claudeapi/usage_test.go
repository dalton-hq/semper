package claudeapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/secrets"
	"github.com/dalton-hq/semper/internal/usage"
)

func TestEveryCallIsCountedUnderItsToolAndRoute(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`{}`)) }))
	defer srv.Close()
	m := usage.NewMeter(time.Now)
	c, err := NewClient("sk-ant-test-key-0000", Options{BaseURL: srv.URL, Policy: Policy{AllowLoopback: true}, Registry: secrets.NewRegistry(),
		Usage: usage.Counter{Meter: m, Tool: "claude", Routes: []string{"GET /v1/sessions/{id}"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Do(context.Background(), http.MethodGet, "/v1/sessions/sesn_01", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Do(context.Background(), http.MethodGet, "/v1/other", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, n := range m.Snapshot() {
		if n.Tool != "claude" {
			t.Errorf("counted under %q", n.Tool)
		}
		got[n.Key] = n.N
	}
	if got["GET /v1/sessions/{id}"] != 1 || got["GET /v1/other"] != 1 || len(got) != 2 {
		t.Errorf("counts = %v", got)
	}
}
