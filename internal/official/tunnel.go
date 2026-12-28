package official

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/provider/connector"
)

// Semper's own tunnel (DECISIONS 282): a Cloudflare quick tunnel Semper runs
// itself (internal/tunnel), the default door while the Semper relay has no
// domain. Like your own address (281), TLS ends at Cloudflare, which hands
// each request to the door on 127.0.0.1 and can read it.

// TunnelDomain is where Cloudflare's quick tunnels have their addresses.
const TunnelDomain = "trycloudflare.com"

// TunnelBase is a quick tunnel's public origin, https://<name>.trycloudflare.com,
// for the host cloudflared reported. "" for any other host, so Semper names
// and calls nothing else.
func TunnelBase(host string) string {
	h := strings.ToLower(host)
	label, ok := strings.CutSuffix(h, "."+TunnelDomain)
	if !ok || label == "" || strings.ContainsAny(label, ".:") {
		return ""
	}
	base, err := NormalizeAddress("https://" + h)
	if err != nil {
		return ""
	}
	return base
}

// TunnelDoorCheckCall is the call the tunnel's door check makes, for
// Settings, Usage.
const TunnelDoorCheckCall = "GET https://<your tunnel's address>/.well-known/oauth-protected-resource/mcp/<platform>"

// CheckTunnelDoor is CheckDoor through Semper's own tunnel: out to the
// internet, through Cloudflare, back to this very door, the way a platform
// reaches it. The only address it ever calls is a quick tunnel's.
func CheckTunnelDoor(ctx context.Context, client *http.Client, base string, p connector.Platform, nonce string, now time.Time) DoorCheck {
	return checkDoor(ctx, client, base, p, nonce, now, tunnelDoor)
}

var tunnelDoor = doorWords{
	call:      TunnelDoorCheckCall,
	noBase:    "Semper does not have the tunnel's address yet. Wait for its light, then check again.",
	notOurs:   "Semper checks only its own tunnel's address on " + TunnelDomain + ".",
	host:      func(u *url.URL) bool { return TunnelBase(u.Host) == "https://"+u.Host },
	noDNS:     "Semper could not find %s yet: Cloudflare can take a minute to publish a new address.",
	badCert:   "%s answered without a valid certificate yet. Cloudflare can take a minute: check again soon.",
	unreached: "Semper could not reach %s through Cloudflare. Check this computer's internet connection, then check again.",
	notUs:     "Something answers at %s, but it is not this Semper.",
	ok:        "The door answers at %s. Semper checked through its Cloudflare tunnel, the same way %s reaches it.",
}
