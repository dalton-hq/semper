package cli

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/daemon"
	"github.com/dalton-hq/semper/internal/provider/endpoint"
	"github.com/dalton-hq/semper/internal/provider/endpoint/endpointtest"
	"github.com/dalton-hq/semper/internal/provider/hermes"
	"github.com/dalton-hq/semper/internal/provider/hermes/hermesmock"
	"github.com/dalton-hq/semper/internal/secrets"
)

const hermesKey = "hk-cli-test-key-0123456789"

// hermesEnv is a fake Hermes with one default profile and a Semper home.
func hermesEnv(t *testing.T) (*hermesmock.Server, string) {
	t.Helper()
	keyring.MockInit() // in-memory: tests never touch the real keychain
	m := hermesmock.NewServer()
	t.Cleanup(m.Close)
	m.AddProfile("default", "hermes-agent", hermesKey)
	return m, shortHome(t)
}

func runHermes(t *testing.T, home, stdin string, args ...string) (string, string, error) {
	t.Helper()
	return runWithTrust(t, home, stdin, endpoint.Trust{}, append([]string{"hermes"}, args...)...)
}

// runWithTrust runs the CLI with a Hermes on another machine reachable
// through trust: a test authority and a dialer to the mock on loopback.
func runWithTrust(t *testing.T, home, stdin string, trust endpoint.Trust, args ...string) (string, string, error) {
	t.Helper()
	r := newCLIRun()
	d := r.deps(home)
	d.Stdin = strings.NewReader(stdin)
	d.Registry = secrets.NewRegistry()
	d.hermesEndpoint = func(raw string) (endpoint.Endpoint, error) {
		ep, err := endpoint.Parse(raw)
		return ep.WithTrust(trust), err
	}
	err := Execute(context.Background(), args, d)
	return r.out.String(), r.errOut.String(), err
}

// remoteHermes is a fake Hermes on another machine: hermesmock over https
// with a certificate for hermes.test from a test authority. It returns the
// address the person types and the trust that reaches it.
func remoteHermes(t *testing.T, signer *endpointtest.Authority) (*hermesmock.Server, string, endpoint.Trust, string) {
	t.Helper()
	keyring.MockInit()
	ca, err := endpointtest.NewAuthority()
	if err != nil {
		t.Fatal(err)
	}
	if signer == nil {
		signer = ca
	}
	cert, err := signer.ValidLeaf(endpointtest.Host)
	if err != nil {
		t.Fatal(err)
	}
	m := hermesmock.NewTLSServer(cert)
	t.Cleanup(m.Close)
	m.AddProfile("default", "hermes-agent", hermesKey)
	_, port, _ := net.SplitHostPort(m.Addr())
	return m, "https://" + endpointtest.Host + ":" + port, ca.Trust(m.Addr()), shortHome(t)
}

// TestHermesConnectToAnotherMachine: an https address on another machine is
// connected like a local one, and status and doctor say where it is
// (DECISIONS 109).
func TestHermesConnectToAnotherMachine(t *testing.T) {
	m, base, trust, home := remoteHermes(t, nil)
	out, errOut, err := runWithTrust(t, home, hermesKey+"\n", trust, "hermes", "connect", "--url", base+"/")
	if err != nil {
		t.Fatalf("connect: %v\n%s", err, errOut)
	}
	if !strings.Contains(out, "Connected Hermes (hermes-agent) at "+base+".") {
		t.Errorf("output = %q", out)
	}
	c, _ := config.Load(config.File(home))
	if len(c.Hermes.Profiles) != 1 || c.Hermes.Profiles[0].BaseURL != base {
		t.Errorf("config = %+v", c.Hermes)
	}
	out, _, err = runWithTrust(t, home, "", trust, "hermes", "status")
	if err != nil || !strings.Contains(out, "hermes-agent at "+base+": answers") {
		t.Errorf("status = %q, %v", out, err)
	}
	out, _, _ = runWithTrust(t, home, "", trust, "doctor")
	if !strings.Contains(out, "ok    Reads Hermes at "+base+": hermes-agent answers") {
		t.Errorf("doctor does not say where Hermes is:\n%s", out)
	}
	b, _ := os.ReadFile(config.File(home))
	for _, where := range []string{string(b), out, errOut} {
		if strings.Contains(where, hermesKey) {
			t.Errorf("the key leaked: %q", where)
		}
	}
	if m.Requests() == 0 {
		t.Error("nothing reached Hermes")
	}
}

// TestHermesCertificateProblemsAreNamed: a certificate this computer does not
// trust is refused before the key is sent, and connect, status and doctor say
// what is wrong in plain words.
func TestHermesCertificateProblemsAreNamed(t *testing.T) {
	stranger, err := endpointtest.NewAuthority()
	if err != nil {
		t.Fatal(err)
	}
	m, base, trust, home := remoteHermes(t, stranger)
	const want = "its certificate is not signed by an authority this computer trusts"
	_, _, err = runWithTrust(t, home, hermesKey+"\n", trust, "hermes", "connect", "--url", base)
	if err == nil || !strings.Contains(err.Error(), "Semper did not send the key to Hermes at "+base+": "+want) {
		t.Errorf("connect = %v", err)
	}
	if m.Requests() != 0 {
		t.Errorf("%d requests reached Hermes: the key was sent", m.Requests())
	}

	// Saved earlier, when the certificate was good: status and doctor name it.
	cfg := config.Config{Hermes: config.Hermes{Profiles: []config.HermesProfile{{ID: "hermes-agent", BaseURL: base, SessionID: "semper-1a2b3c4d"}}}}
	if err := config.Save(config.File(home), cfg); err != nil {
		t.Fatal(err)
	}
	if err := keyring.Set(keychainOf(home), config.HermesKeyPrefix+"hermes-agent", hermesKey); err != nil {
		t.Fatal(err)
	}
	out, _, _ := runWithTrust(t, home, "", trust, "hermes", "status")
	if !strings.Contains(out, want) {
		t.Errorf("status = %q", out)
	}
	out, _, err = runWithTrust(t, home, "", trust, "doctor")
	if !strings.Contains(out, "fail  Semper did not send the key to Hermes at "+base+": "+want) || err == nil {
		t.Errorf("doctor = %v\n%s", err, out)
	}
	if strings.Contains(out, hermesKey) || m.Requests() != 0 {
		t.Errorf("the key was sent or printed (%d requests)", m.Requests())
	}
}

func TestHermesConnectKeepsTheKeyInTheKeychainOnly(t *testing.T) {
	m, home := hermesEnv(t)
	out, errOut, err := runHermes(t, home, hermesKey+"\n", "connect", "--url", m.URL())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Connected Hermes (hermes-agent) at "+m.URL()) {
		t.Errorf("output = %q", out)
	}
	c, err := config.Load(config.File(home))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Hermes.Profiles) != 1 || c.Hermes.Profiles[0].ID != "hermes-agent" || c.Hermes.Profiles[0].BaseURL != m.URL() ||
		!strings.HasPrefix(c.Hermes.Profiles[0].SessionID, "semper-") {
		t.Errorf("config = %+v", c.Hermes)
	}
	got, err := keyring.Get(keychainOf(home), config.HermesKeyPrefix+"hermes-agent")
	if err != nil || got != hermesKey {
		t.Errorf("keychain = %q, %v", got, err)
	}
	b, _ := os.ReadFile(config.File(home))
	for _, where := range []string{string(b), out, errOut} {
		if strings.Contains(where, hermesKey) {
			t.Errorf("the key leaked: %q", where)
		}
	}

	// Connecting again keeps Semper's conversation.
	session := c.Hermes.Profiles[0].SessionID
	if _, _, err := runHermes(t, home, hermesKey+"\n", "connect", "--url", m.URL()); err != nil {
		t.Fatal(err)
	}
	c, _ = config.Load(config.File(home))
	if len(c.Hermes.Profiles) != 1 || c.Hermes.Profiles[0].SessionID != session {
		t.Errorf("after a second connect: %+v", c.Hermes)
	}
}

func TestHermesConnectRefusals(t *testing.T) {
	m, home := hermesEnv(t)
	for _, tt := range []struct {
		name, url, key, want string
	}{
		{"plain http to another machine", "http://example.com:8642", hermesKey, hermes.NeedsHTTPS},
		{"user info", "https://me:hunter2@example.com", hermesKey, "user names and passwords do not belong in the address"},
		{"not an address", "127.0.0.1:8642", hermesKey, "Use http://127.0.0.1:8642 on this computer, or an https address for another machine."},
		{"a wrong key", m.URL(), "wrong-key-0000000000", "Hermes refused the key"},
		{"no key", m.URL(), "", "Paste the API key"},
		{"nothing listening", "http://127.0.0.1:1", hermesKey, "Semper cannot reach Hermes at http://127.0.0.1:1"},
	} {
		_, _, err := runHermes(t, home, tt.key+"\n", "connect", "--url", tt.url)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want %q", tt.name, err, tt.want)
		}
		if err != nil && (strings.Contains(err.Error(), hermesKey) || strings.Contains(err.Error(), "hunter2")) {
			t.Errorf("%s: the error carries a secret: %v", tt.name, err)
		}
	}
	if _, err := os.Stat(config.File(home)); !errors.Is(err, os.ErrNotExist) {
		t.Error("a refused connect wrote the config")
	}
}

func TestHermesDisconnectForgetsTheKey(t *testing.T) {
	m, home := hermesEnv(t)
	if _, _, err := runHermes(t, home, hermesKey+"\n", "connect", "--url", m.URL()); err != nil {
		t.Fatal(err)
	}
	out, _, err := runHermes(t, home, "", "disconnect")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Disconnected Hermes") {
		t.Errorf("output = %q", out)
	}
	if _, err := keyring.Get(keychainOf(home), config.HermesKeyPrefix+"hermes-agent"); !errors.Is(err, keyring.ErrNotFound) {
		t.Errorf("keychain after disconnect: %v", err)
	}
	if c, _ := config.Load(config.File(home)); c.Hermes.Configured() {
		t.Errorf("config after disconnect: %+v", c.Hermes)
	}
}

func TestSecurityAHermesKeyFromBeforeTheRenameStillWorks(t *testing.T) {
	// A key kept under the former keychain service (DECISIONS 070) is copied to
	// the current one on first use, and disconnecting removes it from both.
	// Only the default home carries former names over (DECISIONS 234).
	m, base := hermesEnv(t)
	home := filepath.Join(base, config.Current.Home)
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if keychainOf(home) != config.KeychainService {
		t.Fatalf("the default home's service = %q", keychainOf(home))
	}
	if _, _, err := runHermes(t, home, hermesKey+"\n", "connect", "--url", m.URL()); err != nil {
		t.Fatal(err)
	}
	item := config.HermesKeyPrefix + "hermes-agent"
	former := "orus" // rename:keep
	if former != keychainOf(home) {
		if err := keyring.Delete(keychainOf(home), item); err != nil {
			t.Fatal(err)
		}
		if err := keyring.Set(former, item, hermesKey); err != nil {
			t.Fatal(err)
		}
	}
	out, _, err := runHermes(t, home, "", "status")
	if err != nil || !strings.Contains(out, "hermes-agent at "+m.URL()+": answers") {
		t.Fatalf("status = %q, %v; want the profile to answer with the former key", out, err)
	}
	if got, err := keyring.Get(keychainOf(home), item); err != nil || got != hermesKey {
		t.Errorf("not copied to %s: %q, %v", keychainOf(home), got, err)
	}
	if _, _, err := runHermes(t, home, "", "disconnect"); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{keychainOf(home), former} {
		if _, err := keyring.Get(s, item); !errors.Is(err, keyring.ErrNotFound) {
			t.Errorf("%s still has the key after disconnect: %v", s, err)
		}
	}
}

// TestSecurityHermesKeyNeverLogged: serving with a connected Hermes logs
// through the redacting handler, and the key never shows.
func TestSecurityHermesKeyNeverLogged(t *testing.T) {
	m, home := hermesEnv(t)
	if _, _, err := runHermes(t, home, hermesKey+"\n", "connect", "--url", m.URL()); err != nil {
		t.Fatal(err)
	}
	reg := secrets.NewRegistry()
	var buf bytes.Buffer
	d := Deps{Getenv: func(k string) string {
		if k == "SEMPER_HOME" {
			return home
		}
		return ""
	}, Stderr: &buf, Registry: reg}.fill()
	spec, err := loadHermes(context.Background(), d)
	if err != nil || spec == nil {
		t.Fatalf("load = %v, %v", spec, err)
	}
	d.logger().Warn("hermes", "key", hermesKey, "spec", spec)
	if strings.Contains(buf.String(), hermesKey) {
		t.Errorf("log carries the key: %s", buf.String())
	}
	if _, err := os.Stat(filepath.Join(home, "config.toml")); err != nil {
		t.Fatal(err)
	}
}

// TestHermesConnectKeepsTheApprovalTimeout: Hermes does not send its
// approvals.timeout, so the person can tell Semper; connecting again without
// the flag keeps what they said.
func TestHermesConnectKeepsTheApprovalTimeout(t *testing.T) {
	m, home := hermesEnv(t)
	if _, _, err := runHermes(t, home, hermesKey+"\n", "connect", "--url", m.URL(), "--approval-timeout", "10m"); err != nil {
		t.Fatal(err)
	}
	c, _ := config.Load(config.File(home))
	if len(c.Hermes.Profiles) != 1 || c.Hermes.Profiles[0].ApprovalTimeout != 600 {
		t.Fatalf("config = %+v", c.Hermes)
	}
	if _, _, err := runHermes(t, home, hermesKey+"\n", "connect", "--url", m.URL()); err != nil {
		t.Fatal(err)
	}
	c, _ = config.Load(config.File(home))
	if c.Hermes.Profiles[0].ApprovalTimeout != 600 {
		t.Errorf("after a second connect: %+v", c.Hermes)
	}
	for _, bad := range []string{"0s", "-5m", "soon", "2000h"} {
		if _, _, err := runHermes(t, home, hermesKey+"\n", "connect", "--url", m.URL(), "--approval-timeout", bad); err == nil || !strings.Contains(err.Error(), "approval timeout") {
			t.Errorf("%s: %v, want a refusal", bad, err)
		}
	}
	reg := secrets.NewRegistry()
	d := Deps{Getenv: func(k string) string {
		if k == "SEMPER_HOME" {
			return home
		}
		return ""
	}, Registry: reg}.fill()
	spec, err := loadHermes(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	if p := spec.Provider.(interface{ Profiles() []hermes.Profile }).Profiles(); len(p) != 1 || p[0].ApprovalTimeout != 10*time.Minute {
		t.Errorf("profiles = %+v", p)
	}
}

// TestSecurityAScratchHomeNeverTouchesTheRealKeychain: a Semper with its own
// SEMPER_HOME (the lab, a second Semper) keeps its keys under its own
// keychain service. It never reads or overwrites the real Semper's.
func TestSecurityAScratchHomeNeverTouchesTheRealKeychain(t *testing.T) {
	m, home := hermesEnv(t)
	item := config.HermesKeyPrefix + "hermes-agent"
	const real = "the-real-semper-key-0123456789"
	if err := keyring.Set(config.KeychainService, item, real); err != nil {
		t.Fatal(err)
	}
	if keychainOf(home) == config.KeychainService {
		t.Fatalf("a scratch home shares the real service %q", config.KeychainService)
	}
	if _, _, err := runHermes(t, home, hermesKey+"\n", "connect", "--url", m.URL()); err != nil {
		t.Fatal(err)
	}
	if got, err := keyring.Get(config.KeychainService, item); err != nil || got != real {
		t.Errorf("the real Semper's key changed: %q, %v", got, err)
	}
	if got, err := keyring.Get(keychainOf(home), item); err != nil || got != hermesKey {
		t.Errorf("the scratch key = %q, %v", got, err)
	}
	if _, _, err := runHermes(t, home, "", "disconnect"); err != nil {
		t.Fatal(err)
	}
	if got, err := keyring.Get(config.KeychainService, item); err != nil || got != real {
		t.Errorf("disconnect removed the real Semper's key: %q, %v", got, err)
	}
}

// A Hermes that takes the call and never answers, or no network, must not
// hold the app back (DECISIONS 326).
func TestAHermesThatHangsDoesNotHoldTheStartBack(t *testing.T) {
	m, home := hermesEnv(t)
	if _, _, err := runHermes(t, home, hermesKey+"\n", "connect", "--url", m.URL()); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close() // takes every connection, says nothing
	file := config.File(home)
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(strings.ReplaceAll(string(b), m.URL(), "http://"+ln.Addr().String())), 0o600); err != nil {
		t.Fatal(err)
	}
	r := newCLIRun()
	d := r.deps(home)
	d.Registry = secrets.NewRegistry()
	d.firstAnswerIn = 100 * time.Millisecond
	began := time.Now()
	run, later := savedPlatforms(context.Background(), d.fill())
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("the start waited %v for a Hermes that hangs", took)
	}
	if len(later) != 0 || !slices.ContainsFunc(run, func(s daemon.ProviderSpec) bool { return s.Provider.ID() == "hermes" }) {
		t.Errorf("Hermes does not run: run %d, later %d", len(run), len(later))
	}
	if !strings.Contains(r.errOut.String(), "Hermes did not answer at start") {
		t.Errorf("the log does not say why: %q", r.errOut.String())
	}
}
