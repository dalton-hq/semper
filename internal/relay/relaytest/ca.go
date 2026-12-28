// Package relaytest is a test certificate authority for the relay's tests:
// it stands in for Let's Encrypt, so no test reaches the internet.
package relaytest

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// CA issues certificates for any name it is asked for.
type CA struct {
	t    testing.TB
	key  *ecdsa.PrivateKey
	cert *x509.Certificate
	pool *x509.CertPool

	mu    sync.Mutex
	certs map[string]*tls.Certificate
}

// NewCA makes a new authority.
func NewCA(t testing.TB) *CA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Semper relay test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return &CA{t: t, key: key, cert: cert, pool: pool, certs: map[string]*tls.Certificate{}}
}

// Pool trusts the authority.
func (ca *CA) Pool() *x509.CertPool { return ca.pool }

// Cert is a certificate for host, made once.
func (ca *CA) Cert(host string) (*tls.Certificate, error) {
	host = strings.ToLower(host)
	ca.mu.Lock()
	defer ca.mu.Unlock()
	if c, ok := ca.certs[host]; ok {
		return c, nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: host}, DNSNames: []string{host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		return nil, err
	}
	c := &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	ca.certs[host] = c
	return c, nil
}

// ServerConfig serves a certificate for each of hosts, and refuses any
// other name.
func (ca *CA) ServerConfig(hosts ...string) *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"},
		GetCertificate: func(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if !slices.Contains(hosts, strings.ToLower(h.ServerName)) {
				return nil, errors.New("relaytest: not a name this server holds")
			}
			return ca.Cert(h.ServerName)
		}}
}

// Source is a certificate source for one host, the way the daemon's
// autocert source is one: TLSConfig for the listener, Ready to get the
// certificate. Fail makes Ready fail, as Let's Encrypt can.
type Source struct {
	ca   *CA
	host string

	mu    sync.Mutex
	fail  error
	ready int
}

// Source returns a source for host.
func (ca *CA) Source(host string) *Source { return &Source{ca: ca, host: host} }

// TLSConfig serves the host's certificate.
func (s *Source) TLSConfig() *tls.Config { return s.ca.ServerConfig(s.host) }

// Ready gets the certificate, or fails as Fail said.
func (s *Source) Ready(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ready++
	if s.fail != nil {
		return s.fail
	}
	_, err := s.ca.Cert(s.host)
	return err
}

// Fail makes Ready return err; nil makes it work again.
func (s *Source) Fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail = err
}

// Calls is how many times Ready was called.
func (s *Source) Calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ready
}
