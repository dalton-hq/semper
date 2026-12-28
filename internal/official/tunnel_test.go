package official

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider/connector"
)

// Only a quick tunnel's own address counts: one name under trycloudflare.com,
// https, no port.
func TestTunnelBase(t *testing.T) {
	for _, tc := range []struct{ host, want string }{
		{"brave-otter.trycloudflare.com", "https://brave-otter.trycloudflare.com"},
		{"Brave-Otter.TryCloudflare.com", "https://brave-otter.trycloudflare.com"},
		{"trycloudflare.com", ""},
		{"a.b.trycloudflare.com", ""},
		{"brave-otter.trycloudflare.com.evil.example", ""},
		{"brave-otter.example.com", ""},
		{"brave-otter.trycloudflare.com:8443", ""},
		{"-x.trycloudflare.com", ""},
		{"", ""},
	} {
		if got := TunnelBase(tc.host); got != tc.want {
			t.Errorf("TunnelBase(%q) = %q, want %q", tc.host, got, tc.want)
		}
	}
}

// Check the door through Semper's own tunnel: its words name the tunnel,
// and it calls only a quick tunnel's address.
func TestCheckTunnelDoor(t *testing.T) {
	h := newHarness(t, Limits{})
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	const base = "https://brave-otter.trycloudflare.com"
	tunnel := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(CheckHeader, r.Header.Get(CheckHeader))
		_ = json.NewEncoder(w).Encode(map[string]string{"resource": base + strings.TrimPrefix(r.URL.Path, "/.well-known/oauth-protected-resource")})
	}))
	defer tunnel.Close()
	tr := tunnel.Client().Transport.(*http.Transport).Clone()
	var dialed []string
	tr.DialContext = func(ctx context.Context, network, addr string) (netConn, error) {
		dialed = append(dialed, addr)
		return (&netDialer{}).DialContext(ctx, network, tunnel.Listener.Addr().String())
	}
	tr.TLSClientConfig.ServerName = "example.com"
	client := &http.Client{Transport: tr}

	got := CheckTunnelDoor(context.Background(), client, base, connector.Duet, h.srv.NewCheck(), now)
	if !got.OK || got.Words != "The door answers at "+base+"/mcp/duet. Semper checked through its Cloudflare tunnel, the same way Claude Duet reaches it." {
		t.Errorf("door: %+v", got)
	}
	dialed = nil
	for _, b := range []string{"", "https://tunnel.example.org", "https://brave-otter.trycloudflare.com:8443", "http://brave-otter.trycloudflare.com"} {
		if got := CheckTunnelDoor(context.Background(), client, b, connector.Duet, "n", now); got.OK {
			t.Errorf("checked %q", b)
		}
	}
	if len(dialed) != 0 {
		t.Errorf("dialed %v for addresses that are not a quick tunnel's", dialed)
	}
}
