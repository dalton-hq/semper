// Package relay is the Semper relay's protocol (DECISIONS 228): the names,
// the signed listen request, the line stream, the preamble, and reading a
// TLS ClientHello's server name without ending TLS.
//
// The relay gives each Semper a public address, https://<id>.<domain>, with
// no account and nothing to install. Encryption ends on the person's
// computer: the relay reads only the ClientHello's server name, then passes
// the encrypted bytes on to that Semper's tunnel and does not read them.
// Whoever runs it could: they route every name under the domain, so they
// could answer the ACME check for one and get a certificate. The person's
// own Funnel or address keeps the relay out of the path. The server is in
// internal/relay/server, the daemon's side in internal/relay/client.
package relay

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// DefaultDomain is the hosted relay's domain unless config.toml names
// another ([connector] relay_domain). HUMAN: empty until Dalton's relay
// domain is bought and live. While it is empty, relay mode shows no address
// and dials nothing (NotLiveWords): a domain Semper does not own would hand
// its owner every address under it.
const DefaultDomain = ""

// ShownDomain stands in for DefaultDomain where a domain is only shown,
// never dialed: the demo's made-up address and the Usage page.
const ShownDomain = "relay.example"

// NotLiveWords is what relay mode says while it has no domain.
const NotLiveWords = "The Semper relay is not live yet, so this computer has no address. Use your own Tailscale Funnel for now."

// Shown is domain, or ShownDomain while it is empty.
func Shown(domain string) string {
	if domain == "" {
		return ShownDomain
	}
	return domain
}

// ConnectLabel names the relay's own host, connect.<domain>: the one name
// the relay holds a certificate for, and the only one where it ends TLS.
const ConnectLabel = "connect"

// IDLen is an id's length: 20 base32 characters, 100 bits of the key's hash.
const IDLen = 20

// Proto is the upgrade a tunnel asks for, and the preamble's first word.
const Proto = "semper-relay/1"

// The relay's paths on connect.<domain>.
const (
	ListenPath = "/v1/listen"
	AcceptPath = "/v1/accept/"
)

// The headers of a signed listen request.
const (
	HeaderKey       = "Semper-Relay-Key"
	HeaderTime      = "Semper-Relay-Time"
	HeaderNonce     = "Semper-Relay-Nonce"
	HeaderSignature = "Semper-Relay-Signature"
)

// MaxClockSkew is how far a listen request's time may be from the relay's.
const MaxClockSkew = 2 * time.Minute

// MaxPreamble caps the preamble line.
const MaxPreamble = 80

var idEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// ConnectHost is the relay's own name.
func ConnectHost(domain string) string { return ConnectLabel + "." + domain }

// Host is a Semper's public name.
func Host(id, domain string) string { return id + "." + domain }

// IDOf is the id a public key gives: the first 20 lowercase base32
// characters of its SHA-256.
func IDOf(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return strings.ToLower(idEncoding.EncodeToString(sum[:]))[:IDLen]
}

// ValidID reports whether s has an id's shape: 20 of a-z and 2-7.
func ValidID(s string) bool {
	if len(s) != IDLen {
		return false
	}
	for _, c := range s {
		if (c < 'a' || c > 'z') && (c < '2' || c > '7') {
			return false
		}
	}
	return true
}

// IDFromHost returns the id of a name <id>.<domain>, in any case, with or
// without the final dot.
func IDFromHost(host, domain string) (string, bool) {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	label, ok := strings.CutSuffix(host, "."+strings.ToLower(domain))
	if !ok || !ValidID(label) {
		return "", false
	}
	return label, true
}

// CheckDomain says what is wrong with a relay domain, or nil.
func CheckDomain(d string) error {
	if d == "" || len(d) > 200 {
		return errors.New("the relay's domain is empty or too long")
	}
	for _, label := range strings.Split(d, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return fmt.Errorf("the relay's domain %q is not a host name", d)
		}
		for _, c := range label {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return fmt.Errorf("the relay's domain %q is not a lowercase host name", d)
			}
		}
	}
	return nil
}

// Identity is this Semper's relay key: Ed25519, made once and kept in the
// OS keychain. Its public key names the Semper (IDOf). It prints as its id,
// never as its key.
type Identity struct{ key ed25519.PrivateKey }

// NewIdentity makes a new key.
func NewIdentity() (Identity, error) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return Identity{}, fmt.Errorf("make the relay key: %w", err)
	}
	return Identity{key: key}, nil
}

// ParseIdentity reads a key that Encode wrote.
func ParseIdentity(s string) (Identity, error) {
	seed, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(seed) != ed25519.SeedSize {
		return Identity{}, errors.New("the relay key in the keychain is not one Semper made")
	}
	return Identity{key: ed25519.NewKeyFromSeed(seed)}, nil
}

// Encode is the key as the keychain keeps it. It is a secret.
func (i Identity) Encode() string { return base64.RawURLEncoding.EncodeToString(i.key.Seed()) }

// Valid reports whether the identity holds a key.
func (i Identity) Valid() bool { return len(i.key) == ed25519.PrivateKeySize }

// Public is the public key.
func (i Identity) Public() ed25519.PublicKey { return i.key.Public().(ed25519.PublicKey) }

// ID is the Semper's id on the relay.
func (i Identity) ID() string { return IDOf(i.Public()) }

func (i Identity) String() string   { return "relay identity " + i.ID() }
func (i Identity) GoString() string { return i.String() }

func (i Identity) publicString() string { return encode(i.Public()) }

// Proof is a signed listen request's headers: the key, the time, a nonce
// and the signature over the relay's own name, the time and the nonce.
type Proof struct{ Key, Time, Nonce, Signature string }

// Prove signs a listen request to the relay at connectHost, at this time,
// with a fresh nonce.
func (i Identity) Prove(connectHost string, at time.Time) (Proof, error) {
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		return Proof{}, fmt.Errorf("make a nonce: %w", err)
	}
	p := Proof{Key: i.publicString(), Time: strconv.FormatInt(at.Unix(), 10), Nonce: encode(b)}
	p.Signature = encode(ed25519.Sign(i.key, signed(connectHost, p.Time, p.Nonce)))
	return p, nil
}

// Apply sets the proof's headers.
func (p Proof) Apply(h http.Header) {
	h.Set(HeaderKey, p.Key)
	h.Set(HeaderTime, p.Time)
	h.Set(HeaderNonce, p.Nonce)
	h.Set(HeaderSignature, p.Signature)
}

// ProofFrom reads a proof from a request's headers.
func ProofFrom(h http.Header) Proof {
	return Proof{Key: h.Get(HeaderKey), Time: h.Get(HeaderTime), Nonce: h.Get(HeaderNonce), Signature: h.Get(HeaderSignature)}
}

// Verify checks the proof was made for the relay at connectHost, within
// MaxClockSkew of now, by the key it names, and returns that key's id. It
// does not say whether the nonce was seen before: the relay keeps that.
func (p Proof) Verify(connectHost string, now time.Time) (string, error) {
	key, err := base64.RawURLEncoding.DecodeString(p.Key)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return "", errors.New("no key")
	}
	at, err := strconv.ParseInt(p.Time, 10, 64)
	if err != nil {
		return "", errors.New("no time")
	}
	if d := now.Sub(time.Unix(at, 0)); d > MaxClockSkew || d < -MaxClockSkew {
		return "", errors.New("the time is too far from the relay's")
	}
	if len(p.Nonce) < 16 || len(p.Nonce) > 64 {
		return "", errors.New("no nonce")
	}
	sig, err := base64.RawURLEncoding.DecodeString(p.Signature)
	if err != nil || !ed25519.Verify(key, signed(connectHost, p.Time, p.Nonce), sig) {
		return "", errors.New("the signature does not verify")
	}
	return IDOf(key), nil
}

func signed(connectHost, at, nonce string) []byte {
	return []byte("semper-relay-v1 listen\n" + strings.ToLower(connectHost) + "\n" + at + "\n" + nonce)
}

func encode(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// Line is one line of the listen stream, as JSON: first the Semper's own
// name, then a one-use token for each public connection, and pings.
type Line struct {
	Host   string `json:"host,omitempty"`
	Accept string `json:"accept,omitempty"`
	Ping   bool   `json:"ping,omitempty"`
}

// NewToken makes the one-use token an accept line names: 32 random bytes in
// base64url.
func NewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("make a token: %w", err)
	}
	return encode(b), nil
}

// maxToken caps a token's length: more than NewToken's 43 characters, so
// another relay may make a longer one.
const maxToken = 128

// ValidToken reports whether s has a token's shape: base64url characters
// only. A tunnel puts it in a path, so it checks what a relay sends first.
func ValidToken(s string) bool {
	if s == "" || len(s) > maxToken {
		return false
	}
	for _, c := range []byte(s) {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

// WritePreamble writes the line that starts a spliced stream: the protocol
// and the public client's address.
func WritePreamble(w io.Writer, client netip.AddrPort) error {
	_, err := io.WriteString(w, Proto+" "+client.String()+"\n")
	return err
}

// ReadPreamble reads the preamble and leaves r at the client's first byte.
func ReadPreamble(r *bufio.Reader) (netip.AddrPort, error) {
	var line []byte
	for len(line) <= MaxPreamble {
		b, err := r.ReadByte()
		if err != nil {
			return netip.AddrPort{}, fmt.Errorf("read the relay's preamble: %w", err)
		}
		if b == '\n' {
			rest, ok := strings.CutPrefix(string(line), Proto+" ")
			if !ok {
				return netip.AddrPort{}, errors.New("the relay's preamble is not one Semper knows")
			}
			ap, err := netip.ParseAddrPort(rest)
			if err != nil {
				return netip.AddrPort{}, errors.New("the relay's preamble has no client address")
			}
			return ap, nil
		}
		line = append(line, b)
	}
	return netip.AddrPort{}, errors.New("the relay's preamble is too long")
}
