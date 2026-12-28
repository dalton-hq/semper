package botconn

import (
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/secrets"
)

// What a person may type.
const (
	MaxName  = 60   // characters in a connector's name
	MaxURL   = 2000 // characters in its address
	minToken = 8    // a shorter one would hide common words from logs, and is no token
	maxToken = 3000 // what the keychain of every system holds
)

// target is a connector's checked address. Its token goes to this scheme,
// host and port and nowhere else.
type target struct {
	url      string // as kept: the scheme and host in lower case, the rest as typed
	scheme   string
	host     string
	port     string
	loopback bool
}

// secretQuery is a query parameter that holds a key by its name. An address
// is kept in the database, so a key must not be part of it.
var secretQuery = regexp.MustCompile(`(?i)key|token|secret|passw|auth|sig`)

// parseAddress checks a connector's address: https, or http on this computer.
func parseAddress(raw string) (target, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return target{}, input("Give the connector's address, such as https://mcp.example.com/mcp.")
	}
	if utf8.RuneCountInString(raw) > MaxURL {
		return target{}, input("That address is too long: the most is " + strconv.Itoa(MaxURL) + " characters.")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Opaque != "" || u.Hostname() == "" {
		return target{}, input("That is not an address. Use one such as https://mcp.example.com/mcp.")
	}
	u.Host = strings.ToLower(u.Host)
	t := target{scheme: u.Scheme, host: u.Hostname(), port: portOf(u)}
	t.loopback = isLoopback(t.host)
	switch {
	case u.User != nil:
		return target{}, input("Leave the name and password out of the address. Paste a token instead.")
	case u.Fragment != "" || strings.Contains(raw, "#"):
		return target{}, input("Leave out the # and what follows it.")
	case u.Scheme != "https" && u.Scheme != "http":
		return target{}, input("Use an address that starts with https://.")
	case u.Scheme == "http" && !t.loopback:
		return target{}, input("Use https. Plain http works only for a server on this computer.")
	}
	if n, err := strconv.Atoi(t.port); err != nil || n < 1 || n > 65535 {
		return target{}, input("The port in that address is not a port.")
	}
	for name := range u.Query() {
		if secretQuery.MatchString(name) {
			return target{}, input("That address has a key in it. Take it out of the address, and paste it as the token.")
		}
	}
	if secrets.LooksLikeCredential(raw, nil) {
		return target{}, input("That address looks like it has a key in it. Take it out of the address, and paste it as the token.")
	}
	t.url = u.String()
	return t, nil
}

func portOf(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// is reports whether u is at the connector's own door: the same scheme, host
// and port.
func (t target) is(u *url.URL) bool {
	return u.User == nil && t.host != "" && u.Scheme == t.scheme && strings.EqualFold(u.Hostname(), t.host) && portOf(u) == t.port
}

// origin is the scheme, host and port, as in https://mcp.example.com.
func (t target) origin() string {
	u, err := url.Parse(t.url)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// shown is the host as people read it.
func (t target) shown() string {
	return strings.TrimPrefix(strings.TrimPrefix(t.origin(), "https://"), "http://")
}

// maySignInAt reports whether a sign-in may talk to u: another host is fine,
// over https. Plain http is for a sign-in server on this computer, and only
// when the connector is on this computer too.
func (t target) maySignInAt(u *url.URL) bool {
	if u == nil || u.User != nil || u.Hostname() == "" {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && t.loopback && isLoopback(u.Hostname())
}

func (t target) maySignInAtURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && t.maySignInAt(u)
}

// cleanName is a connector's name as kept: one line of text.
func cleanName(raw string) (string, error) {
	name := strings.Join(strings.Fields(fact.Sanitize(raw)), " ")
	switch {
	case name == "":
		return "", input("Give the connector a name.")
	case utf8.RuneCountInString(name) > MaxName:
		return "", input("That name is too long: the most is " + strconv.Itoa(MaxName) + " characters.")
	}
	return name, nil
}

// cleanToken is a pasted token, without the "Bearer" people copy with it.
func cleanToken(raw string) (string, error) {
	t := strings.TrimSpace(raw)
	if len(t) > 7 && strings.EqualFold(t[:7], "bearer ") {
		t = strings.TrimSpace(t[7:])
	}
	if t == "" {
		return "", nil
	}
	for _, r := range t {
		if r <= ' ' || r > '~' {
			return "", input("That is not a token: it has a space or a character no token has. Copy it again.")
		}
	}
	switch {
	case len(t) < minToken:
		return "", input("That token is too short for Semper to keep it out of its logs. Use one of at least " + strconv.Itoa(minToken) + " characters.")
	case len(t) > maxToken:
		return "", input("That token is too long for your keychain. The most is " + strconv.Itoa(maxToken) + " characters.")
	}
	return t, nil
}
