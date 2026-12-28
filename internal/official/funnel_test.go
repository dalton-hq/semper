package official

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider/connector"
)

const runningStatus = `{"BackendState":"Running","Self":{"DNSName":"mac.tail1234.ts.net."}}`

func TestDetectFunnelReadsWhatFunnelCarries(t *testing.T) {
	served := func(proxy string, funnel bool) string {
		return fmt.Sprintf(`{"TCP":{"443":{"HTTPS":true}},"Web":{"mac.tail1234.ts.net:443":{"Handlers":{"/":{"Proxy":%q}}}},"AllowFunnel":{"mac.tail1234.ts.net:443":%v}}`, proxy, funnel)
	}
	tests := []struct {
		name, funnel string
		public, tail bool
		problem      string
	}{
		{"on", served("http://127.0.0.1:7725", true), true, false, ""},
		{"on, by localhost", served("http://localhost:7725", true), true, false, ""},
		{"on, short form", served("127.0.0.1:7725", true), true, false, ""},
		{"on, to the private socket", served("unix:/home/sam/.semper/door.sock", true), true, false, ""},
		{"on, to another socket", served("unix:/tmp/door.sock", true), false, false, "something else"},
		{"tailnet only", served("http://127.0.0.1:7725", false), false, true, "tailnet only"},
		{"another port", served("http://127.0.0.1:3000", true), false, false, "something else"},
		{"another machine", served("http://10.0.0.5:7725", true), false, false, "something else"},
		{"off", `{}`, false, false, "Funnel is off"},
		{"an old Tailscale", `nope`, false, false, "did not say"},
	}
	for _, tt := range tests {
		var ran []string
		run := func(_ context.Context, name string, args ...string) ([]byte, error) {
			ran = append(ran, strings.Join(append([]string{name}, args...), " "))
			if args[0] == "status" {
				return []byte(runningStatus), nil
			}
			return []byte(tt.funnel), nil
		}
		got := DetectFunnel(context.Background(), "tailscale", run, 7725, "/home/sam/.semper/door.sock")
		if got.Public != tt.public || got.TailnetOnly != tt.tail || !strings.Contains(got.Problem, tt.problem) || (tt.problem == "") != (got.Problem == "") {
			t.Errorf("%s: %+v", tt.name, got)
		}
		// It only reads: never serve, never funnel on or off.
		if strings.Join(ran, "; ") != "tailscale status --json; tailscale funnel status --json" {
			t.Errorf("%s ran %v", tt.name, ran)
		}
		if tt.public && got.PublicBase() != "https://mac.tail1234.ts.net" {
			t.Errorf("%s: base %q", tt.name, got.PublicBase())
		}
		if !tt.public && got.PublicBase() != "" {
			t.Errorf("%s: no public base while Funnel does not carry Semper", tt.name)
		}
	}
	// Signed out: it does not ask Funnel at all.
	var ran []string
	DetectFunnel(context.Background(), "tailscale", func(_ context.Context, name string, args ...string) ([]byte, error) {
		ran = append(ran, strings.Join(args, " "))
		return []byte(`{"BackendState":"NeedsLogin"}`), nil
	}, 7725, "")
	if len(ran) != 1 {
		t.Errorf("signed out ran %v", ran)
	}
	if FunnelCommand(7725) != "tailscale funnel --bg 7725" {
		t.Error(FunnelCommand(7725))
	}
}

func TestCheckDoorKnowsItsOwnServer(t *testing.T) {
	h := newHarness(t, Limits{})
	now := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	const base = "https://mac.tail1.ts.net"
	// The door, as Funnel would carry it, behind TLS.
	door := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(CheckHeader) != "" {
			w.Header().Set(CheckHeader, r.Header.Get(CheckHeader))
		}
		json.NewEncoder(w).Encode(map[string]string{"resource": base + r.URL.Path[len("/.well-known/oauth-protected-resource"):]})
	}))
	defer door.Close()
	stranger := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"resource": base + "/mcp/dots"})
	}))
	defer stranger.Close()
	via := func(srv *httptest.Server) *http.Client {
		c := srv.Client()
		tr := c.Transport.(*http.Transport).Clone()
		target := srv.Listener.Addr().String()
		dial := tr.DialContext
		if dial == nil {
			dial = (&netDialer{}).DialContext
		}
		tr.DialContext = func(ctx context.Context, network, _ string) (netConn, error) { return dial(ctx, network, target) }
		tr.TLSClientConfig.ServerName = "example.com"
		return &http.Client{Transport: tr}
	}
	got := CheckDoor(context.Background(), via(door), base, connector.Dots, h.srv.NewCheck(), now)
	if !got.OK || !strings.Contains(got.Words, base+"/mcp/dots") || !strings.Contains(got.Words, "ChatGPT connecting") {
		t.Errorf("door: %+v", got)
	}
	if got := CheckDoor(context.Background(), via(stranger), base, connector.Dots, "nonce", now); got.OK || !strings.Contains(got.Words, "not this Semper") {
		t.Errorf("stranger: %+v", got)
	}
	for _, b := range []string{"", "http://mac.tail1.ts.net", "https://evil.example", "https://mac.tail1.ts.net/x", "https://mac.tail1.ts.net:8443",
		"https://user@mac.tail1.ts.net", "https://mac.tail1.ts.net?x=1"} {
		if got := CheckDoor(context.Background(), via(door), b, connector.Dots, "n", now); got.OK {
			t.Errorf("checked %q", b)
		}
	}
}

// Through the relay, the check goes out to the internet and back through
// the relay to this very door: a true end-to-end check. It calls only this
// Semper's own name on the relay.
func TestCheckRelayDoorGoesThroughTheRelay(t *testing.T) {
	h := newHarness(t, Limits{})
	now := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	const base = "https://abcdefghijklmnopqrst.relay.example"
	door := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(CheckHeader) != "" {
			w.Header().Set(CheckHeader, r.Header.Get(CheckHeader))
		}
		json.NewEncoder(w).Encode(map[string]string{"resource": base + r.URL.Path[len("/.well-known/oauth-protected-resource"):]})
	}))
	defer door.Close()
	c := door.Client()
	tr := c.Transport.(*http.Transport).Clone()
	target := door.Listener.Addr().String()
	var dialed []string
	tr.DialContext = func(ctx context.Context, network, addr string) (netConn, error) {
		dialed = append(dialed, addr)
		return (&netDialer{}).DialContext(ctx, network, target)
	}
	tr.TLSClientConfig.ServerName = "example.com"
	client := &http.Client{Transport: tr}
	got := CheckRelayDoor(context.Background(), client, base, "relay.example", connector.Duet, h.srv.NewCheck(), now)
	if !got.OK || !strings.Contains(got.Words, base+"/mcp/duet") || !strings.Contains(got.Words, "through the Semper relay") || strings.Contains(got.Words, "tailnet") {
		t.Errorf("door: %+v", got)
	}
	if len(dialed) != 1 || dialed[0] != "abcdefghijklmnopqrst.relay.example:443" {
		t.Errorf("dialed %v", dialed)
	}
	for _, b := range []string{"", "http://abcdefghijklmnopqrst.relay.example", "https://mac.tail1.ts.net", "https://connect.relay.example",
		"https://abcdefghijklmnopqrst.relay.example.evil.org", "https://abcdefghijklmnopqrst.relay.example/x", "https://abcdefghijklmnopqrst.relay.example:8443"} {
		if got := CheckRelayDoor(context.Background(), client, b, "relay.example", connector.Duet, "n", now); got.OK {
			t.Errorf("checked %q", b)
		}
	}
	offline := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") })}
	if got := CheckRelayDoor(context.Background(), offline, base, "relay.example", connector.Duet, "n", now); got.OK || !strings.Contains(got.Words, "Semper relay") {
		t.Errorf("offline: %+v", got)
	}
}

type (
	netDialer = net.Dialer
	netConn   = net.Conn
)
