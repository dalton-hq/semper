// Package link is the device side of the device door (DECISIONS
// 224): pairing from a QR code's link, the pinned mutual TLS channel with
// its route list, signing answers, and a loopback mirror that the phone
// app's web view (or a browser on another computer) calls like the daemon
// itself. It is the one implementation of the protocol: the phone app runs
// it through gomobile (link/mobile), and its tests run next to the daemon's.
package link

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/devices"
)

// DialTimeout is how long one route gets before the next is tried.
const DialTimeout = 3 * time.Second

// ErrWrongComputer is a route that answered with another key than the one
// the QR code named: nothing was sent.
var ErrWrongComputer = errors.New("this address answered as another computer: nothing was sent")

// ErrNoRoute is no address answering.
var ErrNoRoute = errors.New("cannot reach your computer: check that it is on and on the same network or tailnet")

// Device is this device as it pairs.
type Device struct {
	Key      *ecdsa.PrivateKey // its TLS key: kept in the Keychain or Keystore, this device only
	Name     string
	Platform string
	// ApprovalKey is the public half of the approval key (PKIX DER), kept
	// in the Secure Enclave, StrongBox or the TEE behind the phone's lock.
	// Empty: the device pairs, but cannot answer asks.
	ApprovalKey []byte
	// KeyStore is where the approval key lives, as the phone's keystore
	// reports it (engine.KeyStoreSecureEnclave and the rest, DECISIONS 271).
	// Empty: the device does not say, and the computer shows it as unknown.
	KeyStore string
}

// Paired is what a device keeps once paired.
type Paired struct {
	DaemonID  string   `json:"daemon_id"`
	DeviceID  string   `json:"device_id"`
	Name      string   `json:"name"` // the computer's
	Addresses []string `json:"addresses"`
	NotifyKey []byte   `json:"notify_key"` // seals this device's push details; keep it in the keychain
}

// dialFirst tries each address in order and returns the first pinned
// connection, with the route that worked.
func dialFirst(ctx context.Context, addrs []string, cfg *tls.Config) (*tls.Conn, string, error) {
	var wrong bool
	for _, a := range addrs {
		d := tls.Dialer{NetDialer: &net.Dialer{Timeout: DialTimeout}, Config: cfg}
		c, err := d.DialContext(ctx, "tcp", a)
		if err != nil {
			if errors.Is(err, ErrWrongComputer) {
				wrong = true
			}
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			continue
		}
		return c.(*tls.Conn), a, nil
	}
	if wrong {
		return nil, "", ErrWrongComputer
	}
	return nil, "", ErrNoRoute
}

// Pair pairs this device from a pairing link: it reaches the computer on
// the first address that answers with the pinned key, proves it saw the QR
// code, shows the check code through code, and waits for the person to
// click Pair on the computer.
func Pair(ctx context.Context, l devices.Link, d Device, code func(string)) (Paired, error) {
	cert, err := devices.SelfSigned(d.Key, "Semper device", time.Now())
	if err != nil {
		return Paired{}, err
	}
	keyHash, err := devices.KeyHash(&d.Key.PublicKey)
	if err != nil {
		return Paired{}, err
	}
	conn, _, err := dialFirst(ctx, l.Addresses, pinnedConfig(cert, l.DaemonID, []string{"http/1.1"}))
	if err != nil {
		return Paired{}, err
	}
	defer conn.Close()
	cs := conn.ConnectionState()
	exporter, err := cs.ExportKeyingMaterial(devices.ExporterLabel, nil, devices.ExporterLen)
	if err != nil {
		return Paired{}, err
	}
	secret, err := decodeSecret(l.Secret)
	if err != nil {
		return Paired{}, err
	}
	// Claim and AwaitConfirm go on this one connection: the proof is bound
	// to its exporter value.
	hc := &http.Client{Transport: &oneConn{conn: conn}}
	pc := semperv1connect.NewPairingServiceClient(hc, "https://semper.device-door")
	if _, err := pc.Claim(ctx, connect.NewRequest(&semperv1.ClaimRequest{OfferId: l.OfferID,
		Proof: devices.Proof(secret, exporter, l.DaemonID, keyHash), Name: d.Name, Platform: d.Platform, ApprovalKey: d.ApprovalKey, KeyStore: d.KeyStore})); err != nil {
		return Paired{}, err
	}
	if code != nil {
		code(devices.CheckCode(exporter, l.DaemonID, keyHash))
	}
	stream, err := pc.AwaitConfirm(ctx, connect.NewRequest(&semperv1.AwaitConfirmRequest{OfferId: l.OfferID}))
	if err != nil {
		return Paired{}, err
	}
	defer stream.Close()
	for stream.Receive() {
		m := stream.Msg()
		switch m.State {
		case semperv1.PairingState_PAIRING_STATE_PAIRED:
			addrs := m.Addresses
			if len(addrs) == 0 {
				addrs = l.Addresses
			}
			return Paired{DaemonID: l.DaemonID, DeviceID: m.DeviceId, Name: m.Name, Addresses: addrs, NotifyKey: m.NotifyKey}, nil
		case semperv1.PairingState_PAIRING_STATE_CANCELLED:
			return Paired{}, errors.New("the pairing was cancelled on the computer")
		case semperv1.PairingState_PAIRING_STATE_EXPIRED:
			return Paired{}, errors.New("the pairing code expired: start a new one on the computer")
		}
	}
	if err := stream.Err(); err != nil {
		return Paired{}, err
	}
	return Paired{}, errors.New("the computer ended the pairing")
}

// oneConn is a transport over one connection, HTTP/1.1, for pairing.
type oneConn struct {
	mu   sync.Mutex
	conn *tls.Conn
	t    *http.Transport
}

func (o *oneConn) RoundTrip(r *http.Request) (*http.Response, error) {
	o.mu.Lock()
	if o.t == nil {
		used := false
		o.t = &http.Transport{
			DialTLSContext: func(context.Context, string, string) (net.Conn, error) {
				if used {
					return nil, errors.New("pairing uses one connection")
				}
				used = true
				return o.conn, nil
			},
			MaxConnsPerHost: 1,
		}
	}
	t := o.t
	o.mu.Unlock()
	return t.RoundTrip(r)
}

// Client reaches a paired computer's device door: the route list (the
// addresses in order, the one that worked last first) and the pinned key.
type Client struct {
	paired Paired
	cert   tls.Certificate

	mu    sync.Mutex
	route string // the address that worked last

	http *http.Client
}

// NewClient is a client for a paired computer, with the device's TLS key.
func NewClient(p Paired, key *ecdsa.PrivateKey) (*Client, error) {
	cert, err := devices.SelfSigned(key, "Semper device", time.Now())
	if err != nil {
		return nil, err
	}
	c := &Client{paired: p, cert: cert}
	cfg := pinnedConfig(cert, p.DaemonID, []string{"h2", "http/1.1"})
	c.http = &http.Client{Transport: &http.Transport{
		ForceAttemptHTTP2: true,
		DialTLSContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			conn, used, err := dialFirst(ctx, c.order(), cfg)
			if err != nil {
				return nil, err
			}
			c.mu.Lock()
			c.route = used
			c.mu.Unlock()
			return conn, nil
		},
		IdleConnTimeout: 90 * time.Second,
	}}
	return c, nil
}

func (c *Client) order() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := []string{}
	if c.route != "" {
		out = append(out, c.route)
	}
	for _, a := range c.paired.Addresses {
		if a != c.route {
			out = append(out, a)
		}
	}
	return out
}

// BaseURL is the door's address for requests made with HTTP. The host is a
// placeholder: the dialer picks the route.
const BaseURL = "https://semper.device-door"

// HTTP is the client to the door.
func (c *Client) HTTP() *http.Client { return c.http }

// Route is the address that worked last, or "".
func (c *Client) Route() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.route
}

// API is the app's API on the paired computer.
func (c *Client) API() semperv1connect.SemperServiceClient {
	return semperv1connect.NewSemperServiceClient(c.http, BaseURL)
}

// CloseIdle drops idle connections, so the next call tries the routes again.
func (c *Client) CloseIdle() {
	if t, ok := c.http.Transport.(*http.Transport); ok {
		t.CloseIdleConnections()
	}
}

// SignAnswer fills req's device signature with signer, over the answer as
// the device shows it. entry_hash and client_request_id must be set.
func SignAnswer(p Paired, req *semperv1.AnswerAskRequest, signer func(digest []byte) ([]byte, error), now time.Time) error {
	a := AnswerOf(p, req, now.UnixMilli())
	sum := sha256.Sum256(devices.AnswerBytes(a))
	sig, err := signer(sum[:])
	if err != nil {
		return err
	}
	req.DeviceSignature = &semperv1.DeviceSignature{DeviceId: p.DeviceID, SignedAtMs: a.SignedAtMs, Signature: sig}
	return nil
}

// AnswerOf is the answer a device signs for req.
func AnswerOf(p Paired, req *semperv1.AnswerAskRequest, signedAtMs int64) devices.Answer {
	a := devices.Answer{DaemonID: p.DaemonID, DeviceID: p.DeviceID, InterruptID: req.InterruptId, EntryHash: req.EntryHash,
		Action: req.Action.String(), Values: req.Values, Text: req.Text, ClientRequestID: req.ClientRequestId, SignedAtMs: signedAtMs}
	for _, s := range req.Steps {
		a.Steps = append(a.Steps, devices.AnswerStep{Values: s.Values, Text: s.Text})
	}
	return a
}

// ECDSASigner signs with a software key: for tests and for a computer's
// link, which has no secure hardware. A phone signs in its secure hardware.
func ECDSASigner(k *ecdsa.PrivateKey) func([]byte) ([]byte, error) {
	return func(digest []byte) ([]byte, error) { return ecdsa.SignASN1(rand.Reader, k, digest) }
}

// PublicDER is a P-256 public key in PKIX DER, for Device.ApprovalKey.
func PublicDER(k *ecdsa.PrivateKey) []byte {
	b, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	return b
}

func decodeSecret(s string) ([]byte, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(b) < 16 {
		return nil, fmt.Errorf("%w: its secret is not readable", devices.ErrNotALink)
	}
	return b, nil
}
