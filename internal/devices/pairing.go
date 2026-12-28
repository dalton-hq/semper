package devices

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/dalton-hq/semper/internal/engine"
)

// Pairing rules.
const (
	OfferTTL     = 5 * time.Minute
	MaxBadProofs = 3
	// ExporterLabel is the TLS exporter label both ends use for the proof
	// and the check code.
	ExporterLabel = "EXPORTER-semper-pair-v1"
	ExporterLen   = 32
)

// State is where the offer is.
type State int

const (
	StateNone State = iota
	StateWaiting
	StateClaimed
	StatePaired
	StateCancelled
	StateExpired
)

// Refusal is a plain sentence for the person or the device, as an error:
// what happened and what to do next. It is shown as it is.
type Refusal string

func (r Refusal) Error() string { return string(r) }

// Refusals, each a plain sentence for the person or the device.
var (
	ErrNoOffer      = error(Refusal("No pairing is open on this computer. Start one in Settings, Devices."))
	ErrOfferUsed    = error(Refusal("This pairing code was already used. Start a new one on the computer."))
	ErrOfferExpired = error(Refusal("This pairing code expired. Start a new one on the computer."))
	ErrBadProof     = error(Refusal("This device did not prove it saw the pairing code. Scan it again."))
	ErrNotClaimant  = error(Refusal("Another device claimed this pairing."))
	ErrWrongCode    = error(Refusal("The check code does not match. Cancel, and pair again."))
	ErrNotClaimed   = error(Refusal("No device has claimed this pairing yet."))
	ErrBadClaim     = error(Refusal("The device sent a name, platform or key Semper does not take."))
)

// Claim is what a device said when it claimed the offer.
type Claim struct {
	KeyHash     string
	Name        string
	Platform    string
	ApprovalKey []byte // P-256 PKIX DER; nil: it cannot answer asks
	KeyStore    string // where the approval key lives, as the device says; empty: it did not say (DECISIONS 271)
	CheckCode   string
}

// Offer is the open pairing offer as the API shows it.
type Offer struct {
	ID      string
	Link    Link
	Expires time.Time
	State   State
	Claim   *Claim
	Device  *engine.DeviceRow // StatePaired
}

// Pairing keeps the one pairing offer, in memory only, like sign-in codes.
// A new offer ends the one before.
type Pairing struct {
	now func() time.Time

	mu      sync.Mutex
	offer   *offer
	changed chan struct{} // closed and replaced on every change
}

type offer struct {
	Offer
	secret []byte
	bad    int
	ended  State // cancelled, or expired by bad proofs: set; expiry by time is read from the clock
}

// NewPairing returns an empty pairing.
func NewPairing(now func() time.Time) *Pairing {
	if now == nil {
		now = time.Now
	}
	return &Pairing{now: now, changed: make(chan struct{})}
}

func (p *Pairing) notify() {
	close(p.changed)
	p.changed = make(chan struct{})
}

// state is o's state now, with expiry by the clock.
func (p *Pairing) state(o *offer) State {
	switch {
	case o.ended != StateNone:
		return o.ended
	case o.State == StatePaired:
		return StatePaired
	case !p.now().Before(o.Expires):
		return StateExpired
	}
	return o.State
}

func (p *Pairing) view(o *offer) Offer {
	v := o.Offer
	v.State = p.state(o)
	if o.Claim != nil {
		c := *o.Claim
		v.Claim = &c
	}
	return v
}

// Start opens a new offer for a device to claim, and ends the one before.
func (p *Pairing) Start(daemonID, name string, addresses []string) (Offer, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return Offer{}, err
	}
	idb := make([]byte, 12)
	if _, err := rand.Read(idb); err != nil {
		return Offer{}, err
	}
	o := &offer{secret: secret}
	o.ID = "pair_" + base64.RawURLEncoding.EncodeToString(idb)
	o.Expires = p.now().Add(OfferTTL)
	o.State = StateWaiting
	o.Link = Link{DaemonID: daemonID, OfferID: o.ID, Secret: base64.RawURLEncoding.EncodeToString(secret),
		Addresses: addresses, Name: name}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.offer != nil && p.state(p.offer) == StateWaiting || p.offer != nil && p.state(p.offer) == StateClaimed {
		p.offer.ended = StateCancelled
	}
	p.offer = o
	p.notify()
	return p.view(o), nil
}

// Open says an offer waits for a claim or a confirmation: only then may a
// device with an unknown key reach the pairing calls.
func (p *Pairing) Open() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.offer == nil {
		return false
	}
	s := p.state(p.offer)
	return s == StateWaiting || s == StateClaimed
}

// Recent says an offer is open, or ended less than an offer's life ago:
// the door lets an unknown key reach the pairing calls only then.
func (p *Pairing) Recent() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.offer != nil && p.now().Before(p.offer.Expires.Add(OfferTTL))
}

// Get is the offer with this id and a channel closed on its next change.
func (p *Pairing) Get(offerID string) (Offer, <-chan struct{}, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.offer == nil || p.offer.ID != offerID {
		return Offer{}, nil, ErrNoOffer
	}
	return p.view(p.offer), p.changed, nil
}

// Proof is what a device sends to claim an offer: an HMAC with the offer's
// secret over this TLS connection's exporter value and both keys' hashes.
func Proof(secret, exporter []byte, daemonID, deviceKeyHash string) []byte {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte("semper-pair-v1\x00"))
	m.Write(exporter)
	m.Write([]byte("\x00" + daemonID + "\x00" + deviceKeyHash))
	return m.Sum(nil)
}

// CheckCode is the 6 digits both screens show, from this TLS connection's
// exporter value and both keys' hashes. Someone who photographed the QR
// code gets another connection, so another code.
func CheckCode(exporter []byte, daemonID, deviceKeyHash string) string {
	m := hmac.New(sha256.New, exporter)
	m.Write([]byte("semper-check-v1\x00" + daemonID + "\x00" + deviceKeyHash))
	n := binary.BigEndian.Uint32(m.Sum(nil)[:4]) % 1_000_000
	return fmt.Sprintf("%06d", n)
}

// ClaimRequest is a claim as the device door read it.
type ClaimRequest struct {
	OfferID       string
	Proof         []byte
	Exporter      []byte // this TLS connection's, read by the door
	DeviceKeyHash string // from the device's client certificate, read by the door
	Name          string
	Platform      string
	ApprovalKey   []byte
	KeyStore      string
}

// Claim takes a device's claim on the offer. A wrong proof counts; the
// third ends the offer. A second claim, even by the same device, is refused.
func (p *Pairing) Claim(daemonID string, r ClaimRequest) (Claim, error) {
	name := strings.TrimSpace(r.Name)
	if n := utf8.RuneCountInString(name); n < 1 || n > engine.MaxDeviceName || !engine.DevicePlatform(r.Platform) ||
		len(r.Exporter) != ExporterLen || r.DeviceKeyHash == "" {
		return Claim{}, ErrBadClaim
	}
	if len(r.ApprovalKey) > 0 && !approvalKeyOK(r.ApprovalKey) || !engine.DeviceKeyStore(r.KeyStore, r.Platform) {
		return Claim{}, ErrBadClaim
	}
	keyStore := r.KeyStore
	if len(r.ApprovalKey) == 0 {
		keyStore = "" // no approval key, nothing to describe
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	o := p.offer
	if o == nil || o.ID != r.OfferID {
		return Claim{}, ErrNoOffer
	}
	switch p.state(o) {
	case StateWaiting:
	case StateExpired, StateCancelled:
		return Claim{}, ErrOfferExpired
	default:
		return Claim{}, ErrOfferUsed
	}
	want := Proof(o.secret, r.Exporter, daemonID, r.DeviceKeyHash)
	if !hmac.Equal(want, r.Proof) {
		o.bad++
		if o.bad >= MaxBadProofs {
			o.ended = StateExpired
			p.notify()
		}
		return Claim{}, ErrBadProof
	}
	c := &Claim{KeyHash: r.DeviceKeyHash, Name: name, Platform: r.Platform, ApprovalKey: r.ApprovalKey, KeyStore: keyStore,
		CheckCode: CheckCode(r.Exporter, daemonID, r.DeviceKeyHash)}
	o.Claim = c
	o.State = StateClaimed
	p.notify()
	return *c, nil
}

// Confirming checks that the person may pair the offer's claim: the offer
// is claimed and the code is the one both screens show. The caller then
// records the device and calls Paired.
func (p *Pairing) Confirming(offerID, code string) (Claim, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	o := p.offer
	if o == nil || o.ID != offerID {
		return Claim{}, ErrNoOffer
	}
	switch p.state(o) {
	case StateClaimed:
	case StateWaiting:
		return Claim{}, ErrNotClaimed
	case StatePaired:
		return Claim{}, ErrOfferUsed
	default:
		return Claim{}, ErrOfferExpired
	}
	if !hmac.Equal([]byte(code), []byte(o.Claim.CheckCode)) {
		return Claim{}, ErrWrongCode
	}
	return *o.Claim, nil
}

// Paired marks the offer done with the device the person paired.
func (p *Pairing) Paired(offerID string, d engine.DeviceRow) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.offer == nil || p.offer.ID != offerID {
		return
	}
	p.offer.State = StatePaired
	p.offer.Device = &d
	p.notify()
}

// Cancel ends the offer. A device that claimed it is refused.
func (p *Pairing) Cancel(offerID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.offer == nil || p.offer.ID != offerID {
		return ErrNoOffer
	}
	if s := p.state(p.offer); s == StateWaiting || s == StateClaimed {
		p.offer.ended = StateCancelled
		p.notify()
	}
	return nil
}

// ClaimedBy says the offer was claimed by the device with this key, for its
// AwaitConfirm.
func (p *Pairing) ClaimedBy(offerID, keyHash string) (Offer, <-chan struct{}, error) {
	o, ch, err := p.Get(offerID)
	if err != nil {
		return Offer{}, nil, err
	}
	if o.Claim == nil || o.Claim.KeyHash != keyHash {
		return Offer{}, nil, ErrNotClaimant
	}
	return o, ch, nil
}

// approvalKeyOK says b is a P-256 public key in PKIX DER.
func approvalKeyOK(b []byte) bool {
	_, err := parseApprovalKey(b)
	return err == nil
}

func parseApprovalKey(b []byte) (*ecdsa.PublicKey, error) {
	k, err := x509.ParsePKIXPublicKey(b)
	if err != nil {
		return nil, err
	}
	pub, ok := k.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		return nil, errors.New("not a P-256 key")
	}
	return pub, nil
}
