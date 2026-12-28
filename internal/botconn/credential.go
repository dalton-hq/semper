package botconn

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/dalton-hq/semper/internal/secrets"
)

// Secrets is where tokens and sign-ins are kept: the OS keychain
// (secrets.Keychain). Get of an item that is not there returns an error
// wrapping secrets.ErrNotFound.
type Secrets interface {
	Get(item string) (string, error)
	Set(item, value string) error
	Delete(item string) error
}

// Item is the keychain item of a connector's token or sign-in.
func Item(id string) string { return "bot-connector-" + id }

// secret prints as [redacted], whatever the verb.
type secret string

func (secret) String() string               { return secrets.Redacted }
func (secret) GoString() string             { return secrets.Redacted }
func (secret) Format(f fmt.State, _ rune)   { _, _ = io.WriteString(f, secrets.Redacted) }
func (secret) LogValue() slog.Value         { return slog.StringValue(secrets.Redacted) }
func (secret) MarshalJSON() ([]byte, error) { return json.Marshal(secrets.Redacted) }

// credential is what Semper signs in to one connector with: a pasted token,
// or a sign-in.
type credential struct {
	For string // the connector's scheme, host and port: it is sent nowhere else

	Token secret // pasted

	Access, Refresh secret
	Expiry          time.Time // of Access; zero when the server did not say
	TokenURL        string    // where refreshes go, pinned at sign-in
	ClientID        string
	ClientSecret    secret
	InHeader        bool   // the token endpoint takes the client's name and secret in a header
	Resource        string // what the sign-in is for, as the server names it
}

// bearer is the token to send now.
func (c *credential) bearer() secret {
	switch {
	case c == nil:
		return ""
	case c.Token != "":
		return c.Token
	}
	return c.Access
}

// stale reports whether the access token is gone or about to end.
func (c *credential) stale(now time.Time) bool {
	return c != nil && c.Token == "" && (c.Access == "" || !c.Expiry.IsZero() && !now.Before(c.Expiry.Add(-30*time.Second)))
}

// register hides every secret of the credential from logs and errors.
func (c *credential) register(reg *secrets.Registry) {
	for _, s := range []secret{c.Token, c.Access, c.Refresh, c.ClientSecret} {
		register(reg, string(s))
	}
}

// kept is a credential as the keychain has it. It is never printed: it
// exists only inside encode and decode.
type kept struct {
	For          string `json:"for"`
	Token        string `json:"token,omitempty"`
	Access       string `json:"access,omitempty"`
	Refresh      string `json:"refresh,omitempty"`
	Expiry       int64  `json:"expiry,omitempty"` // Unix seconds
	TokenURL     string `json:"token_url,omitempty"`
	ClientID     string `json:"client_id,omitempty"`
	ClientSecret string `json:"client_secret,omitempty"`
	InHeader     bool   `json:"in_header,omitempty"`
	Resource     string `json:"resource,omitempty"`
}

func (c *credential) encode() (string, error) {
	k := kept{For: c.For, Token: string(c.Token), Access: string(c.Access), Refresh: string(c.Refresh), TokenURL: c.TokenURL,
		ClientID: c.ClientID, ClientSecret: string(c.ClientSecret), InHeader: c.InHeader, Resource: c.Resource}
	if !c.Expiry.IsZero() {
		k.Expiry = c.Expiry.Unix()
	}
	b, err := json.Marshal(k)
	return string(b), err
}

func decodeCredential(s string) (*credential, error) {
	var k kept
	if err := json.Unmarshal([]byte(s), &k); err != nil {
		return nil, errors.New("the keychain item is not one Semper wrote") // never the JSON error: it can quote the item
	}
	c := &credential{For: k.For, Token: secret(k.Token), Access: secret(k.Access), Refresh: secret(k.Refresh), TokenURL: k.TokenURL,
		ClientID: k.ClientID, ClientSecret: secret(k.ClientSecret), InHeader: k.InHeader, Resource: k.Resource}
	if k.Expiry != 0 {
		c.Expiry = time.Unix(k.Expiry, 0)
	}
	return c, nil
}

// save writes a credential to the keychain. A sign-in with long tokens can be
// more than an item holds: then the access token stays in memory only, and
// the refresh token gets a new one after a restart.
func save(s Secrets, id string, c *credential) error {
	v, err := c.encode()
	if err != nil {
		return err
	}
	err = s.Set(Item(id), v)
	if err == nil || c.Access == "" || c.Refresh == "" {
		return err
	}
	short := *c
	short.Access, short.Expiry = "", time.Time{}
	if v, err2 := short.encode(); err2 == nil && s.Set(Item(id), v) == nil {
		return nil
	}
	return err
}
