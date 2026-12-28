package client

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/ident"
	"github.com/dalton-hq/semper/internal/relay"
	"github.com/dalton-hq/semper/internal/usage"
)

// Each line of the relay's declaration is true of the code beside it.
func TestUsageSaysWhatTheTunnelDoes(t *testing.T) {
	tool := Usage(relay.ShownDomain, "0.1.0")
	if err := tool.Check(); err != nil {
		t.Fatal(err)
	}
	if tool.ID != UsageTool || tool.Section != usage.Semper {
		t.Errorf("id %q section %v", tool.ID, tool.Section)
	}
	connect := relay.ConnectHost(relay.ShownDomain)
	if ACMEHost() != "acme-v02.api.letsencrypt.org" || !strings.Contains(ACMECall, ACMEHost()) {
		t.Errorf("Let's Encrypt is %q, the call says %q", ACMEHost(), ACMECall)
	}
	if len(tool.Hosts) != 2 || tool.Hosts[0].Host != connect+":443" || tool.Hosts[1].Host != ACMEHost()+":443" {
		t.Errorf("hosts %+v", tool.Hosts)
	}
	if keys := tool.Keys(); len(keys) != 3 || !keys[ListenCall] || !keys[AcceptCall] || !keys[ACMECall] {
		t.Errorf("calls %v", keys)
	}
	// The headers the tunnel signs with are the ones it declares.
	id, err := relay.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	proof, err := id.Prove(connect, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	h := http.Header{}
	proof.Apply(h)
	declared := map[string]string{}
	for _, d := range tool.Identity {
		if d.Host == connect {
			declared[d.Name] = d.Value
		}
	}
	for name := range h {
		if _, ok := declared[name]; !ok {
			t.Errorf("the tunnel sends %s, which the page does not name", name)
		}
		if strings.Contains(declared[name], h.Get(name)) {
			t.Errorf("the page shows %s's value", name)
		}
	}
	if declared["User-Agent"] != ident.UserAgent("0.1.0") {
		t.Errorf("User-Agent %q", declared["User-Agent"])
	}
	// The pace comes from the code's own numbers.
	for _, w := range []string{usage.Duration(defaultMinBackoff), usage.Duration(defaultMaxBackoff)} {
		if !strings.Contains(tool.Reads[0].When, w) {
			t.Errorf("%q does not say %q", tool.Reads[0].When, w)
		}
	}
	for _, c := range tool.Writes {
		if c.Key == ACMECall && (!strings.Contains(c.When, usage.Duration(DefaultCertRetry)) || !strings.Contains(c.When, usage.Duration(MaxCertRetry))) {
			t.Errorf("%q does not say the certificate's pace", c.When)
		}
	}
	// The keychain items are the ones the daemon uses, and the inbound
	// address is the one the relay forwards.
	if len(tool.Keychain) != 2 || tool.Keychain[0].Item != config.RelayKeyItem || !strings.HasPrefix(tool.Keychain[1].Item, config.RelayCertPrefix) {
		t.Errorf("keychain %+v", tool.Keychain)
	}
	if a := tool.Inbound[0].Address; !strings.HasSuffix(a, "."+relay.ShownDomain+"/mcp/*") || !strings.HasPrefix(a, "https://<id>.") {
		t.Errorf("inbound %q", a)
	}
	if !strings.Contains(Usage("relay.example.org", "dev").Hosts[0].Host, "connect.relay.example.org") {
		t.Error("another relay's domain is not shown")
	}
}

// Every call the tunnel and the certificate make is counted under a key
// the page declares.
func TestEveryCallTheRelayMakesIsDeclared(t *testing.T) {
	r := newRelay(t)
	tn, _ := r.tunnel(t, newID(t), nil)
	waitPhase(t, tn, Listening)
	go echo(tn, r.ca, tn.Host(), nil)
	if _, err := r.public(tn.Host()); err != nil {
		t.Fatal(err)
	}
	a := NewAutocert(AutocertOptions{Host: tn.Host(), DirectoryURL: "https://127.0.0.1:1/directory", Cache: SecretCache{Secrets: newMemSecrets()}})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = a.Ready(ctx)
	declared := Usage(domain, "dev").Keys()
	got := map[string]bool{}
	for _, c := range usage.Default.Snapshot() {
		if c.Tool != UsageTool {
			continue
		}
		got[c.Key] = true
		if !declared[c.Key] {
			t.Errorf("%s is counted but not declared", c.Key)
		}
	}
	for _, k := range []string{ListenCall, AcceptCall, ACMECall} {
		if !got[k] {
			t.Errorf("%s was made but not counted", k)
		}
	}
}
