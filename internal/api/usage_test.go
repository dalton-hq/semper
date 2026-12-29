package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/botconn"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/hook/mailbox"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/relay"
	relayclient "github.com/dalton-hq/semper/internal/relay/client"
	"github.com/dalton-hq/semper/internal/siteicon"
	"github.com/dalton-hq/semper/internal/usage"
	"github.com/dalton-hq/semper/internal/versioncheck"
)

func usageTools() []usage.Tool {
	return []usage.Tool{
		{ID: "testbot", Name: "Testbot", Section: usage.Platform, Provider: "testbot",
			Reads:    []usage.Call{{Key: "GET /agents", When: "every 15 s"}},
			Writes:   []usage.Call{{Key: "read of testbot's files", Uncounted: true}, {Key: "POST /send"}, {Key: "POST /rate", Off: true, OffWhy: "never ran"}},
			Identity: []usage.Header{{Host: "agents.example.test", Name: "authorization", Value: "Bearer <your key>"}},
		},
		{ID: "hermes", Name: "Hermes Agent", Section: usage.Platform, Provider: "hermes", Reads: []usage.Call{{Key: "GET /v1/models"}}},
		{ID: "version-check", Name: "GitHub release check", Section: usage.Semper, Reads: []usage.Call{{Key: "GET /repos/x/releases/latest"}}},
		{ID: "ask-anthropic", Name: "Ask, Anthropic", Section: usage.Semper},
		{ID: "ask-local", Name: "Ask, local", Section: usage.Semper},
		{ID: "app-update", Name: "Desktop app update", Section: usage.Semper, DesktopOnly: true},
		{ID: "this-computer", Name: "This computer", Section: usage.Computer, Inbound: []usage.Inbound{{Address: "127.0.0.1:7724"}}},
	}
}

func TestGetUsageJoinsDeclarationsAndCounts(t *testing.T) {
	now := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	clock := now
	m := usage.NewMeter(func() time.Time { return clock })
	clock = now.Add(time.Minute)
	m.Count("testbot", "GET /agents")
	m.Count("testbot", "GET /agents")
	m.Count("testbot", "GET /not-declared") // a call no declaration names
	m.Count("mystery", "GET /v1/what")      // a tool no declaration names
	e := newEnv(t, now, func(o *ServiceOptions) {
		o.Usage = &UsageSource{Tools: usageTools(), Meter: m, OS: "darwin"}
		o.Versions = &fakeVersions{status: versioncheck.Status{Version: "0.1.0", Release: true, Enabled: true}}
	})
	res, err := e.client.GetUsage(context.Background(), connect.NewRequest(&semperv1.GetUsageRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	u := res.Msg
	if !u.StartedAt.AsTime().Equal(now) || u.Os != "darwin" || u.Demo {
		t.Errorf("started %v, os %q, demo %v", u.StartedAt.AsTime(), u.Os, u.Demo)
	}
	if len(u.Tools) != 7 {
		t.Fatalf("tools = %d, want 7", len(u.Tools))
	}
	g := u.Tools[0]
	if g.Id != "testbot" || g.Section != semperv1.UsageSection_USAGE_SECTION_PLATFORM || !g.Active {
		t.Errorf("testbot = %+v, want an active platform (it runs)", g)
	}
	if g.Calls != 3 || !g.LastCallAt.AsTime().Equal(clock) {
		t.Errorf("testbot calls %d last %v, want 3 at %v", g.Calls, g.LastCallAt.AsTime(), clock)
	}
	if r := g.Reads[0]; r.Key != "GET /agents" || r.Count != 2 || r.When != "every 15 s" {
		t.Errorf("the read = %+v", r)
	}
	if w := g.Writes[0]; !w.Uncounted || w.Count != 0 {
		t.Errorf("a call nothing counts = %+v", w)
	}
	if w := g.Writes[2]; !w.Off || w.OffWhy != "never ran" {
		t.Errorf("a switched-off write = %+v", w)
	}
	if g.Identity[0].Host != "agents.example.test" {
		t.Errorf("identity %+v", g.Identity)
	}
	if h := u.Tools[1]; h.Active {
		t.Error("Hermes is not running, so it is not active")
	}
	if v := u.Tools[2]; !v.Active {
		t.Errorf("the version check is on: %+v", v)
	}
	if a := u.Tools[5]; !a.Active || !a.DesktopAppOnly {
		t.Errorf("the app updates itself while the check is on: %+v", a)
	}
	if a := u.Tools[3]; a.Active {
		t.Error("no Ask model is set up")
	}
	got := map[string]int64{}
	for _, c := range u.Undescribed {
		got[c.Tool+" "+c.Key] = c.Count
	}
	if len(got) != 2 || got["testbot GET /not-declared"] != 1 || got["mystery GET /v1/what"] != 1 {
		t.Errorf("undescribed = %v, want the two calls no declaration names", got)
	}

	st, err := e.client.GetProviderStatus(context.Background(), connect.NewRequest(&semperv1.GetProviderStatusRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if n := st.Msg.Providers[0].CallsLastMinute; n != 3 {
		t.Errorf("calls_last_minute = %d, want 3 from the meter", n)
	}
}

func TestGetUsageSaysWhyTheCheckIsOffAndWhereTheModelRuns(t *testing.T) {
	e := newEnv(t, time.Now(), func(o *ServiceOptions) {
		o.Usage = &UsageSource{Tools: usageTools(), Meter: usage.NewMeter(time.Now), Demo: true}
		o.Versions = &fakeVersions{status: versioncheck.Status{Version: "0.1.0", Enabled: true, WhyNot: "The demo does not check for new versions."}}
		o.AskModels = &fakeModels{setup: askmodel.Setup{Where: askmodel.Local, Model: "llama", BaseURL: "http://127.0.0.1:11434/v1"}}
	})
	res, err := e.client.GetUsage(context.Background(), connect.NewRequest(&semperv1.GetUsageRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Msg.Demo {
		t.Error("the demo must say so")
	}
	v := res.Msg.Tools[2]
	if v.Active || v.WhyOff != "The demo does not check for new versions." {
		t.Errorf("version check = active %v, why %q", v.Active, v.WhyOff)
	}
	if a := res.Msg.Tools[5]; a.Active || a.WhyOff != v.WhyOff {
		t.Errorf("the app's update follows the check: active %v, why %q", a.Active, a.WhyOff)
	}
	if a, l := res.Msg.Tools[3], res.Msg.Tools[4]; a.Active || !l.Active || l.Address != "http://127.0.0.1:11434/v1" {
		t.Errorf("anthropic active %v, local active %v at %q", a.Active, l.Active, l.Address)
	}
}

func TestGetUsageWithoutASourceIsUnimplemented(t *testing.T) {
	e := newEnv(t, time.Now(), nil)
	_, err := e.client.GetUsage(context.Background(), connect.NewRequest(&semperv1.GetUsageRequest{}))
	if connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("err = %v, want unimplemented", err)
	}
}

// A call a stop switched off shows as off with why, whatever its switch in
// the code says (DECISIONS 180, 181).
func TestStoppedCallsAreOff(t *testing.T) {
	send := usage.Call{Key: "POST /send", Kind: "sends"}
	read := usage.Call{Key: "GET /agents", Kind: "reads"}
	link := usage.Call{Key: "testbot://prompt"}
	sends := []*semperv1.ProviderStop{{Cause: provider.StopRefused, Scope: "sends", What: "sends"}}
	if why := stoppedWhy(send, sends); why == "" {
		t.Error("a refused kind does not stop its call")
	}
	if why := stoppedWhy(read, sends); why != "" {
		t.Errorf("refused sends stopped a read: %q", why)
	}
	all := []*semperv1.ProviderStop{{Cause: provider.StopRemote, Scope: engine.StopScopeAll}}
	if why := stoppedWhy(read, all); why == "" || !strings.Contains(why, "for every Semper") {
		t.Errorf("the remote switch: %q", why)
	}
	if why := stoppedWhy(link, sends); why != "" {
		t.Errorf("a call with no kind was stopped by a kind: %q", why)
	}
	pt := toUsageTool(usage.Tool{ID: "testbot", Writes: []usage.Call{send}}, nil, sends)
	if !pt.Writes[0].Off || pt.Writes[0].OffWhy == "" {
		t.Errorf("the write = %+v, want it off", pt.Writes[0])
	}
}

// Lab mode (DECISIONS 235) says so on the Usage page and in the server's
// info, where the app shows its mark. Outside the lab both are empty.
func TestLabModeIsSaidOnUsageAndInTheServerInfo(t *testing.T) {
	const words = "Lab mode: this is a scratch Semper in /tmp/lab, not your real Semper."
	for _, lab := range []string{"", words} {
		e := newEnv(t, time.Now(), func(o *ServiceOptions) {
			o.Usage = &UsageSource{Tools: usageTools(), Meter: usage.NewMeter(time.Now), Lab: lab}
			o.Lab = lab
		})
		u, err := e.client.GetUsage(context.Background(), connect.NewRequest(&semperv1.GetUsageRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		if u.Msg.Lab != lab {
			t.Errorf("usage lab = %q, want %q", u.Msg.Lab, lab)
		}
		info, err := e.client.GetServerInfo(context.Background(), connect.NewRequest(&semperv1.GetServerInfoRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		if info.Msg.Lab != lab {
			t.Errorf("server info lab = %q, want %q", info.Msg.Lab, lab)
		}
	}
}

// fakeMailboxes is the daemon's hooks, as Usage reads them: only the
// mailboxes.
type fakeMailboxes struct {
	Hooks
	boxes []MailboxInfo
}

func (f fakeMailboxes) Mailboxes(context.Context) ([]MailboxInfo, error) { return f.boxes, nil }

// TestGetUsageSaysWhatIsOnNow: Semper's own requests are on only while
// they run, never by default (DECISIONS 245). The relay follows the
// connector's own state, and says plainly that it is not live while it has
// no domain; site icons follow their switch; the mailboxes are on only while
// a watcher is signed in or trying.
func TestGetUsageSaysWhatIsOnNow(t *testing.T) {
	tools := []usage.Tool{
		{ID: relayclient.UsageTool, Name: "Semper relay", Section: usage.Semper},
		{ID: siteicon.UsageTool, Name: "Site icons on links", Section: usage.Semper},
		{ID: mailbox.UsageTool, Name: "Mailboxes for hooks", Section: usage.Semper},
		{ID: tunnelTool, Name: "Cloudflare tunnel", Section: usage.Semper},
	}
	notLive := &ConnectorRelay{State: RelayDegraded, Words: relay.NotLiveWords}
	ready := &ConnectorRelay{State: RelayReady, Host: "abcdefghijklmnopqrst.relay.example", Domain: "relay.example"}
	tests := []struct {
		name    string
		set     func(*ServiceOptions)
		id      string
		active  bool
		whyOff  string
		relay   string // the relay's state, "" for none
		address string
	}{
		{"the relay with no domain, the connector off", func(o *ServiceOptions) {
			o.MCPConnector = &fakeMCPConnector{door: DoorRelay, relay: notLive}
		}, relayclient.UsageTool, false, relay.NotLiveWords, RelayDegraded, ""},
		{"the relay with no domain, a platform on", func(o *ServiceOptions) {
			o.MCPConnector = &fakeMCPConnector{on: map[provider.ID]bool{"claude-duet": true}, door: DoorRelay, relay: notLive}
		}, relayclient.UsageTool, false, relay.NotLiveWords, RelayDegraded, ""},
		{"the relay off: no platform is on", func(o *ServiceOptions) {
			o.MCPConnector = &fakeMCPConnector{door: DoorRelay, relay: &ConnectorRelay{State: RelayOff, Domain: "relay.example"}}
		}, relayclient.UsageTool, false, "", RelayOff, ""},
		{"the relay getting its address", func(o *ServiceOptions) {
			o.MCPConnector = &fakeMCPConnector{door: DoorRelay, relay: &ConnectorRelay{State: RelayConnecting, Domain: "relay.example"}}
		}, relayclient.UsageTool, true, "", RelayConnecting, ""},
		{"the relay ready", func(o *ServiceOptions) {
			o.MCPConnector = &fakeMCPConnector{door: DoorRelay, relay: ready}
		}, relayclient.UsageTool, true, "", RelayReady, "https://abcdefghijklmnopqrst.relay.example"},
		{"the relay with Funnel as the door", func(o *ServiceOptions) {
			o.MCPConnector = &fakeMCPConnector{door: DoorFunnel, relay: &ConnectorRelay{State: RelayOff, Domain: "relay.example"}}
		}, relayclient.UsageTool, false, "Off: the Semper connector uses your own Tailscale Funnel.", RelayOff, ""},
		{"the relay with your own address as the door", func(o *ServiceOptions) {
			o.MCPConnector = &fakeMCPConnector{door: DoorAddress, address: "https://brave-otter.trycloudflare.com", relay: &ConnectorRelay{State: RelayOff, Domain: "relay.example"}}
		}, relayclient.UsageTool, false, "Off: the Semper connector uses your own address, https://brave-otter.trycloudflare.com.", RelayOff, ""},
		{"no connector in this Semper", nil, relayclient.UsageTool, false, "This Semper does not run the Semper connector.", "", ""},

		// Semper's own tunnel (DECISIONS 282, 285): in use while it runs, even with no connection to Cloudflare.
		{"the tunnel ready", func(o *ServiceOptions) {
			o.MCPConnector = &fakeMCPConnector{door: DoorTunnel, tunnel: &ConnectorTunnel{State: TunnelReady, Host: "brave-otter.trycloudflare.com"}}
		}, tunnelTool, true, "", "", "https://brave-otter.trycloudflare.com"},
		{"the tunnel reconnecting", func(o *ServiceOptions) {
			o.MCPConnector = &fakeMCPConnector{door: DoorTunnel, tunnel: &ConnectorTunnel{State: TunnelReconnecting, Host: "brave-otter.trycloudflare.com",
				Words: "The tunnel lost its connection. Semper waits for it to come back."}}
		}, tunnelTool, true, "", "", "https://brave-otter.trycloudflare.com"},
		{"the tunnel with no address", func(o *ServiceOptions) {
			o.MCPConnector = &fakeMCPConnector{door: DoorTunnel, tunnel: &ConnectorTunnel{State: TunnelDegraded, Words: "Cloudflare gave no address in time."}}
		}, tunnelTool, false, "Cloudflare gave no address in time.", "", ""},

		{"site icons on", func(o *ServiceOptions) { o.SiteIcons = &fakeSiteIcons{status: siteicon.Status{Enabled: true}} },
			siteicon.UsageTool, true, "", "", ""},
		{"site icons off", func(o *ServiceOptions) { o.SiteIcons = &fakeSiteIcons{status: siteicon.Status{}} },
			siteicon.UsageTool, false, "Off in Settings, Appearance.", "", ""},
		{"site icons in the demo", func(o *ServiceOptions) {
			o.SiteIcons = &fakeSiteIcons{status: siteicon.Status{Enabled: true, WhyNot: "The demo asks no site for anything."}}
		}, siteicon.UsageTool, false, "The demo asks no site for anything.", "", ""},
		{"no site icons in this Semper", nil, siteicon.UsageTool, false, "This Semper shows no site icons.", "", ""},

		{"no mailbox", func(o *ServiceOptions) { o.Hooks = fakeMailboxes{} },
			mailbox.UsageTool, false, "No mailbox is connected.", "", ""},
		{"a mailbox no hook uses", func(o *ServiceOptions) {
			o.Hooks = fakeMailboxes{boxes: []MailboxInfo{{ID: "m1", Status: mailbox.Status{State: mailbox.StateNoHooks}}}}
		}, mailbox.UsageTool, false, "No hook is on, so Semper is not signed in to a mailbox.", "", ""},
		{"a mailbox signed out", func(o *ServiceOptions) {
			o.Hooks = fakeMailboxes{boxes: []MailboxInfo{{ID: "m1", Status: mailbox.Status{State: mailbox.StateSignedOut}}}}
		}, mailbox.UsageTool, false, "Signed out: make a new app password and connect again in Settings, Mailboxes.", "", ""},
		{"a mailbox watched", func(o *ServiceOptions) {
			o.Hooks = fakeMailboxes{boxes: []MailboxInfo{
				{ID: "m1", Status: mailbox.Status{State: mailbox.StateNoHooks}},
				{ID: "m2", Status: mailbox.Status{State: mailbox.StateWatching}},
			}}
		}, mailbox.UsageTool, true, "", "", ""},
		{"a mailbox it cannot reach, trying again", func(o *ServiceOptions) {
			o.Hooks = fakeMailboxes{boxes: []MailboxInfo{{ID: "m1", Status: mailbox.Status{State: mailbox.StateOffline}}}}
		}, mailbox.UsageTool, true, "", "", ""},
		{"no hooks in this Semper", nil, mailbox.UsageTool, false, "This Semper has no hooks.", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t, time.Now(), func(o *ServiceOptions) {
				o.Usage = &UsageSource{Tools: tools, Meter: usage.NewMeter(time.Now)}
				if tt.set != nil {
					tt.set(o)
				}
			})
			res, err := e.client.GetUsage(context.Background(), connect.NewRequest(&semperv1.GetUsageRequest{}))
			if err != nil {
				t.Fatal(err)
			}
			var got *semperv1.UsageTool
			for _, u := range res.Msg.Tools {
				if u.Id == tt.id {
					got = u
				}
			}
			if got == nil {
				t.Fatalf("no %s", tt.id)
			}
			if got.Active != tt.active || got.WhyOff != tt.whyOff {
				t.Errorf("active %v, why off %q; want %v, %q", got.Active, got.WhyOff, tt.active, tt.whyOff)
			}
			if got.GetRelay().GetState() != tt.relay || got.Address != tt.address {
				t.Errorf("relay %q at %q, want %q at %q", got.GetRelay().GetState(), got.Address, tt.relay, tt.address)
			}
		})
	}
}

// TestUsageNamesWhereThisSemperLives: Settings, Usage names this Semper's
// home, keychain service, Claude folder and hooks port, not the defaults the
// declarations say, and the counts stay with their calls (DECISIONS 272).
func TestUsageNamesWhereThisSemperLives(t *testing.T) {
	m := usage.NewMeter(time.Now)
	m.Count("claude-desktop", "~/.claude/projects/*/*.jsonl")
	tools := []usage.Tool{
		{ID: "claude-desktop", Name: "Claude Desktop", Section: usage.Platform, Provider: "claude-desktop",
			Reads: []usage.Call{{Key: "~/.claude/projects/*/*.jsonl"}}, Files: []usage.File{{Path: "~/.claude"}}},
		{ID: "testbot", Name: "Testbot", Section: usage.Platform, Provider: "testbot",
			Keychain: []usage.Secret{{Service: "another-service"}}},
		{ID: "mailboxes", Name: "Mailboxes", Section: usage.Semper, Inbound: []usage.Inbound{{Address: "127.0.0.1:7727/hooks/<hook id>"}},
			Keychain: []usage.Secret{{Service: "semper", Item: "hook-secret:<hook id>"}}},
		{ID: "this-computer", Name: "This computer", Section: usage.Computer,
			Inbound: []usage.Inbound{{Address: "127.0.0.1:17724"}, {Address: "~/.semper/semper.sock"}},
			Files:   []usage.File{{Path: "~/.semper"}, {Path: "~/.semper/semper.db"}}},
	}
	e := newEnv(t, time.Now(), func(o *ServiceOptions) {
		o.Usage = &UsageSource{Tools: tools, Meter: m, Where: usage.Where{Home: "~/.semper-lab", Keychain: "semper@/Users/me/.semper-lab",
			ClaudeDir: "~/.semper-lab/claude", HooksPort: 17727}}
	})
	res, err := e.client.GetUsage(context.Background(), connect.NewRequest(&semperv1.GetUsageRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]*semperv1.UsageTool{}
	for _, tl := range res.Msg.Tools {
		by[tl.Id] = tl
	}
	cd := by["claude-desktop"]
	if r := cd.Reads[0]; r.Key != "~/.semper-lab/claude/projects/*/*.jsonl" || r.Count != 1 {
		t.Errorf("Claude's read = %q counted %d, want it in the folder this Semper reads, counted once", r.Key, r.Count)
	}
	if cd.Files[0].Path != "~/.semper-lab/claude" {
		t.Errorf("Claude's folder = %q", cd.Files[0].Path)
	}
	if s := by["testbot"].Keychain[0].Service; s != "another-service" {
		t.Errorf("another keychain service = %q, want it kept", s)
	}
	mb := by["mailboxes"]
	if mb.Inbound[0].Address != "127.0.0.1:17727/hooks/<hook id>" || mb.Keychain[0].Service != "semper@/Users/me/.semper-lab" {
		t.Errorf("mailboxes = %q, %q", mb.Inbound[0].Address, mb.Keychain[0].Service)
	}
	pc := by["this-computer"]
	if pc.Inbound[1].Address != "~/.semper-lab/semper.sock" || pc.Files[0].Path != "~/.semper-lab" || pc.Files[1].Path != "~/.semper-lab/semper.db" {
		t.Errorf("this computer = %v, %v", pc.Inbound, pc.Files)
	}
	if len(res.Msg.Undescribed) != 0 {
		t.Errorf("undescribed = %v, want none: the count is the declared call's", res.Msg.Undescribed)
	}
}

// fakeBotConnectors is a list of connectors, and nothing else.
type fakeBotConnectors struct {
	BotConnectors
	list []botconn.Connector
}

func (f fakeBotConnectors) List(context.Context) ([]botconn.Connector, error) { return f.list, nil }

// TestBotConnectorsAreOnOnceOneIsAdded: with none added, nothing leaves for one.
func TestBotConnectorsAreOnOnceOneIsAdded(t *testing.T) {
	for _, tc := range []struct {
		name  string
		conns BotConnectors
		on    bool
		why   string
	}{
		{"no bots here", nil, false, "This Semper runs no bots of its own."},
		{"none added", fakeBotConnectors{}, false, "No connector is added."},
		{"one added", fakeBotConnectors{list: []botconn.Connector{{ID: "bc_1", Name: "Tracker"}}}, true, ""},
	} {
		e := newEnv(t, time.Now(), func(o *ServiceOptions) {
			o.Usage = &UsageSource{Tools: []usage.Tool{botconn.Usage()}, Meter: usage.NewMeter(time.Now)}
			o.BotConnectors = tc.conns
		})
		res, err := e.client.GetUsage(context.Background(), connect.NewRequest(&semperv1.GetUsageRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Msg.Tools[0]; got.Active != tc.on || got.WhyOff != tc.why {
			t.Errorf("%s: active %v, why %q", tc.name, got.Active, got.WhyOff)
		}
	}
}
