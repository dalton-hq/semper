// Package lab is lab mode (DECISIONS 235): a scratch Semper that the local
// lab (docs/LAB.md) runs against stand-ins on this computer. In lab mode
// the relay address's certificate comes from the lab's Pebble instead of
// Let's Encrypt, and Semper trusts the lab's roots (Pebble's server, the
// certificates Pebble issues, the lab's mail server) beside this
// computer's own.
//
// It cannot come on by accident. Every one of these must hold:
//   - SEMPER_LAB names the lab's home, the same folder as SEMPER_HOME;
//   - SEMPER_HOME is set, and is not the real Semper's home, a former one,
//     a folder inside one, or a folder that holds one;
//   - the build is a development build, never the installed app's;
//   - the home holds lab.json, which semper-lab up writes, naming an ACME
//     directory on this computer over https and a roots file in the home.
//
// Lab mode adds roots; it never removes this computer's, and it changes no
// host allowlist.
package lab

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/config"
)

// EnvVar turns lab mode on. Its value is the lab's home.
const EnvVar = config.EnvPrefix + "LAB"

// FileName is the lab's settings file in its home.
const FileName = "lab.json"

// RootsName is the roots file semper-lab up writes in the lab's home.
const RootsName = "roots.pem"

// File is lab.json.
type File struct {
	// ACME is the ACME directory for the relay address's certificate: the
	// lab's Pebble, https on this computer.
	ACME string `json:"acme"`
	// Roots is a PEM file in the lab's home: the lab's roots.
	Roots string `json:"roots"`
}

// Mode is lab mode, on.
type Mode struct {
	Home string
	ACME string
	// Roots is this computer's roots and the lab's.
	Roots *x509.CertPool
	// Lab is how many roots the lab added.
	Lab int
}

// Options are what From reads.
type Options struct {
	Getenv   func(string) string
	UserHome string
	// Release is the installed app's build.
	Release bool
	// System is this computer's roots. nil: x509.SystemCertPool.
	System func() (*x509.CertPool, error)
}

// From reads lab mode: nil when SEMPER_LAB is not set, an error in words
// when it is set and any guard fails. A caller refuses to start on an
// error rather than run without lab mode.
func From(o Options) (*Mode, error) {
	sw := o.Getenv(EnvVar)
	if sw == "" {
		return nil, nil
	}
	if o.Release {
		return nil, errors.New("lab mode runs only in a development build, never the installed app's. Unset SEMPER_LAB")
	}
	raw := o.Getenv(config.EnvPrefix + "HOME")
	if raw == "" {
		return nil, errors.New("lab mode needs its own SEMPER_HOME, never the real Semper's home. Run make lab, which sets it")
	}
	if err := CheckHome(raw, o.UserHome); err != nil {
		return nil, err
	}
	home, _ := filepath.Abs(raw)
	if want, err := filepath.Abs(sw); err != nil || filepath.Clean(want) != filepath.Clean(home) {
		return nil, fmt.Errorf("SEMPER_LAB must name the lab's home, the same folder as SEMPER_HOME (%s)", home)
	}
	home = filepath.Clean(home)
	b, err := os.ReadFile(filepath.Join(home, FileName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s has no %s, so it is not a lab. Run make lab, which writes it", home, FileName)
	}
	if err != nil {
		return nil, fmt.Errorf("read the lab's %s: %w", FileName, err)
	}
	var f File
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("the lab's %s is damaged: %w", FileName, err)
	}
	if err := checkACME(f.ACME); err != nil {
		return nil, err
	}
	lab, err := readRoots(home, f.Roots)
	if err != nil {
		return nil, err
	}
	system := o.System
	if system == nil {
		system = x509.SystemCertPool
	}
	pool, err := system()
	if err != nil {
		return nil, fmt.Errorf("read this computer's roots: %w", err)
	}
	for _, c := range lab {
		pool.AddCert(c)
	}
	return &Mode{Home: home, ACME: f.ACME, Roots: pool, Lab: len(lab)}, nil
}

// CheckHome refuses a home that is, holds, or sits inside the real
// Semper's home or a former one.
func CheckHome(home, userHome string) error {
	if home == "" {
		return errors.New("lab mode needs its own SEMPER_HOME. Run make lab, which sets it")
	}
	abs, err := filepath.Abs(home)
	if err != nil {
		return fmt.Errorf("SEMPER_HOME %q is not a folder Semper can use: %w", home, err)
	}
	abs = filepath.Clean(abs)
	names := []string{config.Current.Home}
	for _, f := range config.Former {
		names = append(names, f.Home)
	}
	for _, n := range names {
		real := filepath.Clean(filepath.Join(userHome, n))
		if within(abs, real) || within(real, abs) {
			return fmt.Errorf("SEMPER_HOME %s is the real Semper's home, or holds it, or sits inside it. Lab mode needs a scratch home, such as ~/.semper-lab", abs)
		}
	}
	return nil
}

// within reports whether path is dir or inside it.
func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func checkACME(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return fmt.Errorf("lab.json's acme must be an https address on this computer, such as https://localhost:14000/dir, not %q", raw)
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
		return nil
	}
	return fmt.Errorf("lab.json's acme must be on this computer (localhost), not %q: lab mode never talks to a real certificate authority", raw)
}

func readRoots(home, name string) ([]*x509.Certificate, error) {
	if name == "" || name != filepath.Base(name) || name == "." || name == ".." {
		return nil, fmt.Errorf("lab.json's roots must be a file name in the lab's home, not %q", name)
	}
	b, err := os.ReadFile(filepath.Join(home, name))
	if err != nil {
		return nil, fmt.Errorf("read the lab's roots: %w", err)
	}
	var out []*x509.Certificate
	for {
		var blk *pem.Block
		blk, b = pem.Decode(b)
		if blk == nil {
			break
		}
		if blk.Type != "CERTIFICATE" {
			continue
		}
		c, err := x509.ParseCertificate(blk.Bytes)
		if err != nil {
			return nil, fmt.Errorf("the lab's roots hold a damaged certificate: %w", err)
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("the lab's roots file %s holds no certificate. Run make lab again", name)
	}
	return out, nil
}

// Words is what the app, the Usage page and the log say about lab mode.
func (m *Mode) Words() string {
	return fmt.Sprintf("Lab mode: this is a scratch Semper in %s, not your real Semper. "+
		"The relay address's certificate comes from the lab's Pebble at %s, not Let's Encrypt, "+
		"and Semper trusts the lab's %d roots beside this computer's.", m.Home, m.ACME, m.Lab)
}

// TLS is a client TLS config that trusts the lab's roots.
func (m *Mode) TLS() *tls.Config {
	return &tls.Config{RootCAs: m.Roots, MinVersion: tls.VersionTLS12}
}

// Client is an HTTP client that trusts the lab's roots and follows no
// redirect.
func (m *Mode) Client(timeout time.Duration) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = m.TLS()
	return &http.Client{Transport: tr, Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
