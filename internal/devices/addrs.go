package devices

import (
	"net"
	"net/netip"
	"slices"
	"strconv"
)

// Routes a device reaches this Semper by. The relay is not built.
const (
	RouteHomeNetwork = "home_network"
	RouteTailnet     = "tailnet"
	RouteLoopback    = "loopback" // this computer: tests, or `tailscale serve --tcp` forwarding to the door
)

var (
	tailnet4 = netip.MustParsePrefix("100.64.0.0/10")       // Tailscale's CGNAT range
	tailnet6 = netip.MustParsePrefix("fd7a:115c:a1e0::/48") // Tailscale's IPv6 range
)

// RouteOf says which route an address belongs to, or "" for one the device
// door never serves: a public address, link-local, multicast or unspecified.
func RouteOf(a netip.Addr) string {
	a = a.Unmap()
	switch {
	case !a.IsValid():
		return ""
	case a.IsLoopback():
		return RouteLoopback
	case tailnet4.Contains(a) || tailnet6.Contains(a):
		return RouteTailnet
	case a.IsPrivate():
		return RouteHomeNetwork
	}
	return ""
}

// routeOfAddr is RouteOf for a net.Addr from a connection.
func routeOfAddr(a net.Addr) string {
	ap, err := netip.ParseAddrPort(a.String())
	if err != nil {
		return ""
	}
	return RouteOf(ap.Addr())
}

// Addresses is where a device on the home network or the tailnet can reach
// the door on port: this computer's IPv4 addresses on those routes, the
// home network first. Loopback is left out: a phone never reaches it.
func Addresses(port int) []string {
	ifaces, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	return addressesFrom(ifaces, port)
}

func addressesFrom(addrs []net.Addr, port int) []string {
	var home, tail []string
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip, ok := netip.AddrFromSlice(ipn.IP)
		if !ok || !ip.Unmap().Is4() {
			continue
		}
		hp := net.JoinHostPort(ip.Unmap().String(), strconv.Itoa(port))
		switch RouteOf(ip) {
		case RouteHomeNetwork:
			home = append(home, hp)
		case RouteTailnet:
			tail = append(tail, hp)
		}
	}
	slices.Sort(home)
	slices.Sort(tail)
	return slices.Compact(append(home, tail...))
}
