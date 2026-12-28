package hook

import (
	"fmt"
	"strings"
	"unicode"
)

// Rule is a hook's rule, version 1: every condition must match,
// and each list matches any of its items. No model.
type Rule struct {
	// From: addresses ("dana@acme.com") or domains ("acme.com", "@acme.com").
	From []string `json:"from,omitempty"`
	// Words: the subject or the text holds any of these words.
	Words []string `json:"words,omitempty"`
	// Except: never from these addresses or domains.
	Except []string `json:"except,omitempty"`
	// Folder: the folder or Gmail label to watch; empty is the Inbox.
	Folder string `json:"folder,omitempty"`
	// AnyThread: replies match too. Off by default: new conversations only,
	// so a reply stays with whoever handles the thread.
	AnyThread bool `json:"any_thread,omitempty"`
}

// Inbox is the folder a rule watches unless it names another.
const Inbox = "INBOX"

// WatchedFolder is the folder the rule watches.
func (r Rule) WatchedFolder() string {
	if f := strings.TrimSpace(r.Folder); f != "" {
		return f
	}
	return Inbox
}

// Clean trims and lower-cases the lists and drops empty items, so equal
// rules hash the same.
func (r Rule) Clean() Rule {
	clean := func(list []string, lower bool) []string {
		var out []string
		seen := map[string]bool{}
		for _, s := range list {
			s = strings.TrimSpace(s)
			if lower {
				s = strings.ToLower(s)
			}
			if s == "" || seen[strings.ToLower(s)] {
				continue
			}
			seen[strings.ToLower(s)] = true
			out = append(out, s)
		}
		return out
	}
	return Rule{From: clean(r.From, true), Words: clean(r.Words, false), Except: clean(r.Except, true),
		Folder: strings.TrimSpace(r.Folder), AnyThread: r.AnyThread}
}

// freeMail are domains shared by many people: DMARC proves the domain, not
// the person, so a rule names full addresses there.
var freeMail = map[string]bool{
	"gmail.com": true, "googlemail.com": true, "outlook.com": true, "hotmail.com": true, "live.com": true, "msn.com": true,
	"icloud.com": true, "me.com": true, "mac.com": true, "yahoo.com": true, "ymail.com": true, "aol.com": true,
	"proton.me": true, "protonmail.com": true, "pm.me": true, "gmx.com": true, "gmx.net": true, "mail.com": true,
	"zoho.com": true, "yandex.com": true, "fastmail.com": true, "hey.com": true, "qq.com": true, "163.com": true,
}

// Problem is why a rule cannot be saved, as one plain sentence for the
// person: the API and the CLI show it as it is.
type Problem string

func (p Problem) Error() string { return string(p) }

func problemf(format string, args ...any) Problem { return Problem(fmt.Sprintf(format, args...)) }

// Validate refuses a rule Semper would not run, with words for the person.
func Validate(kind string, r Rule) error {
	r = r.Clean()
	switch kind {
	case KindWebhook:
		if len(r.From) > 0 || len(r.Except) > 0 || r.Folder != "" {
			return Problem("A webhook has no sender or folder: use words, or leave the rule empty for every delivery.")
		}
		return nil
	case KindEmail:
	default:
		return problemf("A hook listens to email or a webhook, not %q.", kind)
	}
	if len(r.From) == 0 && (r.Folder == "" || strings.EqualFold(r.Folder, Inbox)) {
		return Problem("Say who the email is from, or name a folder or label to watch.")
	}
	for _, s := range r.Except {
		if addr, domain := parseSender(s); addr == "" && domain == "" {
			return problemf("%q is not an address or a domain.", s)
		}
	}
	for _, s := range r.From {
		addr, domain := parseSender(s)
		switch {
		case addr == "" && domain == "":
			return problemf("%q is not an address or a domain.", s)
		case addr == "" && freeMail[domain]:
			return problemf("Many people use %s. Name full addresses, like dana@%s.", domain, domain)
		}
	}
	return nil
}

// parseSender reads one list item: an address, or a domain.
func parseSender(s string) (addr, domain string) {
	s = strings.ToLower(strings.TrimSpace(s))
	if i := strings.LastIndexByte(s, '@'); i > 0 {
		local, d := s[:i], s[i+1:]
		if validDomain(d) && local != "" && !strings.ContainsAny(local, " <>()") {
			return s, d
		}
		return "", ""
	}
	s = strings.TrimPrefix(s, "@")
	if validDomain(s) {
		return "", s
	}
	return "", ""
}

func validDomain(d string) bool {
	if !strings.Contains(d, ".") || strings.HasPrefix(d, ".") || strings.HasSuffix(d, ".") || len(d) > 253 {
		return false
	}
	for _, r := range d {
		if !(r == '.' || r == '-' || unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return false
		}
	}
	return true
}

func domainOf(addr string) string {
	if i := strings.LastIndexByte(addr, '@'); i >= 0 {
		return strings.ToLower(addr[i+1:])
	}
	return ""
}

// fromMatches reports whether a sender matches one list item: the same
// address, or the domain or one of its subdomains.
func fromMatches(item, from string) bool {
	addr, domain := parseSender(item)
	from = strings.ToLower(strings.TrimSpace(from))
	if addr != "" {
		return from == addr
	}
	return domain != "" && inDomain(domainOf(from), domain)
}

// inDomain: d is domain or a subdomain of it.
func inDomain(d, domain string) bool {
	return d != "" && (d == domain || strings.HasSuffix(d, "."+domain))
}

// Match reports whether an event matches a hook's rule: the person's
// conditions only. The always-on skips are Decide's.
func Match(kind string, r Rule, e Event) bool {
	if e.Kind != kind {
		return false
	}
	r = r.Clean()
	if kind == KindEmail {
		if !inFolder(r.WatchedFolder(), e) {
			return false
		}
		if len(r.From) > 0 && !anyOf(r.From, func(s string) bool { return fromMatches(s, e.From) }) {
			return false
		}
		if anyOf(r.Except, func(s string) bool { return fromMatches(s, e.From) }) {
			return false
		}
	}
	if len(r.Words) > 0 {
		hay := strings.ToLower(e.Subject + "\n" + e.Text)
		if !anyOf(r.Words, func(w string) bool { return hasWord(hay, strings.ToLower(w)) }) {
			return false
		}
	}
	return true
}

func inFolder(folder string, e Event) bool {
	if strings.EqualFold(e.Folder, folder) {
		return true
	}
	for _, l := range e.Labels {
		if strings.EqualFold(strings.TrimPrefix(l, `\`), folder) {
			return true
		}
	}
	return false
}

func anyOf(list []string, f func(string) bool) bool {
	for _, s := range list {
		if f(s) {
			return true
		}
	}
	return false
}

// hasWord finds w in hay with no letter or digit right before or after it,
// so "voice" does not match "invoice". Both are lower case.
func hasWord(hay, w string) bool {
	if w == "" {
		return false
	}
	for from := 0; ; {
		i := strings.Index(hay[from:], w)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(w)
		if !wordChar(lastRune(hay[:i])) && !wordChar(firstRune(hay[end:])) {
			return true
		}
		from = i + 1
	}
}

func wordChar(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

func lastRune(s string) rune {
	for i := len(s) - 1; i >= 0; i-- {
		if r := rune(s[i]); r < 0x80 || s[i] >= 0xc0 {
			return []rune(s[i:])[0]
		}
	}
	return 0
}

func firstRune(s string) rune {
	for _, r := range s {
		return r
	}
	return 0
}
