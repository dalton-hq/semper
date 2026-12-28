package cli

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	connectrpc "connectrpc.com/connect"
	"github.com/zalando/go-keyring"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/lab"
)

// labHomeFor makes a lab home the way semper-lab up does: lab.json, the
// roots, and config.toml with the lab's own ports.
func labHomeFor(t *testing.T, ports config.Config) string {
	t.Helper()
	home := shortHome(t)
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	ca, err := lab.NewCA("Semper lab test root", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, lab.RootsName), ca.CertPEM(), 0o600); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(lab.File{ACME: "https://localhost:14000/dir", Roots: lab.RootsName})
	if err := os.WriteFile(filepath.Join(home, lab.FileName), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(config.File(home), ports); err != nil {
		t.Fatal(err)
	}
	return home
}

func freeTCP(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func labPorts(t *testing.T) config.Config {
	return config.Config{GrokBotOfficial: config.GrokBotOfficial{Port: freeTCP(t)}, Hooks: config.Hooks{Port: freeTCP(t)},
		Connector: config.Connector{RelayDomain: "relay.localhost"}}
}

// labDeps is a CLI run in a lab home: SEMPER_HOME and SEMPER_LAB.
func (c *cliRun) labDeps(home, sw string) Deps {
	d := c.deps(home)
	d.Getenv = func(k string) string {
		switch k {
		case "SEMPER_HOME":
			return home
		case "SEMPER_LAB":
			return sw
		}
		return ""
	}
	return d
}

// The lab scenario runs only in lab mode: make lab sets it up.
func TestTheLabScenarioNeedsLabMode(t *testing.T) {
	r := newCLIRun()
	err := Execute(context.Background(), []string{"serve", "--provider", "mock", "--scenario", "lab", "--port", "0"}, r.deps(shortHome(t)))
	if err == nil || !strings.Contains(err.Error(), "make lab") {
		t.Fatalf("err = %v, want a refusal that says make lab", err)
	}
}

// Lab mode runs only the lab scenario: never the real providers, never the
// demo.
func TestLabModeRunsOnlyTheLabScenario(t *testing.T) {
	keyring.MockInit()
	home := labHomeFor(t, labPorts(t))
	for _, args := range [][]string{
		{"serve", "--port", "0"},
		{"serve", "--provider", "mock", "--port", "0"},
		{"serve", "--provider", "mock", "--scenario", "demo", "--port", "0"},
	} {
		r := newCLIRun()
		err := Execute(context.Background(), args, r.labDeps(home, home))
		if err == nil || !strings.Contains(err.Error(), "--scenario lab") {
			t.Errorf("%v: err = %v, want a refusal", args, err)
		}
	}
}

// A guard that fails stops serve with its words: lab mode is never on by
// half, and never quietly off once asked for.
func TestABadLabSwitchStopsServe(t *testing.T) {
	home := labHomeFor(t, labPorts(t))
	r := newCLIRun()
	err := Execute(context.Background(), []string{"serve", "--provider", "mock", "--scenario", "lab", "--port", "0"}, r.labDeps(home, "1"))
	if err == nil || !strings.Contains(err.Error(), "SEMPER_LAB") {
		t.Fatalf("err = %v, want the guard's words", err)
	}
}

// The lab never takes the real Semper's ports, 7724 to 7727.
func TestTheLabNeverTakesTheRealPorts(t *testing.T) {
	keyring.MockInit()
	free := labPorts(t)
	noDoorPort := free
	noDoorPort.GrokBotOfficial.Port = 0
	noHooksPort := free
	noHooksPort.Hooks.Port = 0
	cases := []struct {
		name string
		cfg  config.Config
		args []string
	}{
		{"the app's port", free, []string{"--port", "7724"}},
		{"the device door's", free, []string{"--port", "0", "--device-port", "7726"}},
		{"the device door's, unset", free, []string{"--port", "0", "--device-port", "0"}},
		{"the connector's door, unset", noDoorPort, []string{"--port", "0"}},
		{"the hooks door, unset", noHooksPort, []string{"--port", "0"}},
	}
	for _, c := range cases {
		home := labHomeFor(t, c.cfg)
		r := newCLIRun()
		args := append([]string{"serve", "--provider", "mock", "--scenario", "lab"}, c.args...)
		err := Execute(context.Background(), args, r.labDeps(home, home))
		if err == nil || !strings.Contains(err.Error(), "7724 to 7727") {
			t.Errorf("%s: err = %v, want a refusal that names the real ports", c.name, err)
		}
	}
}

// The lab scenario starts on its own home, keeps its database there, says
// it is the lab, and logs it once.
func TestServeTheLabScenario(t *testing.T) {
	keyring.MockInit()
	home := labHomeFor(t, labPorts(t))
	server := newCLIRun()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Execute(ctx, []string{"serve", "--provider", "mock", "--scenario", "lab", "--port", "0", "--device-port", strconv.Itoa(freeTCP(t))}, server.labDeps(home, home))
	}()
	deadline := time.Now().Add(15 * time.Second)
	for !strings.Contains(server.out.String(), "Semper is running at http://127.0.0.1:") {
		if time.Now().After(deadline) {
			t.Fatalf("serve did not start: %q %q", server.out.String(), server.errOut.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	out := server.out.String()
	if !strings.Contains(out, "Lab mode") || strings.Contains(out, "Demo mode") {
		t.Errorf("serve said %q, want lab mode and no demo", out)
	}
	if n := strings.Count(server.errOut.String(), "scratch Semper"); n != 1 {
		t.Errorf("lab mode logged %d times: %q", n, server.errOut.String())
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("serve: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "semper.db")); err != nil {
		t.Errorf("the lab keeps its history in its own home: %v", err)
	}
}

// The showcase scenario runs only in lab mode, like the lab's: make
// lab-show sets it up.
func TestTheShowScenarioNeedsLabMode(t *testing.T) {
	r := newCLIRun()
	err := Execute(context.Background(), []string{"serve", "--provider", "mock", "--scenario", "show", "--port", "0"}, r.deps(shortHome(t)))
	if err == nil || !strings.Contains(err.Error(), "make lab-show") {
		t.Fatalf("err = %v, want a refusal that says make lab-show", err)
	}
}

// The showcase (make lab-show) runs Hermes's stand-in inside Semper; every
// other agent comes in through the lab's own doors, played by the pulse
// (cmd/semper-lab). No Claude folder is read or written.
func TestServeTheShowScenario(t *testing.T) {
	keyring.MockInit()
	home := labHomeFor(t, labPorts(t))
	server := newCLIRun()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Execute(ctx, []string{"serve", "--provider", "mock", "--scenario", "show", "--port", "0", "--device-port", strconv.Itoa(freeTCP(t))}, server.labDeps(home, home))
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
	}()
	deadline := time.Now().Add(20 * time.Second)
	for !strings.Contains(server.out.String(), "Semper is running at http://127.0.0.1:") {
		if time.Now().After(deadline) {
			t.Fatalf("serve did not start: %q %q", server.out.String(), server.errOut.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if out := server.out.String(); !strings.Contains(out, "Lab mode") || strings.Contains(out, "Demo mode") {
		t.Errorf("serve said %q, want lab mode and no demo", out)
	}
	base := runningAt.FindStringSubmatch(server.out.String())[1]
	client := signedInClient(t, base, filepath.Join(home, config.Current.Socket))
	waitUntil(t, 20*time.Second, "Hermes's stand-in, and only it", func() bool {
		st, err := client.GetProviderStatus(ctx, connectrpc.NewRequest(&semperv1.GetProviderStatusRequest{}))
		if err != nil {
			return false
		}
		hermes := false
		for _, p := range st.Msg.Providers {
			switch p.Provider {
			case "hermes":
				hermes = p.CredentialSource == "mock"
			case "claude", "claude-routines", "claude-desktop":
				t.Fatalf("the showcase runs %s (%s), want only Hermes inside", p.Provider, p.CredentialSource)
			}
		}
		return hermes
	})
	if _, err := os.Stat(filepath.Join(home, "claude-desktop")); err == nil {
		t.Error("the showcase wrote a Claude folder in the lab's home")
	}
	if _, err := os.Stat(filepath.Join(userHomeOf(home), ".claude")); err == nil {
		t.Error("the showcase wrote a ~/.claude")
	}
	waitUntil(t, 40*time.Second, "Hermes's agent", func() bool {
		snap, err := client.GetSnapshot(ctx, connectrpc.NewRequest(&semperv1.GetSnapshotRequest{}))
		return err == nil && slices.ContainsFunc(snap.Msg.Bots, func(b *semperv1.Bot) bool { return b.Provider == "hermes" })
	})
}

func waitUntil(t *testing.T, limit time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("no %s within %v", what, limit)
		}
		time.Sleep(200 * time.Millisecond)
	}
}
