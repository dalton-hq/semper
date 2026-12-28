package official

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
)

// Your own address (DECISIONS 281): the third public door, for testing. The
// person runs a tunnel that gives them an https address, such as a
// Cloudflare quick tunnel, points it at Semper's door on 127.0.0.1, and
// pastes the address. Like Funnel, TLS ends outside Semper and the tunnel
// hands each request over from 127.0.0.1. Unlike Funnel and the relay,
// whatever runs the address can read what passes through it. Semper shows
// a command and never runs it.

// AddressCommand is the example command the setup shows: a Cloudflare quick
// tunnel to Semper's door. It needs no account. Semper never runs it.
func AddressCommand(port int) string {
	return fmt.Sprintf("cloudflared tunnel --url http://127.0.0.1:%d", port)
}

// AddressWords is the one refusal for an address Semper cannot use.
const AddressWords = "Paste only the https address your tunnel shows, such as https://your-name.trycloudflare.com."

// NormalizeAddress checks the address the person pasted and writes it one
// way: https://host or https://host:port, lowercase, with no path, query,
// fragment or user. The host is a DNS name with at least one dot, never an
// IP address. Port 443 is left out. Anything else is refused with
// AddressWords.
func NormalizeAddress(raw string) (string, error) {
	refuse := provider.Words(AddressWords)
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 300 || strings.ContainsAny(s, "?#@\\ \t\r\n") {
		return "", refuse
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		(u.Path != "" && u.Path != "/") || u.RawPath != "" {
		return "", refuse
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if !dnsName(host) {
		return "", refuse
	}
	port := u.Port()
	if strings.HasSuffix(u.Host, ":") {
		return "", refuse // a colon with no port
	}
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return "", refuse
		}
	}
	if port == "" || port == "443" {
		return "https://" + host, nil
	}
	return "https://" + host + ":" + port, nil
}

// dnsName reports whether host is a DNS name of letters, digits and
// hyphens, with at least two labels, and not an IP address.
func dnsName(host string) bool {
	if host == "" || len(host) > 253 || !strings.Contains(host, ".") {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

// AddressDoorCheckCall is the call the address door check makes, for
// Settings, Usage.
const AddressDoorCheckCall = "GET https://<your own address>/.well-known/oauth-protected-resource/mcp/<platform>"

// CheckAddressDoor is CheckDoor through the person's own address: the call
// goes out to the internet, through whatever runs the address, back to this
// very door, the way a platform reaches it. The only address it ever calls
// is base, which must be written as NormalizeAddress writes it.
func CheckAddressDoor(ctx context.Context, client *http.Client, base string, p connector.Platform, nonce string, now time.Time) DoorCheck {
	return checkDoor(ctx, client, base, p, nonce, now, addressDoor(base))
}

func addressDoor(base string) doorWords {
	return doorWords{
		call:    AddressDoorCheckCall,
		noBase:  "Paste your address first, then check again.",
		notOurs: "Semper checks only the address you gave it, written as https://name or https://name:port.",
		host: func(u *url.URL) bool {
			n, err := NormalizeAddress(base)
			return err == nil && n == base && "https://"+u.Host == base
		},
		noDNS:     "Semper could not find %s. Check that your tunnel still runs and gives this address, then check again.",
		badCert:   "%s answered without a valid certificate. Check the address your tunnel shows, then check again.",
		unreached: "Semper could not reach %s. Check that your tunnel runs and points at Semper's door, then check again.",
		notUs:     "Something answers at %s, but it is not this Semper. Check that your tunnel points at Semper's door.",
		ok:        "The door answers at %s. Semper checked through your own address, the same way %s reaches it.",
	}
}
