package hook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// WebhookTolerance is how far a delivery's timestamp may be from now
// (Standard Webhooks): an older one is refused, so a captured delivery
// cannot be replayed later.
const WebhookTolerance = 5 * time.Minute

// ErrBadSignature refuses a delivery whose signature, id or timestamp does
// not check. The door answers 401 and records nothing.
var ErrBadSignature = errors.New("the signature does not check")

const secretPrefix = "whsec_"

// NewWebhookSecret makes a hook's secret in the Standard Webhooks form:
// "whsec_" and 32 random bytes in base64.
func NewWebhookSecret(rand io.Reader) (string, error) {
	b := make([]byte, 32)
	if _, err := io.ReadFull(rand, b); err != nil {
		return "", fmt.Errorf("make a secret: %w", err)
	}
	return secretPrefix + base64.StdEncoding.EncodeToString(b), nil
}

// ValidWebhookSecret reports whether s is a secret Semper can sign with:
// "whsec_" and base64, or bare base64, of at least 24 bytes.
func ValidWebhookSecret(s string) bool {
	k, err := secretKey(s)
	return err == nil && len(k) >= 24
}

func secretKey(secret string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(strings.TrimPrefix(strings.TrimSpace(secret), secretPrefix))
}

// SignWebhook is the v1 signature of one delivery: base64 of HMAC-SHA256
// over "id.timestamp.body", keyed by the secret's bytes.
func SignWebhook(secret, id, timestamp string, body []byte) string {
	key, err := secretKey(secret)
	if err != nil {
		return ""
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + timestamp + "."))
	mac.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// VerifyWebhook checks a delivery's webhook-id, webhook-timestamp and
// webhook-signature headers against the hook's secret (Standard Webhooks).
// Any one v1 signature in the space-separated list may match.
func VerifyWebhook(secret, id, timestamp, signatures string, body []byte, now time.Time) error {
	if id == "" || timestamp == "" || signatures == "" {
		return fmt.Errorf("a header is missing: %w", ErrBadSignature)
	}
	ts, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return fmt.Errorf("timestamp: %w", ErrBadSignature)
	}
	if d := now.Sub(time.Unix(ts, 0)); d > WebhookTolerance || d < -WebhookTolerance {
		return fmt.Errorf("the timestamp is too far from now: %w", ErrBadSignature)
	}
	want := SignWebhook(secret, id, timestamp, body)
	if want == "" {
		return fmt.Errorf("secret: %w", ErrBadSignature)
	}
	for _, s := range strings.Fields(signatures) {
		if strings.HasPrefix(s, "v1,") && hmac.Equal([]byte(s), []byte(want)) {
			return nil
		}
	}
	return ErrBadSignature
}
