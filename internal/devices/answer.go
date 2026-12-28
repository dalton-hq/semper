package devices

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SignatureMaxAge is how old a device's signature on an answer may be
// : the 5 s Undo and the network fit well inside it.
const SignatureMaxAge = 2 * time.Minute

// signatureSkew is how far ahead of this computer's clock a phone's may be.
const signatureSkew = 30 * time.Second

// Answer is what a device signs when the person answers an ask on it
// (DECISIONS 223). Every field the answer acts on is here, so a signature
// cannot be moved to another ask, another version of it, or another answer.
type Answer struct {
	DaemonID        string
	DeviceID        string
	InterruptID     string
	EntryHash       string // the version of the ask the device showed
	Action          string // the proto's AskAction name, such as ASK_ACTION_APPROVE
	Values          []string
	Text            string
	Steps           []AnswerStep
	ClientRequestID string
	SignedAtMs      int64
}

// AnswerStep is one step of a choice in steps.
type AnswerStep struct {
	Values []string
	Text   string
}

// AnswerBytes is the canonical form a device signs: a header line, then
// each field as its name, its length in bytes and its value, each on its
// own line, in a fixed order. Lengths make it unambiguous, and it is plain
// enough to build the same way in TypeScript (web/src/lib/device.ts).
func AnswerBytes(a Answer) []byte {
	var b strings.Builder
	b.WriteString("semper-answer-v1\n")
	field := func(name, v string) {
		b.WriteString(name)
		b.WriteByte(' ')
		b.WriteString(strconv.Itoa(len(v)))
		b.WriteByte('\n')
		b.WriteString(v)
		b.WriteByte('\n')
	}
	list := func(name string, vs []string) {
		field(name, strconv.Itoa(len(vs)))
		for _, v := range vs {
			field(name+"[]", v)
		}
	}
	field("daemon", a.DaemonID)
	field("device", a.DeviceID)
	field("interrupt", a.InterruptID)
	field("entry", a.EntryHash)
	field("action", a.Action)
	list("values", a.Values)
	field("text", a.Text)
	field("steps", strconv.Itoa(len(a.Steps)))
	for _, s := range a.Steps {
		list("step.values", s.Values)
		field("step.text", s.Text)
	}
	field("request", a.ClientRequestID)
	field("signed_at", strconv.FormatInt(a.SignedAtMs, 10))
	return []byte(b.String())
}

// Refusals of a signed answer, each a plain sentence for the phone.
var (
	ErrNoSignature    = error(Refusal("An answer from a device needs its signature. Update the app."))
	ErrCannotApprove  = error(Refusal("This device paired without Face ID or a fingerprint, so it cannot answer asks."))
	ErrBadSignature   = error(Refusal("The signature on this answer does not match. Look at the ask again, then answer."))
	ErrOldSignature   = error(Refusal("This answer was signed too long ago. Look at the ask again, then answer."))
	ErrUsedSignature  = error(Refusal("This answer was already sent."))
	ErrNoRequestID    = error(Refusal("An answer from a device needs its request id."))
	ErrNoVersionShown = error(Refusal("An answer from a device needs the version of the ask it showed."))
)

// Verifier checks devices' signatures on answers and remembers each request
// id for as long as its signature could pass, so a signed answer counts once.
type Verifier struct {
	now func() time.Time

	mu   sync.Mutex
	seen map[string]time.Time // device id + request id → when it may be forgotten
}

// NewVerifier returns a verifier.
func NewVerifier(now func() time.Time) *Verifier {
	if now == nil {
		now = time.Now
	}
	return &Verifier{now: now, seen: map[string]time.Time{}}
}

// Verify checks sig over a with the device's approval key (PKIX DER), the
// signature's age, and that its request id is new. It remembers the request
// id only when everything else passed.
func (v *Verifier) Verify(approvalKey []byte, a Answer, sig []byte) error {
	if len(approvalKey) == 0 {
		return ErrCannotApprove
	}
	if a.ClientRequestID == "" {
		return ErrNoRequestID
	}
	if a.EntryHash == "" {
		return ErrNoVersionShown
	}
	pub, err := parseApprovalKey(approvalKey)
	if err != nil {
		return ErrCannotApprove
	}
	now := v.now()
	signed := time.UnixMilli(a.SignedAtMs)
	if now.Sub(signed) > SignatureMaxAge || signed.Sub(now) > signatureSkew {
		return ErrOldSignature
	}
	sum := sha256.Sum256(AnswerBytes(a))
	if !ecdsa.VerifyASN1(pub, sum[:], sig) {
		return ErrBadSignature
	}
	key := a.DeviceID + "\x00" + a.ClientRequestID
	v.mu.Lock()
	defer v.mu.Unlock()
	for k, until := range v.seen {
		if now.After(until) {
			delete(v.seen, k)
		}
	}
	if _, ok := v.seen[key]; ok {
		return ErrUsedSignature
	}
	v.seen[key] = signed.Add(SignatureMaxAge + signatureSkew)
	return nil
}
