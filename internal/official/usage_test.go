package official

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/ident"
	"github.com/dalton-hq/semper/internal/official/oauth"
	"github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/provider/grokofficial"
	"github.com/dalton-hq/semper/internal/usage"
)

// The page names the tools the server offers, and no other.
func TestUsageNamesTheServersTools(t *testing.T) {
	h := newHarness(t, Limits{})
	list, err := h.client(testKey).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var res []string
	for _, tool := range list.Tools {
		res = append(res, tool.Name)
	}
	slices.Sort(res)
	want := slices.Clone(Tools)
	slices.Sort(want)
	if !slices.Equal(res, want) {
		t.Errorf("the server offers %v, the page names %v", res, want)
	}
}

func TestUsageIsOfficialModesCode(t *testing.T) {
	tool := Usage(0, "0.1.0")
	if err := tool.Check(); err != nil {
		t.Fatal(err)
	}
	if tool.ID != string(grokofficial.ID) || tool.Provider != string(grokofficial.ID) {
		t.Errorf("id %q", tool.ID)
	}
	if len(tool.Inbound) != 1 || tool.Inbound[0].Address != "127.0.0.1:7725"+Path || !strings.Contains(tool.Inbound[0].Who, ServeCommand(DefaultPort)) {
		t.Errorf("inbound %+v", tool.Inbound)
	}
	for _, d := range grokofficial.DefaultPolicy.Domains {
		if !strings.Contains(tool.Hosts[0].What, d) {
			t.Errorf("the webhook policy allows %s, the page does not say so", d)
		}
	}
	if tool.Writes[0].Key != grokofficial.WebhookCall {
		t.Errorf("the write counts under %q", grokofficial.WebhookCall)
	}
	if tool.Identity[2].Value != ident.UserAgent("0.1.0") {
		t.Errorf("User-Agent %q", tool.Identity[2].Value)
	}
}

// Each connector platform's row says what the code does: its own path and
// OAuth paths, the Funnel command, the hosts it may read client documents
// from, and the counted calls under its own provider id.
func TestConnectorUsageIsTheConnectorsCode(t *testing.T) {
	for _, p := range connector.OAuthPlatforms() {
		t.Run(p.Slug, func(t *testing.T) {
			tool := ConnectorUsage(p, 0, "0.1.0")
			if err := tool.Check(); err != nil {
				t.Fatal(err)
			}
			if tool.ID != string(p.ID) || tool.Provider != string(p.ID) || tool.Name != p.Name {
				t.Errorf("id %q provider %q name %q", tool.ID, tool.Provider, tool.Name)
			}
			if tool.Inbound[0].Address != "127.0.0.1:7725"+p.Path() || !strings.Contains(tool.Inbound[0].Who, FunnelCommand(DefaultPort)) {
				t.Errorf("inbound %+v", tool.Inbound[0])
			}
			for _, tl := range Tools {
				if !strings.Contains(tool.Inbound[0].Who, tl) {
					t.Errorf("the door's line does not name %s", tl)
				}
			}
			// Only a platform that watches asks whether something waits (DECISIONS 337).
			if strings.Contains(tool.Inbound[0].Who, MethodEventsPoll) != p.Watches || strings.Contains(tool.Connects, "watch Semper") != p.Watches {
				t.Errorf("watching %v, but the page says %q and %q", p.Watches, tool.Inbound[0].Who, tool.Connects)
			}
			if !strings.Contains(tool.Inbound[1].Address, "/oauth/"+p.Slug) {
				t.Errorf("OAuth inbound %+v", tool.Inbound[1])
			}
			// The page waits for the person's click (DECISIONS 283): its status
			// is declared, with what it reads and says.
			if len(tool.Inbound) != 3 || tool.Inbound[2].Address != "127.0.0.1:7725/oauth/"+p.Slug+"/status" ||
				!strings.Contains(tool.Inbound[2].Key, "request's own random id") || !strings.Contains(tool.Inbound[2].Who, "every 2 s while it waits") {
				t.Errorf("status inbound %+v", tool.Inbound)
			}
			if !strings.Contains(tool.SignIn, "Allow") || strings.Contains(tool.SignIn, "code Semper shows") {
				t.Errorf("sign-in %q", tool.SignIn)
			}
			if !strings.Contains(fmt.Sprint(tool.Never), "Only your click on Allow") {
				t.Errorf("never %+v", tool.Never)
			}
			keys := tool.Keys()
			if !keys[DoorCheckCall] || !keys[RelayDoorCheckCall] || !keys[FunnelStatusRead] {
				t.Errorf("reads %v", keys)
			}
			for _, h := range p.MetadataHosts {
				if !strings.Contains(fmt.Sprint(tool.Hosts), h) {
					t.Errorf("client documents may come from %s; the page does not say so", h)
				}
			}
			if keys[oauth.MetadataCall] != (len(p.MetadataHosts) > 0) {
				t.Errorf("metadata read declared %v with hosts %v", keys[oauth.MetadataCall], p.MetadataHosts)
			}
			if (p.Back == connector.BackEvents) != keys[WakeCall] || keys[WakeCall] != keys[VerifyCall] {
				t.Errorf("events writes %v for %s", keys, p.Back)
			}
		})
	}
}

// The door check counts under the platform it checks.
func TestTheDoorCheckCountsUnderItsPlatform(t *testing.T) {
	m := usage.NewMeter(time.Now)
	prev := usage.Default
	usage.Default = m
	t.Cleanup(func() { usage.Default = prev })
	CheckDoor(context.Background(), &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("offline")
	})}, "https://mac.tail1.ts.net", connector.Dots, "n", time.Now())
	if got := m.Snapshot(); len(got) != 1 || got[0].Tool != string(connector.DotsID) || got[0].Key != DoorCheckCall {
		t.Fatalf("counted %+v", got)
	}
	CheckRelayDoor(context.Background(), &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("offline")
	})}, "https://abcdefghijklmnopqrst.relay.example", "relay.example", connector.Duet, "n", time.Now())
	got := m.Snapshot()
	if len(got) != 2 || got[0].Tool != string(connector.DuetID) || got[0].Key != RelayDoorCheckCall {
		t.Fatalf("counted %+v", got)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
