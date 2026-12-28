package official

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/usage"
)

// The public door (DECISIONS 199): Claude and ChatGPT reach Semper only
// over the public internet, on port 443, so the person's own Tailscale
// Funnel carries Semper's MCP port there. Semper shows the command and
// never runs it; it reads what Funnel carries, and checks its own address.

// FunnelCommand is the exact command that carries Semper's MCP port to the
// public internet, at https://<this computer's tailnet name>, on 443.
func FunnelCommand(port int) string { return fmt.Sprintf("tailscale funnel --bg %d", port) }

// FunnelOffCommand stops it.
const FunnelOffCommand = "tailscale funnel --https=443 off"

// FunnelStatusCall is the read Semper makes, for Settings, Usage.
const FunnelStatusCall = "tailscale funnel status --json"

// Funnel is what Semper learned about the public door from Tailscale.
type Funnel struct {
	Tailscale
	// Public: Funnel is on for this computer on 443 and carries Semper's port.
	Public bool
	// TailnetOnly: Tailscale serves Semper's port on the tailnet, not in public.
	TailnetOnly bool
}

// PublicBase is https://<name> while Funnel carries Semper, else "".
func (f Funnel) PublicBase() string {
	if !f.Public || f.DNSName == "" {
		return ""
	}
	return "https://" + f.DNSName
}

// serveConfig is the part of `tailscale funnel status --json` Semper reads.
type serveConfig struct {
	TCP map[string]struct {
		HTTPS bool `json:"HTTPS"`
	} `json:"TCP"`
	Web map[string]struct {
		Handlers map[string]struct {
			Proxy string `json:"Proxy"`
		} `json:"Handlers"`
	} `json:"Web"`
	AllowFunnel map[string]bool `json:"AllowFunnel"`
}

// DetectFunnel reads `tailscale status --json` and `tailscale funnel status
// --json`, which only read. port is Semper's MCP port, and socket the
// door's private one, "" for none: on Linux root can point Funnel there.
func DetectFunnel(ctx context.Context, bin string, run Runner, port int, socket string) Funnel {
	if bin == "" {
		bin = tailscaleBinary()
	}
	f := Funnel{Tailscale: DetectTailscale(ctx, bin, run)}
	if f.Problem != "" {
		return f
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// It may exit non-zero with its answer: the answer is what counts.
	out, _ := run(ctx, bin, "funnel", "status", "--json")
	var cfg serveConfig
	if json.Unmarshal(out, &cfg) != nil {
		f.Problem = "Tailscale did not say what Funnel carries. Update Tailscale, then look again."
		return f
	}
	hostPort := f.DNSName + ":443"
	carries := false
	if web, ok := cfg.Web[hostPort]; ok {
		if h, ok := web.Handlers["/"]; ok {
			carries = proxiesTo(h.Proxy, port) || socket != "" && h.Proxy == "unix:"+socket
		}
	}
	switch {
	case carries && cfg.AllowFunnel[hostPort]:
		f.Public = true
	case carries:
		f.TailnetOnly = true
		f.Problem = "Tailscale serves Semper on your tailnet only, so Claude and ChatGPT cannot reach it. Run the Funnel command below."
	case cfg.AllowFunnel[hostPort]:
		f.Problem = fmt.Sprintf("Funnel is on for this computer, but it carries something else, not Semper's port %d. Semper changes nothing there: run the command below only if nothing else needs it.", port)
	default:
		f.Problem = "Funnel is off, so Claude and ChatGPT cannot reach Semper. Run the command below in Terminal."
	}
	return f
}

// proxiesTo reports whether a serve handler's proxy is this computer's port.
func proxiesTo(proxy string, port int) bool {
	if !strings.Contains(proxy, "://") {
		proxy = "http://" + proxy
	}
	u, err := url.Parse(proxy)
	if err != nil || u.Scheme != "http" || (u.Path != "" && u.Path != "/") {
		return false
	}
	h := u.Hostname()
	return (h == "127.0.0.1" || h == "localhost") && u.Port() == strconv.Itoa(port)
}

// DoorCheck is how Semper's call to its own public address went.
type DoorCheck struct {
	OK    bool
	Words string
	At    time.Time
}

// DoorCheckCall is the call the check makes, for Settings, Usage.
const DoorCheckCall = "GET https://<this computer's tailnet name>/.well-known/oauth-protected-resource/mcp/<platform>"

// CheckDoor calls the door's own public address for one platform, as a
// platform would discover it, and checks that this very server answered:
// the nonce comes back (CheckHeader) and the document names the platform's
// address. It sends no credential and follows no redirect. The only host
// it ever calls is this computer's own tailnet name.
func CheckDoor(ctx context.Context, client *http.Client, base string, p connector.Platform, nonce string, now time.Time) DoorCheck {
	return checkDoor(ctx, client, base, p, nonce, now, funnelDoor)
}

// RelayDoorCheckCall is the call the relay's door check makes, for Settings, Usage.
const RelayDoorCheckCall = "GET https://<your address on the Semper relay>/.well-known/oauth-protected-resource/mcp/<platform>"

// CheckRelayDoor is CheckDoor through the Semper relay (DECISIONS 230): the
// call goes out to the internet, through the relay and its tunnel, back to
// this very door, the way a platform reaches it. The only host it ever
// calls is this Semper's own name on the relay, <id>.<domain>.
func CheckRelayDoor(ctx context.Context, client *http.Client, base, domain string, p connector.Platform, nonce string, now time.Time) DoorCheck {
	return checkDoor(ctx, client, base, p, nonce, now, relayDoor(domain))
}

// doorWords is what one way to the door says, and which hosts it checks.
type doorWords struct {
	call, noBase, notOurs string
	// host reports whether the address is one this door may call: its
	// host, and a port only where the door has one.
	host                      func(*url.URL) bool
	noDNS, badCert, unreached string // %s: the host
	notUs                     string // %s: the host
	ok                        string // %s: the address, then the platform's app
}

var funnelDoor = doorWords{
	call:      DoorCheckCall,
	noBase:    "Semper does not know its public address yet: turn Funnel on, then look again.",
	notOurs:   "Semper checks only its own Tailscale address.",
	host:      func(u *url.URL) bool { return u.Port() == "" && strings.HasSuffix(u.Host, ".ts.net") },
	noDNS:     "%s has no address yet. Funnel can take a few minutes after it is turned on: look again soon.",
	badCert:   "%s answered without a valid certificate. Run the Funnel command again, then look again.",
	unreached: "Semper could not reach %s. Check that Funnel is on, then look again.",
	notUs:     "Something answers at %s, but it is not this Semper. Check what Funnel carries.",
	ok:        "The door answers at %s. Semper checked from this computer, so Tailscale may have carried the check inside your tailnet: %s connecting is the last proof.",
}

func relayDoor(domain string) doorWords {
	return doorWords{
		call:    RelayDoorCheckCall,
		noBase:  "Semper does not have its address on the Semper relay yet. Turn the platform on, then check again.",
		notOurs: "Semper checks only its own address on the Semper relay.",
		host: func(u *url.URL) bool {
			label, ok := strings.CutSuffix(u.Host, "."+domain)
			return u.Port() == "" && ok && label != "" && !strings.Contains(label, ".") && label != "connect"
		},
		noDNS:     "Semper could not find %s. Check this computer's internet connection, then check again.",
		badCert:   "%s answered without a valid certificate yet. Semper is still getting one from Let's Encrypt: check again in a minute.",
		unreached: "Semper could not reach %s through the Semper relay. Check again in a minute.",
		notUs:     "Something answers at %s, but it is not this Semper.",
		ok:        "The door answers at %s. Semper checked through the Semper relay, the same way %s reaches it.",
	}
}

func checkDoor(ctx context.Context, client *http.Client, base string, p connector.Platform, nonce string, now time.Time, d doorWords) DoorCheck {
	fail := func(words string) DoorCheck { return DoorCheck{Words: words, At: now} }
	if base == "" {
		return fail(d.noBase)
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || !d.host(u) {
		return fail(d.notOurs)
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	c := *client
	c.Jar = nil
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/.well-known/oauth-protected-resource"+p.Path(), nil)
	if err != nil {
		return fail("Semper could not write its check.")
	}
	req.Header.Set(CheckHeader, nonce)
	usage.Counter{Tool: string(p.ID)}.Call(d.call)
	res, err := c.Do(req)
	if err != nil {
		var dns *net.DNSError
		var cert *tls.CertificateVerificationError
		var unknown x509.UnknownAuthorityError
		var invalid x509.HostnameError
		switch {
		case errors.As(err, &dns):
			return fail(fmt.Sprintf(d.noDNS, u.Host))
		case errors.As(err, &cert), errors.As(err, &unknown), errors.As(err, &invalid):
			return fail(fmt.Sprintf(d.badCert, u.Host))
		}
		return fail(fmt.Sprintf(d.unreached, u.Host))
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 16<<10))
	if res.Header.Get(CheckHeader) != nonce {
		return fail(fmt.Sprintf(d.notUs, u.Host))
	}
	var doc struct {
		Resource string `json:"resource"`
	}
	if res.StatusCode != http.StatusOK || json.Unmarshal(b, &doc) != nil || doc.Resource != p.Resource(base) {
		return fail(fmt.Sprintf("Semper answered at %s, but not for %s. Turn %s on in Semper, then look again.", u.Host, p.Name, p.Name))
	}
	app := p.App
	if app == "" {
		app = "your agent's platform"
	}
	return DoorCheck{OK: true, At: now, Words: fmt.Sprintf(d.ok, p.Resource(base), app)}
}
