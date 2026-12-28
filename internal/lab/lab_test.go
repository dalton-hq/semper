package lab

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// env is a fake environment.
type env map[string]string

func (e env) get(k string) string { return e[k] }

// labHome makes a lab home with lab.json and a roots file holding ca's root.
func labHome(t *testing.T, ca *CA, acme string) string {
	t.Helper()
	home := t.TempDir()
	writeFile(t, filepath.Join(home, RootsName), ca.CertPEM())
	b, _ := json.Marshal(File{ACME: acme, Roots: RootsName})
	writeFile(t, filepath.Join(home, FileName), b)
	return home
}

func writeFile(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func newCA(t *testing.T) *CA {
	t.Helper()
	ca, err := NewCA("Semper lab test root", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return ca
}

func opts(e env, user string) Options {
	return Options{Getenv: e.get, UserHome: user, System: func() (*x509.CertPool, error) { return x509.NewCertPool(), nil }}
}

const pebble = "https://localhost:14000/dir"

// Without SEMPER_LAB, nothing changes: no lab mode, no error, whatever the home.
func TestLabModeIsOffWithoutTheSwitch(t *testing.T) {
	user := t.TempDir()
	for _, home := range []string{"", filepath.Join(user, ".semper"), t.TempDir()} {
		m, err := From(opts(env{"SEMPER_HOME": home}, user))
		if m != nil || err != nil {
			t.Errorf("home %q: mode %v, err %v; want off", home, m, err)
		}
	}
}

// The real Semper's home, a former one, a folder inside one or a folder
// that holds one is never a lab, even with the switch naming it.
func TestLabModeRefusesEveryRealHome(t *testing.T) {
	user := t.TempDir()
	cases := map[string]string{
		"unset":            "",
		"the real home":    filepath.Join(user, ".semper"),
		"with a slash":     filepath.Join(user, ".semper") + string(filepath.Separator),
		"inside it":        filepath.Join(user, ".semper", "lab"),
		"the user's home":  user,
		"a former home":    filepath.Join(user, ".orus"),
		"an older one":     filepath.Join(user, ".oru"),
		"the root":         string(filepath.Separator),
		"around a home":    filepath.Dir(user),
		"a relative trick": filepath.Join(user, "x", "..", ".semper"),
	}
	for name, home := range cases {
		e := env{"SEMPER_LAB": home, "SEMPER_HOME": home}
		if home == "" {
			e["SEMPER_LAB"] = filepath.Join(user, ".semper-lab")
		}
		m, err := From(opts(e, user))
		if m != nil || err == nil {
			t.Errorf("%s: mode %v, err %v; want a refusal", name, m, err)
			continue
		}
		if !strings.Contains(err.Error(), "SEMPER_HOME") {
			t.Errorf("%s: %q does not say what to fix", name, err)
		}
	}
}

// CheckHome is the same guard, for semper-lab down before it removes a home.
func TestCheckHomeGuardsTheRealHome(t *testing.T) {
	user := t.TempDir()
	if err := CheckHome(filepath.Join(user, ".semper"), user); err == nil {
		t.Error("the real home passed")
	}
	if err := CheckHome(filepath.Join(user, ".semper-lab"), user); err != nil {
		t.Errorf("a lab home was refused: %v", err)
	}
}

// The installed app is a release build: lab mode never runs there.
func TestLabModeRefusesAReleaseBuild(t *testing.T) {
	ca := newCA(t)
	home := labHome(t, ca, pebble)
	o := opts(env{"SEMPER_HOME": home, "SEMPER_LAB": home}, t.TempDir())
	o.Release = true
	m, err := From(o)
	if m != nil || err == nil || !strings.Contains(err.Error(), "development build") {
		t.Fatalf("mode %v, err %v; want a refusal for a release build", m, err)
	}
}

// SEMPER_LAB=1 left in a shell does nothing: the switch names the lab's home.
func TestTheSwitchMustNameTheHome(t *testing.T) {
	ca := newCA(t)
	home := labHome(t, ca, pebble)
	for _, v := range []string{"1", "true", t.TempDir()} {
		m, err := From(opts(env{"SEMPER_HOME": home, "SEMPER_LAB": v}, t.TempDir()))
		if m != nil || err == nil || !strings.Contains(err.Error(), "SEMPER_LAB") {
			t.Errorf("SEMPER_LAB=%q: mode %v, err %v; want a refusal", v, m, err)
		}
	}
}

// A home without lab.json is not a lab: make lab writes it.
func TestLabModeNeedsItsFile(t *testing.T) {
	home := t.TempDir()
	m, err := From(opts(env{"SEMPER_HOME": home, "SEMPER_LAB": home}, t.TempDir()))
	if m != nil || err == nil || !strings.Contains(err.Error(), "lab.json") {
		t.Fatalf("mode %v, err %v; want a refusal that names lab.json", m, err)
	}
	writeFile(t, filepath.Join(home, FileName), []byte("{not json"))
	if m, err := From(opts(env{"SEMPER_HOME": home, "SEMPER_LAB": home}, t.TempDir())); m != nil || err == nil {
		t.Fatalf("a damaged lab.json: mode %v, err %v", m, err)
	}
}

// The ACME directory is the lab's Pebble on this computer, never a real
// authority and never plain http.
func TestLabACMEIsOnThisComputerOnly(t *testing.T) {
	ca := newCA(t)
	cases := map[string]bool{
		pebble:                        true,
		"https://127.0.0.1:14000/dir": true,
		"https://[::1]:14000/dir":     true,
		"http://localhost:14000/dir":  false,
		"https://acme-v02.api.letsencrypt.org/directory":         false,
		"https://acme-staging-v02.api.letsencrypt.org/directory": false,
		"https://localhost.example.org:14000/dir":                false,
		"https://pebble:14000/dir":                               false,
		"":                                                       false,
	}
	for acme, ok := range cases {
		home := labHome(t, ca, acme)
		m, err := From(opts(env{"SEMPER_HOME": home, "SEMPER_LAB": home}, t.TempDir()))
		if ok != (err == nil) {
			t.Errorf("acme %q: mode %v, err %v; want ok %v", acme, m, err, ok)
		}
		if !ok && err != nil && !strings.Contains(err.Error(), "acme") {
			t.Errorf("acme %q: %q does not name the setting", acme, err)
		}
	}
}

// The lab's roots come from a file inside the lab's home, and hold at least
// one certificate.
func TestLabRootsStayInTheHome(t *testing.T) {
	ca := newCA(t)
	for _, roots := range []string{"", "../roots.pem", "/etc/ssl/cert.pem", "sub/roots.pem", "missing.pem", "empty.pem", "junk.pem"} {
		home := labHome(t, ca, pebble)
		writeFile(t, filepath.Join(home, "empty.pem"), nil)
		writeFile(t, filepath.Join(home, "junk.pem"), []byte("not a certificate"))
		b, _ := json.Marshal(File{ACME: pebble, Roots: roots})
		writeFile(t, filepath.Join(home, FileName), b)
		if m, err := From(opts(env{"SEMPER_HOME": home, "SEMPER_LAB": home}, t.TempDir())); m != nil || err == nil {
			t.Errorf("roots %q: mode %v, err %v; want a refusal", roots, m, err)
		}
	}
}

// On: Semper trusts the lab's roots beside this computer's, talks to the
// lab's ACME, and says so in words.
func TestLabModeOnTrustsTheLabRoots(t *testing.T) {
	ca := newCA(t)
	home := labHome(t, ca, pebble)
	m, err := From(opts(env{"SEMPER_HOME": home, "SEMPER_LAB": home + string(filepath.Separator)}, t.TempDir()))
	if err != nil || m == nil {
		t.Fatalf("mode %v, err %v", m, err)
	}
	if m.ACME != pebble || m.Home != filepath.Clean(home) {
		t.Errorf("mode = %+v", m)
	}
	words := m.Words()
	for _, want := range []string{"Lab mode", pebble, "not your real Semper"} {
		if !strings.Contains(words, want) {
			t.Errorf("words %q lack %q", words, want)
		}
	}

	// A server with a certificate from the lab's root is trusted.
	cert, err := ca.Issue(time.Now(), "localhost", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) }))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	res, err := m.Client(5 * time.Second).Get("https://localhost:" + port + "/")
	if err != nil {
		t.Fatalf("the lab's client did not trust the lab's root: %v", err)
	}
	res.Body.Close()

	// The system's pool is kept: lab mode adds to it, never replaces it.
	sys := x509.NewCertPool()
	other := newCA(t)
	sys.AddCert(other.Cert())
	o := opts(env{"SEMPER_HOME": home, "SEMPER_LAB": home}, t.TempDir())
	o.System = func() (*x509.CertPool, error) { return sys, nil }
	m2, err := From(o)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []*CA{ca, other} {
		leaf, _ := c.Issue(time.Now(), "localhost")
		x, _ := x509.ParseCertificate(leaf.Certificate[0])
		if _, err := x.Verify(x509.VerifyOptions{Roots: m2.Roots, DNSName: "localhost"}); err != nil {
			t.Errorf("%s: %v", c.Cert().Subject.CommonName, err)
		}
	}
}

// The system pool failing is said, not hidden.
func TestLabModeSaysWhenTheSystemRootsFail(t *testing.T) {
	ca := newCA(t)
	home := labHome(t, ca, pebble)
	o := opts(env{"SEMPER_HOME": home, "SEMPER_LAB": home}, t.TempDir())
	o.System = func() (*x509.CertPool, error) { return nil, errors.New("no roots here") }
	if m, err := From(o); m != nil || err == nil {
		t.Fatalf("mode %v, err %v", m, err)
	}
}

// The lab's authority issues certificates for the names asked, and its key
// stays in memory until written by the caller.
func TestTheLabAuthority(t *testing.T) {
	ca := newCA(t)
	cert, err := ca.Issue(time.Now(), "localhost", "pebble", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	x, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca.Cert())
	for _, name := range []string{"localhost", "pebble"} {
		if _, err := x.Verify(x509.VerifyOptions{Roots: pool, DNSName: name}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := x.Verify(x509.VerifyOptions{Roots: pool, DNSName: "example.org"}); err == nil {
		t.Error("a certificate for a name not asked")
	}
	if len(x.IPAddresses) != 1 || !x.IPAddresses[0].Equal(net.ParseIP("127.0.0.1")) {
		t.Errorf("ips %v", x.IPAddresses)
	}
	if x.NotAfter.Sub(x.NotBefore) > 31*24*time.Hour {
		t.Errorf("a lab certificate lasts %v; a lab needs a month at most", x.NotAfter.Sub(x.NotBefore))
	}
	certPEM, keyPEM, err := PEM(cert)
	if err != nil || !strings.Contains(string(certPEM), "BEGIN CERTIFICATE") || !strings.Contains(string(keyPEM), "PRIVATE KEY") {
		t.Fatalf("pem: %v", err)
	}
	if strings.Contains(string(ca.CertPEM()), "PRIVATE KEY") {
		t.Error("the root's PEM carries its key")
	}
}
