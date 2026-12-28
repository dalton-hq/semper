// Package devices pairs phones and other computers with this Semper and lets
// them in through the device door (DECISIONS 222): the
// daemon's TLS identity, the one pairing offer, the check code, the door's
// guard and the signed answers a device sends (DECISIONS 223).
//
// The local door on 127.0.0.1 is unchanged (ARCHITECTURE 13). The device door
// is a second listener with its own rules: mutual TLS 1.3 with keys pinned
// both ways, only from private and tailnet addresses, off until a pairing.
package devices

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// Identity is this Semper's key on the device door. Devices pin its hash,
// the daemon id, from the QR code.
type Identity struct {
	Key  *ecdsa.PrivateKey
	Cert tls.Certificate
	ID   string // KeyHash of the public key

	notifySeed [32]byte // from the private key: notify keys derive from it
}

// KeyHash is the SHA-256 of a public key's PKIX (SPKI) DER, base64url without
// padding. It names a daemon (its id) and a device (its key hash).
func KeyHash(pub any) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", fmt.Errorf("key hash: %w", err)
	}
	sum := sha256.Sum256(der)
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// NewKey makes a P-256 key.
func NewKey() (*ecdsa.PrivateKey, error) {
	return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
}

// SelfSigned is a certificate for key, signed by itself. Nobody checks its
// chain: each side pins the other's key hash.
func SelfSigned(key *ecdsa.PrivateKey, name string, now time.Time) (tls.Certificate, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return tls.Certificate{}, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(20 * 365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("make certificate: %w", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, nil
}

// NewIdentity wraps a key as an identity with a fresh certificate.
func NewIdentity(key *ecdsa.PrivateKey, now time.Time) (*Identity, error) {
	id, err := KeyHash(&key.PublicKey)
	if err != nil {
		return nil, err
	}
	cert, err := SelfSigned(key, "Semper", now)
	if err != nil {
		return nil, err
	}
	raw, err := key.Bytes()
	if err != nil {
		return nil, fmt.Errorf("read the device door's key: %w", err)
	}
	out := &Identity{Key: key, Cert: cert, ID: id}
	out.notifySeed = sha256.Sum256(append([]byte("semper-notify-seed-v1\x00"), raw...))
	clear(raw)
	return out, nil
}

// LoadIdentity reads this Semper's key from path, a 0600 PEM file in the
// Semper home, making it on first use. Only the key is kept: the
// certificate is made again at each start, and devices pin the key.
func LoadIdentity(path string, now time.Time) (*Identity, error) {
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		key, err := NewKey()
		if err != nil {
			return nil, err
		}
		der, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, fmt.Errorf("keep the device door's key: %w", err)
		}
		werr := pem.Encode(f, &pem.Block{Type: "PRIVATE KEY", Bytes: der})
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			return nil, fmt.Errorf("keep the device door's key: %w", werr)
		}
		return NewIdentity(key, now)
	case err != nil:
		return nil, fmt.Errorf("read the device door's key: %w", err)
	}
	// Windows reports every file as 0666: there the home folder's access
	// list keeps the key private, as it does the database.
	if info, err := os.Stat(path); err == nil && runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("the device door's key %s can be read by others: run chmod 600 on it", path)
	}
	block, _ := pem.Decode(b)
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, fmt.Errorf("the device door's key %s is not a PEM private key", path)
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("read the device door's key: %w", err)
	}
	key, ok := k.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, fmt.Errorf("the device door's key %s is not a P-256 key", path)
	}
	return NewIdentity(key, now)
}

// NotifyKey is the key that seals one device's push details (DECISIONS
// 226). It is derived from this Semper's key and the device's id,
// so it is never stored here; the device gets it once, at pairing.
func (id *Identity) NotifyKey(deviceID string) []byte {
	m := hmac.New(sha256.New, id.notifySeed[:])
	m.Write([]byte("semper-notify-v1\x00" + deviceID))
	return m.Sum(nil)
}
