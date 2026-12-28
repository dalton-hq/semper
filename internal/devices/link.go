package devices

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"
)

// LinkVersion is the pairing link's version.
const LinkVersion = "1"

// Link is the pairing offer as the QR code carries it:
//
//	semper://pair?v=1&d=<daemon id>&o=<offer id>&s=<offer secret>&a=<host:port,...>&n=<name>
//
// The link does nothing by itself: a device that opens it
// shows the pairing screen, and the person confirms on this computer.
type Link struct {
	DaemonID  string   // the hash of the device door's key: the device pins it
	OfferID   string   // which offer
	Secret    string   // the offer's secret, base64url: proves the device saw the code
	Addresses []string // host:port, home network first, then the tailnet
	Name      string   // this computer's name
}

// String is the link.
func (l Link) String() string {
	q := url.Values{}
	q.Set("v", LinkVersion)
	q.Set("d", l.DaemonID)
	q.Set("o", l.OfferID)
	q.Set("s", l.Secret)
	q.Set("a", strings.Join(l.Addresses, ","))
	if l.Name != "" {
		q.Set("n", l.Name)
	}
	return "semper://pair?" + q.Encode()
}

// ErrNotALink refuses what is not a pairing link Semper understands.
var ErrNotALink = errors.New("not a Semper pairing link")

// ParseLink reads a pairing link. It checks the shape only: whether the
// offer is open is for the daemon to say.
func ParseLink(s string) (Link, error) {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Scheme != "semper" || (u.Host != "pair" && u.Opaque != "pair") {
		return Link{}, ErrNotALink
	}
	q := u.Query()
	if q.Get("v") != LinkVersion {
		return Link{}, fmt.Errorf("%w: this app reads version %s; update it", ErrNotALink, LinkVersion)
	}
	l := Link{DaemonID: q.Get("d"), OfferID: q.Get("o"), Secret: q.Get("s"), Name: q.Get("n")}
	if len(l.DaemonID) != 43 || l.OfferID == "" || len(l.OfferID) > 64 || l.Secret == "" || len(l.Secret) > 128 {
		return Link{}, ErrNotALink
	}
	if utf8.RuneCountInString(l.Name) > 120 {
		return Link{}, ErrNotALink
	}
	for _, a := range strings.Split(q.Get("a"), ",") {
		if a == "" {
			continue
		}
		host, port, err := net.SplitHostPort(a)
		if err != nil || net.ParseIP(host) == nil {
			return Link{}, fmt.Errorf("%w: the address %q is not an IP address and a port", ErrNotALink, a)
		}
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return Link{}, fmt.Errorf("%w: the address %q has no port", ErrNotALink, a)
		}
		l.Addresses = append(l.Addresses, a)
	}
	if len(l.Addresses) == 0 || len(l.Addresses) > 8 {
		return Link{}, fmt.Errorf("%w: it names no address to reach this Semper", ErrNotALink)
	}
	return l, nil
}
