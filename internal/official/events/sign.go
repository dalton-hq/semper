// Package events is MCP Events for the Semper connector (DECISIONS 201):
// OpenAI dots subscribe to Semper's one event, answers_waiting, and Semper
// wakes a dot with it when the person's words wait for it. Built to
// https://developers.openai.com/plugins/build/mcp-events, with every post
// signed to the Standard Webhooks spec.
//
// An event carries no words of the person's: only the agent's name. The
// dot then calls semper_answers, which hands the words over once. Each
// event is posted once, to an address on OpenAI's own hosts, and never
// again when the result is unclear.
package events

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
)

// SecretPrefix starts every Standard Webhooks secret.
const SecretPrefix = "whsec_"

// ParseSecret decodes a signing secret: whsec_ and base64 of 24 to 64
// bytes, as MCP Events asks a server to check.
func ParseSecret(s string) ([]byte, error) {
	b64, ok := strings.CutPrefix(s, SecretPrefix)
	if !ok {
		return nil, errors.New("delivery.secret must start with whsec_")
	}
	key, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		if key, err = base64.RawStdEncoding.DecodeString(b64); err != nil {
			return nil, errors.New("delivery.secret is not base64 after whsec_")
		}
	}
	if len(key) < 24 || len(key) > 64 {
		return nil, errors.New("delivery.secret must hold 24 to 64 bytes")
	}
	return key, nil
}

// Sign is the webhook-signature header for one message: v1, then the
// base64 HMAC-SHA256 of "id.timestamp.body" with the secret's key.
func Sign(secret, id string, timestamp int64, body []byte) (string, error) {
	key, err := ParseSecret(secret)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id))
	mac.Write([]byte{'.'})
	mac.Write([]byte(strconv.FormatInt(timestamp, 10)))
	mac.Write([]byte{'.'})
	mac.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil)), nil
}
