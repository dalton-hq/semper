package secrets

import (
	"regexp"
	"strings"
	"unicode"
)

// secretName is what a secret is called, at the end of a longer name too:
// DB_PASSWORD, clientSecret, AWS_SECRET_ACCESS_KEY, GH_TOKEN. Not "tokens",
// which is how much a model read.
const secretName = `(?:password|passwd|passphrase|[_-](?:pwd|pass|auth)|secret(?:[_-]\w+|key\w*)?|(?:api|access|private|signing|encryption|account)[_-]?key(?:[_-]?id)?|token)`

// credentialPatterns match text that looks like a password, a key or a token:
// a bearer credential, well-known key prefixes, a private key block, or a
// password in an address (DECISIONS 357).
var credentialPatterns = []*regexp.Regexp{
	bearer,
	regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{16,}`),
	regexp.MustCompile(`\b[sr]k_(live|test)_[A-Za-z0-9]{10,}`),
	regexp.MustCompile(`\bwhsec_[A-Za-z0-9+/=]{16,}`),
	regexp.MustCompile(`\b(ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`),
	regexp.MustCompile(`\bglpat-[A-Za-z0-9_\-]{16,}`),
	regexp.MustCompile(`\b(npm|hf)_[A-Za-z0-9]{24,}`),
	regexp.MustCompile(`\bpypi-[A-Za-z0-9_\-]{32,}`),
	regexp.MustCompile(`\bxox[abeposr]-[A-Za-z0-9\-]{10,}`),
	regexp.MustCompile(`\bxapp-[A-Za-z0-9\-]{16,}`),
	regexp.MustCompile(`\bA(KIA|SIA)[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bAIza[A-Za-z0-9_\-]{30,}`),
	regexp.MustCompile(`\bya29\.[A-Za-z0-9_\-]{20,}`),
	regexp.MustCompile(`\bdop_v1_[a-f0-9]{40,}`),
	regexp.MustCompile(`\bSG\.[A-Za-z0-9_\-]{16,}\.[A-Za-z0-9_\-]{16,}`),
	regexp.MustCompile(`\b\d{8,10}:AA[A-Za-z0-9_\-]{32,}`), // a Telegram bot's
	regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{8,}\.eyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}`),
	regexp.MustCompile(`\bAGE-SECRET-KEY-1[0-9A-Z]{20,}`),
	regexp.MustCompile(beginKey),
	regexp.MustCompile(`\bhooks\.slack\.com/(services|workflows|triggers)/\S`),
	regexp.MustCompile(`\bdiscord(app)?\.com/api/webhooks/\S`),
	regexp.MustCompile(`(?i)\bcurl\b.*\s(-u|--user)[\s=]*["']?[^\s:"']+:\S`),
	regexp.MustCompile(`(?i)\b(mysql|mariadb)\w*\b.*\s-p[^\s-]`),
	regexp.MustCompile(`(?i)\bauthorization["']?\s*[:=]\s*["']?(basic|bearer|token|digest|apikey)\s+\S`),
}

// named match the name of a secret with a word after it, and that word: an
// assignment, JSON or a header, a flag, XML. plain says which words are none.
var named = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(` + secretName + `)["']?\s*[:=]\s*(\S+)`),
	regexp.MustCompile(`(?i)(?:^|\s)--?(?:\w+-)*(password|passwd|passphrase|secret|token|api-key)\s+([^\s-]\S*)`),
	regexp.MustCompile(`(?i)<[\w:.-]*(` + secretName + `)(?:\s[^>]*)?>\s*([^<\s]+)`),
}

// inAddress matches user:password@host. A container's image has the same
// form, alpine:3.19@sha256:..., and holds none.
var inAddress = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.\-]*://[^\s/:@]*:[^\s/@]+@(sha256:)?`)

// plainWords are what people and programs say after the name of a secret when
// it is no secret: "FAIL: TestToken: got 3", "Pass --password only when asked",
// "token=None".
var plainWords = regexp.MustCompile(`(?i)^(none|null|nil|undefined|empty|unset|set|true|false|yes|no|on|off|ok|enabled|disabled|redacted|hidden|masked|` +
	`missing|invalid|expired|required|optional|wrong|incorrect|failed|accepted|rejected|valid|unexpected|expected|got|want|` +
	`is|was|are|were|be|has|had|have|must|should|can|cannot|could|may|might|will|would|does|do|did|not|only|when|if|unless|until|` +
	`for|to|from|and|or|the|a|an|in|with|without|which|that|this|at|as|by|of|because|instead|flag|field|option|value)$`)

var fewDigits = regexp.MustCompile(`^\d{1,7}$`)

// plain reports whether the word after a secret's name is no secret itself.
func plain(name, word string) bool {
	word = strings.TrimFunc(word, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	return word == "" || plainWords.MatchString(word) ||
		strings.EqualFold(name, "token") && fewDigits.MatchString(word) // max_token=4096
}

const beginKey = `-----BEGIN [A-Z ]*PRIVATE KEY( BLOCK)?-----`

// endKey is the last line of a private key: with no first line before it,
// everything up to it is the key.
var endKey = regexp.MustCompile(`-----END [A-Z ]*PRIVATE KEY( BLOCK)?-----`)

// LooksLikeCredential reports whether text looks like it holds a password,
// a key or a token, or holds a secret registered in reg (nil: patterns only).
// Text that goes to agents, such as a group's note, is refused when it does:
// Semper never sends a secret to an agent.
func LooksLikeCredential(text string, reg *Registry) bool {
	if reg != nil && reg.Scrub(text) != text {
		return true
	}
	for _, re := range credentialPatterns {
		if re.MatchString(text) {
			return true
		}
	}
	for _, m := range inAddress.FindAllStringSubmatch(text, -1) {
		if m[1] == "" {
			return true
		}
	}
	for _, re := range named {
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			if !plain(m[1], m[2]) {
				return true
			}
		}
	}
	return false
}

// LeftOut stands where a line that looked like a secret was.
const LeftOut = "[left out: this line looks like a secret]"

// HideLines replaces every line that looks like a credential, and a private
// key from its first line to its last: for what a program printed, which
// nobody read before it is shown (DECISIONS 353). The text can be the end of a
// longer one, and begin in the middle of a key.
func HideLines(text string) string {
	lines, out := strings.Split(text, "\n"), []string{}
	for i, l := range lines {
		if strings.Contains(l, "-----BEGIN ") {
			break
		}
		if endKey.MatchString(l) {
			lines, out = lines[i+1:], []string{LeftOut}
			break
		}
	}
	inKey := false
	for _, l := range lines {
		switch {
		case inKey:
			inKey = !strings.Contains(l, "-----END ")
			continue
		case LooksLikeCredential(l, nil):
			inKey = strings.Contains(l, "-----BEGIN ") && !strings.Contains(l, "-----END ")
			if n := len(out); n == 0 || out[n-1] != LeftOut {
				out = append(out, LeftOut)
			}
		default:
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}
