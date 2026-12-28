package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"

	"github.com/dalton-hq/semper/internal/relay/relaytest"
)

// memSecrets is the keychain in memory, with Windows' limit on an item's
// size (2560 bytes), the smaller of the two the keychain has.
type memSecrets struct {
	mu    sync.Mutex
	items map[string]string
}

func newMemSecrets() *memSecrets { return &memSecrets{items: map[string]string{}} }

func (m *memSecrets) Secret(item string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.items[item], nil
}

func (m *memSecrets) SetSecret(item, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(value) > 2560 {
		return errors.New("data passed to Set was too big")
	}
	if value == "" {
		delete(m.items, item)
	} else {
		m.items[item] = value
	}
	return nil
}

func (m *memSecrets) keys() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for k := range m.items {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

const myHost = "abcdefghijklmnopqrst.test"

// Nothing here reaches Let's Encrypt: the directory is a closed port.
func offline() AutocertOptions {
	return AutocertOptions{Host: myHost, Cache: SecretCache{Secrets: newMemSecrets(), Prefix: "relay-cert:"}, DirectoryURL: "https://127.0.0.1:1/directory"}
}

func TestTheCertificateIsForThisAddressOnly(t *testing.T) {
	a := NewAutocert(offline())
	ctx := context.Background()
	if err := a.m.HostPolicy(ctx, myHost); err != nil {
		t.Errorf("its own name: %v", err)
	}
	for _, other := range []string{"connect.test", "zzzzzzzzzzzzzzzzzzzz.test", "example.org", myHost + ".evil.org"} {
		if err := a.m.HostPolicy(ctx, other); err == nil {
			t.Errorf("%s: allowed", other)
		}
		if _, err := a.TLSConfig().GetCertificate(&tls.ClientHelloInfo{ServerName: other}); err == nil {
			t.Errorf("%s: a certificate", other)
		}
	}
	cfg := a.TLSConfig()
	if !slices.Contains(cfg.NextProtos, acme.ALPNProto) || !slices.Contains(cfg.NextProtos, "http/1.1") || slices.Contains(cfg.NextProtos, "h2") {
		t.Errorf("next protos %v: acme-tls/1 answers TLS-ALPN-01 through the relay, HTTP/1.1 serves", cfg.NextProtos)
	}
	if acme.ALPNProto != "acme-tls/1" || cfg.MinVersion < tls.VersionTLS12 {
		t.Errorf("%q, min %x", acme.ALPNProto, cfg.MinVersion)
	}
	if a.m.Client.DirectoryURL != "https://127.0.0.1:1/directory" || NewAutocert(AutocertOptions{Host: myHost}).m.Client.DirectoryURL != autocert.DefaultACMEDirectory {
		t.Error("the directory")
	}
}

func TestReadyFailsInWordsWithoutLetsEncrypt(t *testing.T) {
	a := NewAutocert(offline())
	err := a.Ready(context.Background())
	if err == nil {
		t.Fatal("a certificate from nowhere")
	}
	if w := CertWords(err); !strings.Contains(w, "Let's Encrypt") {
		t.Errorf("words %q", w)
	}
}

func TestCertWords(t *testing.T) {
	limited := &acme.Error{StatusCode: 429, ProblemType: "urn:ietf:params:acme:error:rateLimited", Detail: "too many certificates"}
	if w := CertWords(fmt.Errorf("acme: %w", limited)); !strings.Contains(w, "limit") {
		t.Errorf("rate limited: %q", w)
	}
	if w := CertWords(errors.New("acme/autocert: unable to satisfy")); !strings.Contains(w, "has not issued") {
		t.Errorf("other: %q", w)
	}
	if CertWords(nil) != "" {
		t.Error("nil")
	}
}

// The account key and the certificate are credentials: they live in the
// keychain, in pieces small enough for every system's keychain.
func TestTheCacheKeepsBlobsInTheKeychainInPieces(t *testing.T) {
	s := newMemSecrets()
	c := SecretCache{Secrets: s, Prefix: "relay-cert:"}
	ctx := context.Background()
	if _, err := c.Get(ctx, "acme_account+key"); !errors.Is(err, autocert.ErrCacheMiss) {
		t.Fatalf("an empty keychain: %v", err)
	}
	big := bytes.Repeat([]byte("-----BEGIN CERTIFICATE-----\nMIIB\x00\xff"), 400) // ~13 KiB, not all text
	if err := c.Put(ctx, myHost, big); err != nil {
		t.Fatal(err)
	}
	got, err := c.Get(ctx, myHost)
	if err != nil || !bytes.Equal(got, big) {
		t.Fatalf("round trip: %d bytes, %v", len(got), err)
	}
	n := len(s.keys())
	if n < 8 {
		t.Errorf("%d items for 13 KiB", n)
	}
	for _, k := range s.keys() {
		if !strings.HasPrefix(k, "relay-cert:"+myHost) {
			t.Errorf("item %q", k)
		}
	}
	// A smaller value leaves no old piece behind.
	if err := c.Put(ctx, myHost, []byte("small")); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.Get(ctx, myHost); string(got) != "small" || len(s.keys()) != 2 {
		t.Errorf("after a smaller put: %q, items %v", got, s.keys())
	}
	if err := c.Delete(ctx, myHost); err != nil {
		t.Fatal(err)
	}
	if len(s.keys()) != 0 {
		t.Errorf("after delete: %v", s.keys())
	}
	if err := c.Delete(ctx, "never-there"); err != nil {
		t.Errorf("deleting nothing: %v", err)
	}
	// A piece gone missing is a miss, never a broken certificate.
	_ = c.Put(ctx, "k", big)
	_ = s.SetSecret("relay-cert:k#2", "")
	if _, err := c.Get(ctx, "k"); !errors.Is(err, autocert.ErrCacheMiss) {
		t.Errorf("a missing piece: %v", err)
	}
}

// Lab mode (DECISIONS 235) points the address's certificate at the lab's
// ACME server, which a lab root signs: the client trusts the roots given,
// and only for the ACME calls. Without them, the same server is refused.
func TestAutocertTrustsTheRootsGivenForItsACMEServer(t *testing.T) {
	ca := relaytest.NewCA(t)
	var mu sync.Mutex
	dirs := 0
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		dirs++
		mu.Unlock()
		http.Error(w, "the lab's ACME stops here", http.StatusServiceUnavailable)
	}))
	srv.TLS = ca.ServerConfig("localhost")
	srv.StartTLS()
	defer srv.Close()
	dir := "https://localhost:" + strings.TrimPrefix(srv.URL, "https://127.0.0.1:") + "/dir"
	o := AutocertOptions{Host: myHost, Cache: SecretCache{Secrets: newMemSecrets(), Prefix: "relay-cert:"}, DirectoryURL: dir}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := NewAutocert(o).Ready(ctx); err == nil {
		t.Fatal("a certificate from a server nobody trusts")
	}
	mu.Lock()
	if dirs != 0 {
		t.Errorf("the client reached an ACME server whose certificate it should refuse (%d calls)", dirs)
	}
	mu.Unlock()

	o.RootCAs = ca.Pool()
	if err := NewAutocert(o).Ready(ctx); err == nil {
		t.Fatal("the lab's ACME stops at 503, yet a certificate came")
	}
	mu.Lock()
	defer mu.Unlock()
	if dirs == 0 {
		t.Error("with the lab's roots, the client still did not reach the lab's ACME server")
	}
}
