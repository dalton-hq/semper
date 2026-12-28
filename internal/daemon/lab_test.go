package daemon

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/provider"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/usage"
)

const labWords = "Lab mode: this is a scratch Semper in /tmp/lab, not your real Semper."

// Lab mode (DECISIONS 235) is logged once when the daemon starts, and the
// app reads it in the server's info and on the Usage page.
func TestLabModeIsLoggedOnceAndShown(t *testing.T) {
	dlog := &syncLog{}
	r := start(t, shortDir(t), func(o *Options) {
		o.Logger = slog.New(slog.NewTextHandler(dlog, &slog.HandlerOptions{Level: slog.LevelWarn}))
		o.Lab = labWords
	})
	client := apiClient(r, signIn(t, r))
	info, err := client.GetServerInfo(context.Background(), connect.NewRequest(&semperv1.GetServerInfoRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if info.Msg.Lab != labWords {
		t.Errorf("server info lab = %q", info.Msg.Lab)
	}
	u, err := client.GetUsage(context.Background(), connect.NewRequest(&semperv1.GetUsageRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if u.Msg.Lab != labWords {
		t.Errorf("usage lab = %q", u.Msg.Lab)
	}
	if n := strings.Count(dlog.String(), "scratch Semper"); n != 1 {
		t.Errorf("lab mode logged %d times, want once: %s", n, dlog.String())
	}
}

// Outside the lab, nothing says lab.
func TestNoLabModeSaysNothing(t *testing.T) {
	r := start(t, shortDir(t), nil)
	client := apiClient(r, signIn(t, r))
	info, err := client.GetServerInfo(context.Background(), connect.NewRequest(&semperv1.GetServerInfoRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if info.Msg.Lab != "" {
		t.Errorf("lab = %q outside the lab", info.Msg.Lab)
	}
}

// In lab mode the address's certificate comes from the ACME directory the
// lab names, checked with the lab's roots: the relay's tunnel listens, then
// Semper asks the lab's ACME server, never Let's Encrypt.
func TestTheRelayAsksTheLabsACME(t *testing.T) {
	rl := startRelay(t)
	var mu sync.Mutex
	var paths []string
	acme := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"type":"urn:ietf:params:acme:error:malformed","detail":"the lab's ACME stops here"}`))
	}))
	acme.TLS = rl.ca.ServerConfig("localhost")
	acme.StartTLS()
	t.Cleanup(acme.Close)
	dir := "https://localhost:" + strings.TrimPrefix(acme.URL, "https://127.0.0.1:") + "/dir"

	cstore := NewMemMCPConnectorStore(MCPConnectorSettings{On: []provider.ID{mcpconn.DuetID}, RelayDomain: relayDomain})
	r := start(t, shortDir(t), func(o *Options) {
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: freePort(t)}, ""),
			Connector: &MCPConnectorOptions{Store: cstore,
				Relay: &RelayOptions{Dial: rl.dial, RootCAs: rl.ca.Pool(), ACME: dir, ACMERoots: rl.ca.Pool(),
					MinBackoff: 20 * time.Millisecond, MaxBackoff: 200 * time.Millisecond, CertRetry: 50 * time.Millisecond}}}
	})
	client := apiClient(r, signIn(t, r))
	waitStatus(t, "Semper asks the lab's ACME directory", func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, p := range paths {
			if p == "/dir" {
				return true
			}
		}
		return false
	})
	// Pebble said no: the setup says so in words, as with Let's Encrypt.
	waitStatus(t, "the failure is said", func() bool {
		st := relaySetup(t, client, "claude-duet", false)
		return st.Relay.State == "degraded" && st.Relay.Words != ""
	})
}

// TestUsageNamesThisSempersHomeKeychainAndHooksPort: a Semper started with
// another home, keychain service and hooks port names those on Settings,
// Usage, never ~/.semper, "semper" or 7727 (DECISIONS 234, 272).
func TestUsageNamesThisSempersHomeKeychainAndHooksPort(t *testing.T) {
	r := start(t, shortDir(t), func(o *Options) {
		o.UsageWhere = usage.Where{Home: "~/.semper-lab", Keychain: "semper@/Users/me/.semper-lab", ClaudeDir: "~/.semper-lab/claude"}
		o.Hooks = &HooksOptions{Store: NewMemHooksStore(nil, nil), Port: 47727} // no webhook hook: the door stays closed
	})
	client := apiClient(r, signIn(t, r))
	u, err := client.GetUsage(context.Background(), connect.NewRequest(&semperv1.GetUsageRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := protojson.Marshal(u.Msg)
	if err != nil {
		t.Fatal(err)
	}
	page := string(raw)
	for _, stale := range []string{`"~/.semper"`, `"~/.semper/`, `"service":"semper"`, "127.0.0.1:7727", `"~/.claude`} {
		if strings.Contains(page, stale) {
			t.Errorf("Usage still names %s", stale)
		}
	}
	for _, want := range []string{`"~/.semper-lab/semper.db"`, `"service":"semper@/Users/me/.semper-lab"`, "127.0.0.1:47727/hooks/", `"~/.semper-lab/claude"`} {
		if !strings.Contains(page, want) {
			t.Errorf("Usage lacks %s", want)
		}
	}
}
