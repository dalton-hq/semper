package api

import (
	"encoding/json"
	"fmt"
	"net/mail"
	"strings"
	"unicode"
	"unicode/utf8"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/fact"
)

// Limits on an email you edited.
const (
	maxDraftBody      = 20_000 // characters, as the normalizer shows in full
	maxDraftSubject   = 998    // characters, an email header line
	maxDraftAddresses = 100    // To and Cc together
)

// email is an email draft's fields as a send carries them. No bcc: a draft
// shows every address it goes to.
type email struct {
	From    string   `json:"from"`
	To      []string `json:"to"`
	Cc      []string `json:"cc"`
	Subject string   `json:"subject"`
	Body    string   `json:"body"`
}

// emailToSend is the email a send carries: the
// provider's draft as it holds it, From as the provider verified it, or, when
// you edited it, every field as it stands on screen, checked. Errors are one
// plain sentence, with the address that is wrong.
func emailToSend(app string, d *fact.Draft, edit *semperv1.DraftEdit) (json.RawMessage, error) {
	var raw email
	if err := json.Unmarshal(d.Raw, &raw); err != nil {
		return nil, failedPrecondition("Semper cannot read this draft. Send it in " + app + ".")
	}
	out := raw
	if d.From != "" {
		out.From = d.From
	}
	if edit != nil {
		var err error
		if out, err = edited(app, d, edit); err != nil {
			return nil, err
		}
	}
	if out.To == nil {
		out.To = []string{}
	}
	if out.Cc == nil {
		out.Cc = []string{}
	}
	return json.Marshal(out)
}

// edited checks an email you edited before it goes: From one of the verified
// addresses, at least one address in To, every address a plain email address,
// a message that is not empty.
func edited(app string, d *fact.Draft, e *semperv1.DraftEdit) (email, error) {
	bad := func(msg string) (email, error) { return email{}, invalid(msg) }
	out := email{From: d.From, Subject: e.Subject, Body: e.Body}
	if from := strings.TrimSpace(e.From); from != "" && !strings.EqualFold(from, d.From) {
		var ok bool
		for _, c := range d.FromChoices {
			if strings.EqualFold(from, c) {
				out.From, ok = c, true
				break
			}
		}
		if !ok {
			return bad("Send from an address " + app + " verified: " + strings.Join(append([]string{d.From}, others(d.FromChoices, d.From)...), " or ") + ".")
		}
	}
	var err error
	if out.To, err = addresses(e.To); err != nil {
		return email{}, err
	}
	if out.Cc, err = addresses(e.Cc); err != nil {
		return email{}, err
	}
	switch {
	case len(out.To) == 0:
		return bad("Add at least one address in To.")
	case len(out.To)+len(out.Cc) > maxDraftAddresses:
		return bad(fmt.Sprintf("Send to at most %d addresses.", maxDraftAddresses))
	case strings.ContainsAny(out.Subject, "\r\n"):
		return bad("Keep the subject on one line.")
	case utf8.RuneCountInString(out.Subject) > maxDraftSubject:
		return bad(fmt.Sprintf("The subject is longer than %d characters.", maxDraftSubject))
	case strings.TrimSpace(out.Body) == "":
		return bad("Write something in the message.")
	case utf8.RuneCountInString(out.Body) > maxDraftBody:
		return bad(fmt.Sprintf("The message is longer than %d characters.", maxDraftBody))
	}
	// What is not shown does not go: control characters and terminal escapes.
	out.Subject, out.Body = fact.Sanitize(out.Subject), fact.Sanitize(out.Body)
	return out, nil
}

// others is list without the one in any case.
func others(list []string, one string) []string {
	var out []string
	for _, s := range list {
		if !strings.EqualFold(s, one) {
			out = append(out, s)
		}
	}
	return out
}

// addresses trims each address, drops the empty ones and checks the rest.
func addresses(in []string) ([]string, error) {
	var out []string
	for _, a := range in {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		if !isEmailAddress(a) {
			return nil, invalid(fmt.Sprintf("%q is not an email address.", a))
		}
		out = append(out, a)
	}
	return out, nil
}

// isEmailAddress reports whether s is one plain email address, with no name
// and no brackets: at most 254 characters, a local part with no quotes, and a
// domain of two labels or more that ends in letters or punycode.
func isEmailAddress(s string) bool {
	if utf8.RuneCountInString(s) > 254 || strings.ContainsFunc(s, directional) || strings.ContainsFunc(s, unicode.IsSpace) {
		return false
	}
	a, err := mail.ParseAddress(s)
	if err != nil || a.Name != "" || a.Address != s {
		return false
	}
	labels := strings.Split(s[strings.LastIndex(s, "@")+1:], ".")
	if len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if l == "" || strings.HasPrefix(l, "-") || strings.HasSuffix(l, "-") ||
			strings.ContainsFunc(l, func(r rune) bool { return r != '-' && !unicode.In(r, unicode.L, unicode.M, unicode.Nd) }) {
			return false
		}
	}
	end := labels[len(labels)-1]
	if strings.HasPrefix(strings.ToLower(end), "xn--") {
		return true
	}
	return utf8.RuneCountInString(end) >= 2 && !strings.ContainsFunc(end, func(r rune) bool { return !unicode.In(r, unicode.L, unicode.M) })
}

// directional: the marks that change the direction of text, which can make
// an address read as another.
func directional(r rune) bool {
	return r == '\u061c' || r == '\u200e' || r == '\u200f' || (r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069')
}
