package official

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/usage"
)

// The person's own address (DECISIONS 281): only an https origin, a host
// and maybe a port, written one way. Anything else is refused with one
// sentence that says what to paste.
func TestNormalizeAddress(t *testing.T) {
	for _, tc := range []struct {
		in, want string
	}{
		{"https://brave-otter.trycloudflare.com", "https://brave-otter.trycloudflare.com"},
		{"  https://Brave-Otter.TryCloudflare.com/  ", "https://brave-otter.trycloudflare.com"},
		{"HTTPS://tunnel.example.org", "https://tunnel.example.org"},
		{"https://tunnel.example.org:8443", "https://tunnel.example.org:8443"},
		{"https://tunnel.example.org:8443/", "https://tunnel.example.org:8443"},
		{"https://tunnel.example.org:443", "https://tunnel.example.org"},
		{"https://tunnel.example.org.", "https://tunnel.example.org"},
		{"https://a-1.b2.example.org", "https://a-1.b2.example.org"},
	} {
		got, err := NormalizeAddress(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("NormalizeAddress(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
	for _, in := range []string{
		"",
		"   ",
		"brave-otter.trycloudflare.com",
		"http://brave-otter.trycloudflare.com",
		"ftp://brave-otter.trycloudflare.com",
		"https://",
		"https:brave-otter.trycloudflare.com",
		"https:///mcp",
		"https://brave-otter.trycloudflare.com/mcp/duet",
		"https://brave-otter.trycloudflare.com//",
		"https://brave-otter.trycloudflare.com/%2F",
		"https://brave-otter.trycloudflare.com/?a=1",
		"https://brave-otter.trycloudflare.com?",
		"https://brave-otter.trycloudflare.com#top",
		"https://brave-otter.trycloudflare.com#",
		"https://user@brave-otter.trycloudflare.com",
		"https://user:pass@brave-otter.trycloudflare.com",
		"https://brave-otter.trycloudflare.com:",
		"https://brave-otter.trycloudflare.com:0",
		"https://brave-otter.trycloudflare.com:65536",
		"https://brave-otter.trycloudflare.com:http",
		"https://localhost",
		"https://127.0.0.1",
		"https://127.0.0.1:7725",
		"https://[::1]:8443",
		"https://bra ve.trycloudflare.com",
		"https://exämple.org",
		"https://-brave.trycloudflare.com",
		"https://brave-.trycloudflare.com",
		"https://brave..trycloudflare.com",
		"https://brave_otter.trycloudflare.com",
		"https://" + strings.Repeat("a", 64) + ".example.org",
		"https://" + strings.Repeat("abcdefghi.", 26) + "org",
		"javascript:alert(1)",
		"https://brave-otter.trycloudflare.com\\@evil.example",
	} {
		got, err := NormalizeAddress(in)
		if err == nil {
			t.Errorf("NormalizeAddress(%q) = %q, want a refusal", in, got)
			continue
		}
		if err.Error() != AddressWords {
			t.Errorf("NormalizeAddress(%q) says %q, want %q", in, err, AddressWords)
		}
	}
	if strings.Contains(AddressWords, ". ") || !strings.HasSuffix(AddressWords, ".") || !strings.Contains(AddressWords, "https://") ||
		strings.ContainsRune(AddressWords, '—') {
		t.Errorf("the refusal is one plain sentence that says what to paste: %q", AddressWords)
	}
}

// Through the person's own address, the check goes out to the internet, to
// whatever runs the address (a tunnel), and back to this very door. It calls
// only that address, as Semper wrote it down, and nothing else.
func TestCheckAddressDoorGoesThroughTheTunnel(t *testing.T) {
	h := newHarness(t, Limits{})
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	// via reaches srv whatever the address, and keeps each address dialed.
	via := func(srv *httptest.Server) (*http.Client, *[]string) {
		tr := srv.Client().Transport.(*http.Transport).Clone()
		target := srv.Listener.Addr().String()
		dialed := &[]string{}
		tr.DialContext = func(ctx context.Context, network, addr string) (netConn, error) {
			*dialed = append(*dialed, addr)
			return (&netDialer{}).DialContext(ctx, network, target)
		}
		tr.TLSClientConfig.ServerName = "example.com"
		return &http.Client{Transport: tr}, dialed
	}
	for _, base := range []string{"https://brave-otter.trycloudflare.com", "https://tunnel.example.org:8443"} {
		t.Run(base, func(t *testing.T) {
			resource := func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]string{"resource": base + r.URL.Path[len("/.well-known/oauth-protected-resource"):]})
			}
			// The tunnel: TLS ends there, and it hands this door the request.
			tunnel := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get(CheckHeader) != "" {
					w.Header().Set(CheckHeader, r.Header.Get(CheckHeader))
				}
				resource(w, r)
			}))
			defer tunnel.Close()
			client, dialed := via(tunnel)

			got := CheckAddressDoor(context.Background(), client, base, connector.Duet, h.srv.NewCheck(), now)
			if !got.OK || !strings.Contains(got.Words, base+"/mcp/duet") || !strings.Contains(got.Words, "through your own address") ||
				!strings.Contains(got.Words, "Claude Duet") || strings.Contains(got.Words, "tailnet") || strings.Contains(got.Words, "relay") {
				t.Errorf("door: %+v", got)
			}
			host := strings.TrimPrefix(base, "https://")
			if !strings.Contains(host, ":") {
				host += ":443"
			}
			if len(*dialed) != 1 || (*dialed)[0] != host {
				t.Errorf("dialed %v, want only %s", *dialed, host)
			}

			// Only the address as Semper wrote it down: nothing else is called.
			*dialed = nil
			for _, b := range []string{"", "http://brave-otter.trycloudflare.com", "https://brave-otter.trycloudflare.com/x",
				"https://user@brave-otter.trycloudflare.com", "https://Brave-Otter.trycloudflare.com", "https://brave-otter.trycloudflare.com:443",
				"https://127.0.0.1:7725", "https://brave-otter.trycloudflare.com?x"} {
				if got := CheckAddressDoor(context.Background(), client, b, connector.Duet, "n", now); got.OK {
					t.Errorf("checked %q", b)
				}
			}
			if len(*dialed) != 0 {
				t.Errorf("dialed %v for addresses Semper would not keep", *dialed)
			}

			// Something else answers there, such as a tunnel pointed elsewhere: not this Semper.
			stranger := httptest.NewTLSServer(http.HandlerFunc(resource))
			defer stranger.Close()
			other, _ := via(stranger)
			if got := CheckAddressDoor(context.Background(), other, base, connector.Duet, "n", now); got.OK || !strings.Contains(got.Words, "not this Semper") {
				t.Errorf("stranger: %+v", got)
			}
		})
	}
	offline := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") })}
	if got := CheckAddressDoor(context.Background(), offline, "https://brave-otter.trycloudflare.com", connector.Duet, "n", now); got.OK ||
		!strings.Contains(got.Words, "tunnel") {
		t.Errorf("offline: %+v", got)
	}
}

// Usage says the person's own address plainly, next to Funnel's lines:
// what Semper calls there, that it runs nothing, and that whatever runs the
// address ends TLS and can read the connector's traffic.
func TestConnectorUsageSaysTheOwnAddressHonestly(t *testing.T) {
	for _, p := range connector.OAuthPlatforms() {
		tool := ConnectorUsage(p, 7725, "0.1.0")
		if !tool.Keys()[AddressDoorCheckCall] {
			t.Errorf("%s: no read for the address door check", p.Slug)
		}
		var host *usage.Host
		for i := range tool.Hosts {
			if tool.Hosts[i].Host == "<your own address>" {
				host = &tool.Hosts[i]
			}
		}
		if host == nil || !strings.Contains(host.What, "can read") || !strings.Contains(host.What, "TLS") || !strings.Contains(host.What, "No credential, no redirect") {
			t.Errorf("%s: the address's host line: %+v", p.Slug, host)
		}
		never := false
		for _, n := range tool.Never {
			if strings.Contains(n.Key, "your own address") && strings.Contains(n.Why, "You run it") {
				never = true
			}
			// Semper runs cloudflared for its own tunnel (DECISIONS 282): Never must not say otherwise.
			if strings.Contains(n.Key, "cloudflared") {
				t.Errorf("%s: Never says Semper does not run cloudflared: %+v", p.Slug, n)
			}
		}
		if !never {
			t.Errorf("%s: Usage does not say Semper never runs the tunnel for your own address: %+v", p.Slug, tool.Never)
		}
		who := tool.Inbound[0].Who
		if !strings.Contains(who, AddressCommand(7725)) || !strings.Contains(who, "does not end on this computer") {
			t.Errorf("%s: the door's inbound line: %q", p.Slug, who)
		}
		if !strings.Contains(tool.Connects, "your own address") {
			t.Errorf("%s: connects: %q", p.Slug, tool.Connects)
		}
	}
	if AddressCommand(7725) != "cloudflared tunnel --url http://127.0.0.1:7725" || AddressCommand(17725) != "cloudflared tunnel --url http://127.0.0.1:17725" {
		t.Errorf("command %q", AddressCommand(7725))
	}
}

// The address door check counts under the platform it checks.
func TestTheAddressDoorCheckCountsUnderItsPlatform(t *testing.T) {
	m := usage.NewMeter(time.Now)
	prev := usage.Default
	usage.Default = m
	t.Cleanup(func() { usage.Default = prev })
	CheckAddressDoor(context.Background(), &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("offline")
	})}, "https://brave-otter.trycloudflare.com", connector.Dots, "n", time.Now())
	if got := m.Snapshot(); len(got) != 1 || got[0].Tool != string(connector.DotsID) || got[0].Key != AddressDoorCheckCall {
		t.Fatalf("counted %+v", got)
	}
}
