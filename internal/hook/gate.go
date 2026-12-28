package hook

import (
	"strings"
	"time"
)

// Gate is what Decide needs of the hook that won the match.
type Gate struct {
	State             string
	ConfirmationsLeft int
	Limits            Limits
	AnyThread         bool
}

// Counts are this hook's recent fires and matches, from the hook events as
// they are at the input, so Decide stays pure.
type Counts struct {
	Hour       int // fires in the last hour
	Day        int // fires in the last 24 hours
	SenderHour int // fires for this sender in the last hour
	AllHour    int // fires of every hook in the last hour
	Recent     int // matches that were not skipped in the last BurstWindow
}

// Decide says what Semper does with one matched event, and why
// : skip it, hold it, wait for a click, or fire.
// Skips come first, then holds, so nothing a person should see is lost;
// a limit never drops anything.
func Decide(g Gate, e Event, c Counts, at time.Time) (decision, reason string) {
	switch g.State {
	case StateOn:
	case StatePaused:
		return Skipped, ReasonPaused
	default:
		return Skipped, ReasonOff
	}
	if e.Kind == KindEmail {
		if e.OwnAddress {
			return Skipped, ReasonOwnAddress
		}
		if r := Automatic(e); r != "" {
			return Skipped, r
		}
		if !g.AnyThread && (strings.TrimSpace(e.InReplyTo) != "" || strings.TrimSpace(e.References) != "") {
			return Skipped, ReasonReply
		}
	}
	if !e.Verified {
		return Held, ReasonNotVerified
	}
	if e.Kind == KindEmail && !e.ReceivedAt.IsZero() && at.Sub(e.ReceivedAt) > LateAfter {
		return Held, ReasonLate
	}
	l := g.Limits.Clamp()
	switch {
	case c.Recent >= BurstMatches:
		return Held, ReasonBurst
	case c.Day >= l.PerDay:
		return Held, ReasonDailyCap
	case c.Hour >= l.PerHour, c.SenderHour >= l.PerSenderHour, c.AllHour >= MaxAllPerHour:
		return Held, ReasonOverLimit
	}
	if g.ConfirmationsLeft > 0 {
		return Confirm, ""
	}
	return Fire, ""
}

// Automatic says why an email is automatic, or "" when a person wrote it
// : an automatic reply (RFC 3834), a list (RFC 2919), bulk mail
// (RFC 2076), a bounce, or a no-reply sender.
func Automatic(e Event) string {
	if v := strings.ToLower(strings.TrimSpace(e.AutoSubmitted)); v != "" && v != "no" {
		return ReasonAutoReply
	}
	if e.ListHeader != "" {
		return ReasonNewsletter
	}
	switch strings.ToLower(strings.TrimSpace(e.Precedence)) {
	case "bulk", "list", "junk":
		return ReasonBulk
	}
	if strings.TrimSpace(e.ReturnPath) == "<>" {
		return ReasonBounce
	}
	local := strings.ToLower(e.From)
	if i := strings.LastIndexByte(local, '@'); i >= 0 {
		local = local[:i]
	}
	switch {
	case local == "mailer-daemon" || local == "postmaster":
		return ReasonBounce
	case strings.HasPrefix(local, "owner-") || strings.HasSuffix(local, "-request"):
		return ReasonNewsletter
	case strings.Contains(local, "noreply") || strings.Contains(local, "no-reply") || strings.Contains(local, "donotreply") || strings.Contains(local, "do-not-reply"):
		return ReasonNoReply
	}
	return ""
}

// VerifySender reports whether the person's own mail server, by its id
// trusted, said the sender passed DMARC for the From domain, or passed DKIM
// with a signing domain aligned to it (RFC 8601). Only the topmost header
// with the trusted id counts: the server adds its own on top, and a copy
// further down may be forged. With no trusted id nothing is verified.
func VerifySender(trusted, from string, headers []string) bool {
	trusted = strings.ToLower(strings.TrimSpace(trusted))
	fromDomain := domainOf(strings.ToLower(from))
	if trusted == "" || fromDomain == "" {
		return false
	}
	for _, h := range headers {
		parts := strings.Split(stripComments(h), ";")
		if id := strings.Fields(strings.ToLower(parts[0])); len(id) == 0 || id[0] != trusted {
			continue
		}
		for _, p := range parts[1:] {
			method, result, props := parseResult(p)
			if result != "pass" {
				continue
			}
			switch method {
			case "dmarc":
				if props["header.from"] == fromDomain {
					return true
				}
			case "dkim":
				d := props["header.d"]
				if d == "" {
					d = domainOf(props["header.i"])
				}
				if inDomain(fromDomain, d) {
					return true
				}
			}
		}
		return false // the topmost trusted header decides
	}
	return false
}

// stripComments removes RFC 5322 comments in parentheses, nested too.
func stripComments(s string) string {
	var b strings.Builder
	depth := 0
	for _, r := range s {
		switch {
		case r == '(':
			depth++
		case r == ')' && depth > 0:
			depth--
		case depth == 0:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// parseResult reads "dkim=pass header.d=acme.com header.s=x".
func parseResult(s string) (method, result string, props map[string]string) {
	props = map[string]string{}
	f := strings.Fields(strings.ToLower(s))
	if len(f) == 0 {
		return "", "", props
	}
	method, result, _ = strings.Cut(f[0], "=")
	for _, kv := range f[1:] {
		if k, v, ok := strings.Cut(kv, "="); ok {
			props[k] = strings.Trim(v, `"`)
		}
	}
	return method, result, props
}
