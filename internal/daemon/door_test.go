package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/portholder"
	"github.com/dalton-hq/semper/internal/provider"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
	cftunnel "github.com/dalton-hq/semper/internal/tunnel"
)

// somebodyOn is another user's server on port: it counts what reaches it.
func somebodyOn(t *testing.T, port int) *atomic.Int32 {
	t.Helper()
	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	var heard atomic.Int32
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		heard.Add(1)
		io.WriteString(w, "Sign in to Semper")
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return &heard
}

func otherUser(context.Context, int) portholder.Holder {
	return portholder.Holder{Known: true, User: "sam"}
}

// toSocket is the public end of Semper's own tunnel: like cloudflared, it
// sends each call to where the configuration in home says.
func toSocket(t *testing.T, home string) *httptest.Server {
	t.Helper()
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(home, cftunnel.SocketFile))
	}}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conf, _ := os.ReadFile(filepath.Join(home, cftunnel.ConfigFile))
		if !strings.Contains(string(conf), "unix:"+filepath.Join(home, cftunnel.SocketFile)) {
			t.Errorf("cloudflared is told: %s", conf)
		}
		out := r.Clone(r.Context())
		out.URL.Scheme, out.URL.Host, out.RequestURI = "http", "semper", ""
		res, err := tr.RoundTrip(out)
		if err != nil {
			http.Error(w, "nobody there", http.StatusBadGateway)
			return
		}
		defer res.Body.Close()
		for k, v := range res.Header {
			w.Header()[k] = v
		}
		w.WriteHeader(res.StatusCode)
		io.Copy(w, res.Body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestSecurityTheTunnelNeedsNoPort: another user took the door's port before
// Semper started. Semper's own tunnel leads to a socket only the person can
// open, so agents reach Semper, that user hears nothing, and Semper asks for
// nothing. With the person's own Funnel as the door it says who has the port
// and how to turn the Funnel off. Once Semper quits, the tunnel it leaves
// running leads to no one (DECISIONS 374).
func TestSecurityTheTunnelNeedsNoPort(t *testing.T) {
	port, home := freePort(t), shortDir(t)
	heard := somebodyOn(t, port)
	f := newFakeCloudflared(t, "up:"+tunnelHost)
	public := toSocket(t, home)
	r := start(t, shortDir(t), func(o *Options) {
		o.PortHolder = otherUser
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: port}, ""),
			Connector: &MCPConnectorOptions{Store: NewMemMCPConnectorStore(MCPConnectorSettings{On: []provider.ID{mcpconn.DuetID}, Door: "tunnel"}),
				DoorClient: toServer(public), Relay: noDial(t), Tunnel: tunnelOpts(home, f)}}
	})
	client := apiClient(r, signIn(t, r))
	st := waitTunnel(t, client, "claude-duet", "ready")
	if st.ListenError != "" {
		t.Errorf("a door that works says %q", st.ListenError)
	}
	if fi, err := os.Stat(filepath.Join(home, cftunnel.SocketFile)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the door's socket: %v %v, want mode 0600", fi, err)
	}
	if n := heard.Load(); n != 0 {
		t.Errorf("the other user heard %d calls", n)
	}

	res, err := client.SetConnectorDoor(context.Background(), connect.NewRequest(&semperv1.SetConnectorDoorRequest{Provider: "claude-duet", Door: "funnel"}))
	if err != nil {
		t.Fatal(err)
	}
	words := res.Msg.Setup.ListenError
	for _, want := range []string{"Another user of this computer (sam) has port", "tailscale funnel --https=443 off", "remove this platform's connections"} {
		if !strings.Contains(words, want) {
			t.Errorf("the Funnel door says %q, want %q in it", words, want)
		}
	}

	r.stop(t)
	if _, err := os.Stat(filepath.Join(home, cftunnel.SocketFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the socket stays after Semper quit: %v", err)
	}
	gone, err := toServer(public).Get(tunnelBase + "/mcp/duet")
	if err != nil {
		t.Fatal(err)
	}
	gone.Body.Close()
	if gone.StatusCode != http.StatusBadGateway || heard.Load() != 0 {
		t.Errorf("with Semper closed the tunnel answers %d, and the other user heard %d calls", gone.StatusCode, heard.Load())
	}
}

// TestTheDoorTakesItsPortBack: a program of the person's own had the door's
// port. Semper names it, and takes the port once it is free.
func TestTheDoorTakesItsPortBack(t *testing.T) {
	port := freePort(t)
	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	r := start(t, shortDir(t), func(o *Options) {
		o.PortHolder = func(context.Context, int) portholder.Holder {
			return portholder.Holder{Known: true, Mine: true, Program: "node", Pid: 4242}
		}
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: port}, ""),
			Connector: &MCPConnectorOptions{Store: NewMemMCPConnectorStore(MCPConnectorSettings{On: []provider.ID{mcpconn.DuetID}, Door: "funnel"})}}
	})
	client := apiClient(r, signIn(t, r))
	if st := relaySetup(t, client, "claude-duet", false); !strings.HasPrefix(st.ListenError, fmt.Sprintf("node (pid 4242) has port %d ", port)) {
		t.Errorf("a taken door says %q", st.ListenError)
	}
	ln.Close()
	ctx := context.Background()
	if _, err := client.TurnOffConnector(ctx, connect.NewRequest(&semperv1.TurnOffConnectorRequest{Provider: "claude-duet"})); err != nil {
		t.Fatal(err)
	}
	if _, err := client.TurnOnConnector(ctx, connect.NewRequest(&semperv1.TurnOnConnectorRequest{Provider: "claude-duet"})); err != nil {
		t.Fatal(err)
	}
	if st := relaySetup(t, client, "claude-duet", false); st.ListenError != "" {
		t.Errorf("with the port free: %q", st.ListenError)
	}
	for _, host := range []string{"127.0.0.1", "localhost"} {
		res, err := http.Get(fmt.Sprintf("http://%s:%d/mcp/duet", host, port))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusMethodNotAllowed && res.StatusCode != http.StatusUnauthorized {
			t.Errorf("the door at %s: %d", host, res.StatusCode)
		}
	}
}

// TestSecurityAnotherUserHasSempersPort: the start says whose page is there,
// and every browser signs in again, since that page could have taken a
// sign-in from a tab that asked for Semper.
func TestSecurityAnotherUserHasSempersPort(t *testing.T) {
	dir, port := shortDir(t), freePort(t)
	on := func(o *Options) { o.Port = port }
	r := start(t, dir, on)
	me := signIn(t, r)
	r.stop(t)

	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	err = Run(context.Background(), Options{DBPath: r.db, SocketPath: r.sock, Port: port, PortHolder: otherUser})
	if err == nil {
		t.Fatal("it started on a taken port")
	}
	for _, want := range []string{"Another user of this computer (sam) has this port", "is not Semper's", "address already in use", "--port"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q in it", err, want)
		}
	}
	ln.Close()

	r = start(t, dir, on)
	req, _ := http.NewRequest("GET", r.url+"/session", nil)
	for _, c := range me.Cookies() {
		req.AddCookie(c)
	}
	res, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("a sign-in from before still works: %d", res.StatusCode)
	}
}

// TestQuittingSaysWhatStillLeadsToThePort: the person's own Funnel keeps
// running when Semper quits, and Semper cannot turn it off. It says so.
func TestQuittingSaysWhatStillLeadsToThePort(t *testing.T) {
	for door, want := range map[string]string{"funnel": "tailscale funnel --https=443 off", "address": "stop the tunnel you run", "relay": ""} {
		var out syncBuffer
		r := start(t, shortDir(t), func(o *Options) {
			o.Logger = slog.New(slog.NewTextHandler(&out, nil))
			o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: freePort(t)}, ""),
				Connector: &MCPConnectorOptions{Relay: noDial(t), Store: NewMemMCPConnectorStore(MCPConnectorSettings{On: []provider.ID{mcpconn.DuetID}, Door: door, Address: "https://semper.example.com"})}}
		})
		r.stop(t)
		said := out.String()
		if want == "" {
			if strings.Contains(said, "still leads") {
				t.Errorf("%s: it says a door still leads somewhere:\n%s", door, said)
			}
			continue
		}
		if !strings.Contains(said, "still leads to port") || !strings.Contains(said, want) {
			t.Errorf("%s: quitting does not say %q", door, want)
		}
	}
}

// syncBuffer keeps what the daemon logs, safe to read while it runs.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// stop quits the daemon and waits for it; the test's own end may wait again.
func (r *running) stop(t *testing.T) {
	t.Helper()
	r.cancel()
	select {
	case err := <-r.errc:
		r.errc <- err
	case <-time.After(10 * time.Second):
		t.Fatal("daemon did not stop")
	}
}
