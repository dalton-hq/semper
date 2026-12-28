// Package mobile is the phone app's way into the link core (DECISIONS 224,
// 225), in the types gomobile binds for Swift and Kotlin: strings, bytes,
// numbers and small interfaces. The app keeps the TLS key and the pairing
// in the Keychain or the Keystore and passes them in; the approval key stays
// in the Secure Enclave or StrongBox and never comes here. Build it with
// `gomobile bind` (apps/mobile/README.md); its tests run with go test.
package mobile

import (
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/dalton-hq/semper/internal/devices"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/link"
	"github.com/dalton-hq/semper/internal/push"
)

// CodeListener hears the check code to show while the computer waits for
// the person's click.
type CodeListener interface {
	OnCode(code string)
}

// NewTLSKey makes this phone's TLS key, P-256 in PKCS #8 DER, for the
// Keychain or the Keystore.
func NewTLSKey() ([]byte, error) {
	k, err := devices.NewKey()
	if err != nil {
		return nil, err
	}
	return x509.MarshalPKCS8PrivateKey(k)
}

func tlsKey(der []byte) (*ecdsa.PrivateKey, error) {
	k, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, errors.New("this phone's key is not readable: pair again")
	}
	ec, ok := k.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("this phone's key is not a P-256 key: pair again")
	}
	return ec, nil
}

// Pair pairs from the QR code's link and returns the pairing as JSON, to
// keep in the Keychain or the Keystore. approvalKey is the approval key's
// public half (PKIX DER), or empty on a phone with no screen lock: it then
// pairs, but cannot answer asks. keyStore is where the approval key lives as
// the phone's keystore reports it ("secure_enclave", "strongbox", "tee" or
// "software"), which the computer shows; empty when the app cannot tell
// (DECISIONS 271).
func Pair(qrLink, name, platform string, tlsKeyDER, approvalKey []byte, keyStore string, l CodeListener, timeoutSeconds int) (string, error) {
	lk, err := devices.ParseLink(qrLink)
	if err != nil {
		return "", devices.Refusal("This is not a Semper pairing code. Scan the code in Settings, Devices on your computer.")
	}
	if !engine.DeviceKeyStore(keyStore, platform) {
		return "", devices.Refusal("Semper does not know where this phone keeps its approval key. Update the app, then pair again.")
	}
	if len(approvalKey) == 0 {
		keyStore = ""
	}
	key, err := tlsKey(tlsKeyDER)
	if err != nil {
		return "", err
	}
	if timeoutSeconds <= 0 {
		timeoutSeconds = int(devices.OfferTTL / time.Second)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSeconds)*time.Second)
	defer cancel()
	p, err := link.Pair(ctx, lk, link.Device{Key: key, Name: name, Platform: platform, ApprovalKey: approvalKey, KeyStore: keyStore}, func(code string) {
		if l != nil {
			l.OnCode(code)
		}
	})
	if err != nil {
		return "", plainPairError(err)
	}
	b, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func plainPairError(err error) error {
	switch {
	case errors.Is(err, link.ErrWrongComputer):
		return devices.Refusal("This address answered as another computer. Nothing was sent. Scan the code again.")
	case errors.Is(err, link.ErrNoRoute):
		return devices.Refusal("Cannot reach your computer. Join the same network or tailnet, then scan the code again.")
	case errors.Is(err, context.DeadlineExceeded):
		return devices.Refusal("Nobody clicked Pair on the computer in time. Start again there.")
	}
	return err
}

// Mirror is the loopback address the web view calls (link.Mirror).
type Mirror struct {
	m    *link.Mirror
	c    *link.Client
	base string
}

// StartMirror opens the loopback mirror for a pairing kept as JSON.
func StartMirror(pairedJSON string, tlsKeyDER []byte) (*Mirror, error) {
	var p link.Paired
	if err := json.Unmarshal([]byte(pairedJSON), &p); err != nil || p.DaemonID == "" || len(p.Addresses) == 0 {
		return nil, errors.New("this phone's pairing is not readable: pair again")
	}
	key, err := tlsKey(tlsKeyDER)
	if err != nil {
		return nil, err
	}
	c, err := link.NewClient(p, key)
	if err != nil {
		return nil, err
	}
	m, err := link.NewMirror(c, nil)
	if err != nil {
		return nil, err
	}
	base, err := m.Start()
	if err != nil {
		return nil, fmt.Errorf("open the loopback mirror: %w", err)
	}
	return &Mirror{m: m, c: c, base: base}, nil
}

// BaseURL is where the web view calls, http://127.0.0.1:port.
func (m *Mirror) BaseURL() string { return m.base }

// Token is this launch's key; the web view sends it on every call.
func (m *Mirror) Token() string { return m.m.Token() }

// Route is the address that answered last, or "".
func (m *Mirror) Route() string { return m.c.Route() }

// Retry drops idle connections, so the next call tries every route again:
// after the phone changes networks.
func (m *Mirror) Retry() { m.c.CloseIdle() }

// Stop closes the mirror.
func (m *Mirror) Stop() { m.m.Stop() }

// OpenNotice opens a push's sealed blob with the notify key (in the
// notification extension) and returns the notice as JSON.
func OpenNotice(notifyKey []byte, sealed string) (string, error) {
	n, err := push.Open(notifyKey, sealed)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(n)
	return string(b), err
}

// AnswerBytes is what the Secure Enclave signs for an answer from the lock
// screen (devices.AnswerBytes): Approve or Deny of the notice's ask, at
// that version. The app signs it with SHA-256 ECDSA and sends it with the
// same request id through the mirror.
func AnswerBytes(pairedJSON, interruptID, entryHash string, approve bool, clientRequestID string, signedAtMs int64) ([]byte, error) {
	var p link.Paired
	if err := json.Unmarshal([]byte(pairedJSON), &p); err != nil {
		return nil, errors.New("this phone's pairing is not readable: pair again")
	}
	action := "ASK_ACTION_DENY"
	if approve {
		action = "ASK_ACTION_APPROVE"
	}
	return devices.AnswerBytes(devices.Answer{DaemonID: p.DaemonID, DeviceID: p.DeviceID, InterruptID: interruptID, EntryHash: entryHash,
		Action: action, ClientRequestID: clientRequestID, SignedAtMs: signedAtMs}), nil
}
