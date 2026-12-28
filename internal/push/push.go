// Package push builds the notifications a paired phone gets when an agent
// needs it (DECISIONS 226). What leaves the computer for Apple or Google is
// content-free: a fixed line and a sealed blob. Only the phone opens the
// blob, with the notify key it got when it paired, in its notification
// extension. It then shows the agent and the ask, and on a plain yes or no
// ask, Approve and Deny on the lock screen. Either one needs Face ID or the
// device code first, and the answer is signed in the Secure Enclave over
// the ask's version, like an answer in the app (DECISIONS 223). Nothing here
// sends: sending needs Apple's push key and Google's project, held by
// whoever forwards the pushes.
package push

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
	"unicode/utf8"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
)

// Version is the notice format.
const Version = 1

// Kinds of notice: one the lock screen can answer, or one that opens the app.
const (
	KindApprove = "approve" // Approve and Deny on the lock screen
	KindOpen    = "open"    // a tap opens the ask in the app
)

// Category is the iOS notification category with the Approve and Deny
// actions; the phone registers it with both actions needing Face ID or the
// device code (UNNotificationActionOptions.authenticationRequired).
const Category = "SEMPER_ASK"

// Line is all Apple and Google see, in either language of the lock screen
// before the extension opens the notice.
const Line = "An agent needs you."

// MaxTitle is the most runes of the ask's words a notice carries.
const MaxTitle = 120

// MaxPayload is APNs' limit for one notification, in bytes.
const MaxPayload = 4096

// aad binds a sealed notice to its purpose, so no other sealed bytes of
// Semper's can pass for one.
var aad = []byte("semper-notice-v1")

// Notice is what a push carries, sealed.
type Notice struct {
	V           int    `json:"v"`
	InterruptID string `json:"i"`
	// EntryHash is the ask's version: the phone signs an answer over it, so
	// an answer from the lock screen is bound to what the notice showed.
	EntryHash string `json:"h"`
	Agent     string `json:"a"`
	Title     string `json:"t"`
	Kind      string `json:"k"`
	// Expires is when the lock screen stops offering an answer (Unix ms): the
	// signature's own limit (devices.SignatureMaxAge) starts at the tap.
	Expires int64 `json:"e"`
}

// ErrNotNotice is a blob that does not open with this key.
var ErrNotNotice = errors.New("this notification is not for this phone")

// NoticeOf is the notice for an ask: KindApprove only when the lock screen
// can answer it in full, and the ask's words cut to MaxTitle.
func NoticeOf(in *semperv1.Interrupt, agent string, now time.Time, ttl time.Duration) Notice {
	n := Notice{V: Version, InterruptID: in.GetId(), Agent: cut(agent, 60), Kind: KindOpen, Expires: now.Add(ttl).UnixMilli()}
	if a := in.GetAsk(); a != nil {
		n.EntryHash, n.Title = a.GetEntryHash(), cut(a.GetPrompt(), MaxTitle)
		if Answerable(a) {
			n.Kind = KindApprove
		}
	}
	if n.Title == "" {
		n.Title = cut(in.GetTitle(), MaxTitle)
	}
	return n
}

// Answerable says the lock screen may offer Approve and Deny for this ask:
// it offers both, and nothing else needs to be picked, typed or read first
// (no steps, no form, no draft, no several picks, no detail the notice does
// not hold, no words cut off).
func Answerable(a *semperv1.Ask) bool {
	if a == nil || a.GetEntryHash() == "" || len(a.GetSteps()) > 0 || a.GetForm() != nil || a.GetDraft() != nil || a.GetMultiSelect() {
		return false
	}
	if utf8.RuneCountInString(a.GetPrompt()) > MaxTitle {
		return false
	}
	for _, d := range a.GetDetails() {
		if d.GetValue() != a.GetPrompt() && "Run: "+d.GetValue() != a.GetPrompt() {
			return false // what a yes would send or run is on the ask's card
		}
	}
	var approve, deny bool
	for _, act := range a.GetActions() {
		switch act {
		case semperv1.AskAction_ASK_ACTION_APPROVE:
			approve = true
		case semperv1.AskAction_ASK_ACTION_DENY:
			deny = true
		}
	}
	return approve && deny
}

func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

// Seal encrypts a notice with the phone's notify key (AES-256-GCM): a
// base64url blob of the nonce and the ciphertext.
func Seal(key []byte, n Notice) (string, error) {
	gcm, err := aead(key)
	if err != nil {
		return "", err
	}
	plain, err := json.Marshal(n)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(gcm.Seal(nonce, nonce, plain, aad)), nil
}

// Open is the phone's side: the notice, or ErrNotNotice.
func Open(key []byte, sealed string) (Notice, error) {
	gcm, err := aead(key)
	if err != nil {
		return Notice{}, err
	}
	raw, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil || len(raw) < gcm.NonceSize() {
		return Notice{}, ErrNotNotice
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], aad)
	if err != nil {
		return Notice{}, ErrNotNotice
	}
	var n Notice
	if err := json.Unmarshal(plain, &n); err != nil || n.V != Version {
		return Notice{}, ErrNotNotice
	}
	return n, nil
}

func aead(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("a notify key is 32 bytes, not %d", len(key))
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

// APNs is the payload for Apple: the fixed line, the category with Approve
// and Deny, mutable-content so the phone's extension opens the blob before
// it shows, and a collapse id so a newer notice of the same ask replaces the
// older one. Apple sees no agent, no ask and no answer.
func APNs(sealed, collapse string) ([]byte, error) {
	p := map[string]any{
		"aps": map[string]any{
			"alert":           map[string]string{"title": "Semper", "body": Line},
			"category":        Category,
			"mutable-content": 1,
			"thread-id":       "semper-asks",
			"sound":           "default",
		},
		"s": sealed,
		"c": collapse,
	}
	b, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	if len(b) > MaxPayload {
		return nil, fmt.Errorf("the notice is %d bytes, more than Apple takes", len(b))
	}
	return b, nil
}

// FCM is the data for Google: data only, so the phone's own code builds the
// notification from the blob. Google sees no agent, no ask and no answer.
func FCM(sealed, collapse string) map[string]string {
	return map[string]string{"s": sealed, "c": collapse}
}
