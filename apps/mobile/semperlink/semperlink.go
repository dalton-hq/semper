// Package semperlink is what gomobile binds for the phone app (DECISIONS
// 240). It forwards internal/link/mobile, call for call: gomobile builds a
// module of its own that imports the bound package, and Go refuses an
// internal package from outside its tree. The link core and its tests stay
// in internal/link/mobile; TestEveryCallOfTheLinkCoreIsBound fails when the
// two drift. Build it with `make android-debug` (apps/mobile/README.md).
package semperlink

import "github.com/dalton-hq/semper/internal/link/mobile"

// CodeListener hears the check code to show while the computer waits for
// the person's click.
type CodeListener interface {
	OnCode(code string)
}

// NewTLSKey makes this phone's TLS key, P-256 in PKCS #8 DER, for the
// Keystore.
func NewTLSKey() ([]byte, error) { return mobile.NewTLSKey() }

// Pair pairs from the QR code's link and returns the pairing as JSON
// (mobile.Pair).
func Pair(qrLink, name, platform string, tlsKeyDER, approvalKey []byte, keyStore string, l CodeListener, timeoutSeconds int) (string, error) {
	var cl mobile.CodeListener
	if l != nil {
		cl = l
	}
	return mobile.Pair(qrLink, name, platform, tlsKeyDER, approvalKey, keyStore, cl, timeoutSeconds)
}

// Mirror is the loopback address the web view calls (mobile.Mirror).
type Mirror struct{ m *mobile.Mirror }

// StartMirror opens the loopback mirror for a pairing kept as JSON.
func StartMirror(pairedJSON string, tlsKeyDER []byte) (*Mirror, error) {
	m, err := mobile.StartMirror(pairedJSON, tlsKeyDER)
	if err != nil {
		return nil, err
	}
	return &Mirror{m: m}, nil
}

// BaseURL is where the web view calls, http://127.0.0.1:port.
func (m *Mirror) BaseURL() string { return m.m.BaseURL() }

// Token is this launch's key; the web view sends it on every call.
func (m *Mirror) Token() string { return m.m.Token() }

// Route is the address that answered last, or "".
func (m *Mirror) Route() string { return m.m.Route() }

// Retry drops idle connections, so the next call tries every route again.
func (m *Mirror) Retry() { m.m.Retry() }

// Stop closes the mirror.
func (m *Mirror) Stop() { m.m.Stop() }

// OpenNotice opens a push's sealed blob with the notify key.
func OpenNotice(notifyKey []byte, sealed string) (string, error) {
	return mobile.OpenNotice(notifyKey, sealed)
}

// AnswerBytes is what the Keystore key signs for an answer from the lock
// screen (mobile.AnswerBytes).
func AnswerBytes(pairedJSON, interruptID, entryHash string, approve bool, clientRequestID string, signedAtMs int64) ([]byte, error) {
	return mobile.AnswerBytes(pairedJSON, interruptID, entryHash, approve, clientRequestID, signedAtMs)
}
