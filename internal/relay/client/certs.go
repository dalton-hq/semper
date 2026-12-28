package client

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"

	"github.com/dalton-hq/semper/internal/ident"
	"github.com/dalton-hq/semper/internal/usage"
)

// Certs is the certificate for this Semper's relay address: the TLS config
// the tunnel's listener serves with, and Ready, which gets the certificate
// now so the address works before a platform's first call. Production uses
// Let's Encrypt (Autocert); tests use a test authority.
type Certs interface {
	TLSConfig() *tls.Config
	Ready(ctx context.Context) error
}

// AutocertOptions configures the Let's Encrypt source.
type AutocertOptions struct {
	// Host is the one name it holds a certificate for: <id>.<domain>.
	Host string
	// Cache keeps the ACME account key and the certificate: the keychain
	// (SecretCache), never a plain file.
	Cache autocert.Cache
	// DirectoryURL is the ACME directory. "": Let's Encrypt.
	DirectoryURL string
	// RootCAs checks the ACME directory's certificate. nil: this
	// computer's. Only lab mode sets it, for the lab's Pebble (DECISIONS 235).
	RootCAs *x509.CertPool
	Version string
}

// Autocert gets and renews this Semper's certificate from Let's Encrypt,
// answering TLS-ALPN-01 through the relay's passthrough: the challenge
// reaches this computer like any other connection, so the relay never gets
// this key.
type Autocert struct {
	m    *autocert.Manager
	host string
}

var _ Certs = (*Autocert)(nil)

// NewAutocert returns the source. It calls nothing until a handshake or Ready.
func NewAutocert(o AutocertOptions) *Autocert {
	dir := o.DirectoryURL
	if dir == "" {
		dir = autocert.DefaultACMEDirectory
	}
	var tr http.RoundTripper = http.DefaultTransport
	if o.RootCAs != nil {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.TLSClientConfig = &tls.Config{RootCAs: o.RootCAs, MinVersion: tls.VersionTLS12}
		tr = t
	}
	return &Autocert{host: o.Host, m: &autocert.Manager{
		Prompt:     autocert.AcceptTOS,
		HostPolicy: autocert.HostWhitelist(o.Host), // exactly its own name
		Cache:      o.Cache,
		Client: &acme.Client{DirectoryURL: dir, UserAgent: ident.UserAgent(o.Version),
			HTTPClient: &http.Client{Timeout: time.Minute, Transport: countACME{tr},
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}},
	}}
}

// TLSConfig serves the certificate and answers TLS-ALPN-01. HTTP/1.1 only.
func (a *Autocert) TLSConfig() *tls.Config {
	cfg := a.m.TLSConfig()
	cfg.NextProtos = []string{"http/1.1", acme.ALPNProto}
	cfg.MinVersion = tls.VersionTLS12
	return cfg
}

// Ready gets the certificate from the cache, or from Let's Encrypt. The
// tunnel must listen first: Let's Encrypt checks through it.
func (a *Autocert) Ready(ctx context.Context) error {
	hello := &tls.ClientHelloInfo{ServerName: a.host,
		SignatureSchemes: []tls.SignatureScheme{tls.ECDSAWithP256AndSHA256},
		SupportedCurves:  []tls.CurveID{tls.CurveP256},
		CipherSuites:     []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256}}
	done := make(chan error, 1)
	go func() {
		_, err := a.m.GetCertificate(hello)
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// CertWords says why the certificate is not there yet, for the person.
func CertWords(err error) string {
	if err == nil {
		return ""
	}
	var ae *acme.Error
	if errors.As(err, &ae) && (ae.StatusCode == http.StatusTooManyRequests || strings.HasSuffix(ae.ProblemType, ":rateLimited")) {
		return "Let's Encrypt's limit of new certificates for the relay's domain is reached this week. Semper tries again later."
	}
	return "Let's Encrypt has not issued this address's certificate yet. Semper tries again in a few minutes."
}

// countACME counts each call to Let's Encrypt for Settings, Usage.
type countACME struct{ next http.RoundTripper }

func (c countACME) RoundTrip(r *http.Request) (*http.Response, error) {
	usage.Counter{Tool: UsageTool}.Call(ACMECall)
	return c.next.RoundTrip(r)
}

// Secrets is where SecretCache keeps its pieces: the OS keychain in Semper.
type Secrets interface {
	Secret(item string) (string, error) // "" when there is none
	SetSecret(item, value string) error // "" forgets it
}

// SecretCache is an autocert.Cache in the keychain. A blob is base64 in
// pieces of at most pieceSize characters (the macOS keychain takes about
// 3,000 bytes an item through Semper's keyring library, Windows 2,560), under
// <prefix><key>#1..#n, and <prefix><key> holds the count, written last.
type SecretCache struct {
	Secrets Secrets
	Prefix  string
}

var _ autocert.Cache = SecretCache{}

const pieceSize = 1500

const headPrefix = "pieces:"

func (c SecretCache) pieces(ctx context.Context, key string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	head, err := c.Secrets.Secret(c.Prefix + key)
	if err != nil {
		return 0, fmt.Errorf("read %s from the keychain: %w", key, err)
	}
	if head == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(strings.TrimPrefix(head, headPrefix))
	if err != nil || n < 0 || n > 1000 || !strings.HasPrefix(head, headPrefix) {
		return 0, nil
	}
	return n, nil
}

func (c SecretCache) piece(key string, i int) string { return c.Prefix + key + "#" + strconv.Itoa(i) }

// Get reads a blob, or autocert.ErrCacheMiss.
func (c SecretCache) Get(ctx context.Context, key string) ([]byte, error) {
	n, err := c.pieces(ctx, key)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, autocert.ErrCacheMiss
	}
	var b strings.Builder
	for i := 1; i <= n; i++ {
		p, err := c.Secrets.Secret(c.piece(key, i))
		if err != nil {
			return nil, fmt.Errorf("read %s from the keychain: %w", key, err)
		}
		if p == "" {
			return nil, autocert.ErrCacheMiss
		}
		b.WriteString(p)
	}
	data, err := base64.StdEncoding.DecodeString(b.String())
	if err != nil {
		return nil, autocert.ErrCacheMiss
	}
	return data, nil
}

// Put writes a blob, then forgets pieces an older, longer one left.
func (c SecretCache) Put(ctx context.Context, key string, data []byte) error {
	old, err := c.pieces(ctx, key)
	if err != nil {
		return err
	}
	enc := base64.StdEncoding.EncodeToString(data)
	n := 0
	for len(enc) > 0 || n == 0 {
		cut := min(pieceSize, len(enc))
		n++
		if err := c.Secrets.SetSecret(c.piece(key, n), enc[:cut]); err != nil {
			return fmt.Errorf("keep %s in the keychain: %w", key, err)
		}
		enc = enc[cut:]
	}
	if err := c.Secrets.SetSecret(c.Prefix+key, headPrefix+strconv.Itoa(n)); err != nil {
		return fmt.Errorf("keep %s in the keychain: %w", key, err)
	}
	for i := n + 1; i <= old; i++ {
		_ = c.Secrets.SetSecret(c.piece(key, i), "")
	}
	return nil
}

// Delete forgets a blob and its pieces.
func (c SecretCache) Delete(ctx context.Context, key string) error {
	n, err := c.pieces(ctx, key)
	if err != nil {
		return err
	}
	if err := c.Secrets.SetSecret(c.Prefix+key, ""); err != nil {
		return fmt.Errorf("forget %s in the keychain: %w", key, err)
	}
	for i := 1; i <= n; i++ {
		if err := c.Secrets.SetSecret(c.piece(key, i), ""); err != nil {
			return fmt.Errorf("forget %s in the keychain: %w", key, err)
		}
	}
	return nil
}
