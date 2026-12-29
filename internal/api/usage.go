package api

import (
	"context"
	"errors"
	"slices"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/botconn"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/hook/mailbox"
	"github.com/dalton-hq/semper/internal/licenses"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
	relayclient "github.com/dalton-hq/semper/internal/relay/client"
	"github.com/dalton-hq/semper/internal/siteicon"
	cftunnel "github.com/dalton-hq/semper/internal/tunnel"
	"github.com/dalton-hq/semper/internal/usage"
)

// UsageSource is what Settings, Usage reads (DECISIONS 183): every tool's
// declaration, in the page's order, and the meter its clients count into.
type UsageSource struct {
	Tools []usage.Tool
	Meter *usage.Meter // nil is usage.Default
	Demo  bool         // the mock daemon: the counts are calls to its fake servers
	OS    string       // the system Semper runs on
	Lab   string       // lab mode's words (DECISIONS 235), or ""
	// Where is where this Semper keeps its things, when not the defaults the
	// declarations name (DECISIONS 272). The zero value names the defaults.
	Where usage.Where
}

func (u *UsageSource) meter() *usage.Meter {
	if u == nil || u.Meter == nil {
		return usage.Default
	}
	return u.Meter
}

// The tools whose state the API knows from somewhere other than a provider.
const (
	versionCheckTool = "version-check"
	appUpdateTool    = "app-update"
	askAnthropicTool = askmodel.UsageAnthropic
	askLocalTool     = askmodel.UsageLocal
	askCodexTool     = askmodel.UsageCodex
	relayTool        = relayclient.UsageTool
	siteIconsTool    = siteicon.UsageTool
	mailboxesTool    = mailbox.UsageTool
	tunnelTool       = cftunnel.UsageTool
	botConnTool      = botconn.UsageTool
)

// GetUsage answers every tool's declaration with its counts since Semper
// started. A read of memory and the providers' status: it records nothing
// and calls no tool. A counted call no declaration names is answered in
// undescribed, never dropped.
func (s *Service) GetUsage(ctx context.Context, _ *connect.Request[semperv1.GetUsageRequest]) (*connect.Response[semperv1.GetUsageResponse], error) {
	src := s.opt.Usage
	if src == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, errors.New("this Semper does not say what it uses"))
	}
	provs, err := s.providers(ctx, steady{s.opt.Reader})
	if err != nil {
		return nil, err
	}
	status := map[string]*semperv1.ProviderStatus{}
	for _, p := range provs {
		status[p.Provider] = p
	}
	m := src.meter()
	counts := map[string]map[string]usage.Count{}
	for _, c := range m.Snapshot() {
		if counts[c.Tool] == nil {
			counts[c.Tool] = map[string]usage.Count{}
		}
		counts[c.Tool][c.Key] = c
	}
	out := &semperv1.GetUsageResponse{StartedAt: ts(m.Started()), Demo: src.Demo, Os: src.OS, Code: codeOf(), Lab: src.Lab}
	declared := map[string]map[string]bool{}
	for _, t := range src.Tools {
		var stops []*semperv1.ProviderStop
		if st := status[t.Provider]; st != nil {
			stops = st.Stops
		}
		pt := toUsageTool(t, counts[t.ID], stops)
		s.usageState(ctx, pt, status[t.Provider])
		localize(pt, src.Where)
		out.Tools = append(out.Tools, pt)
		declared[t.ID] = t.Keys()
	}
	for _, c := range m.Snapshot() {
		if !declared[c.Tool][c.Key] {
			out.Undescribed = append(out.Undescribed, &semperv1.UsageCall{Tool: c.Tool, Key: c.Key, Count: c.N, LastAt: ts(c.Last)})
		}
	}
	return connect.NewResponse(out), nil
}

// localize names what this Semper uses where the declaration names the
// default: its home, keychain service, Claude folder and hooks port
// (DECISIONS 272). It runs after the counts are joined, so a call keeps its
// count under the name the page shows.
func localize(t *semperv1.UsageTool, w usage.Where) {
	for _, c := range append(slices.Clone(t.Reads), t.Writes...) {
		c.Key = w.Path(c.Key)
	}
	for _, i := range t.Inbound {
		i.Address = w.Address(i.Address)
	}
	for _, k := range t.Keychain {
		k.Service = w.Service(k.Service)
	}
	for _, f := range t.Files {
		f.Path = w.Path(f.Path)
	}
}

// usageState says whether a tool is in use now, and why not when the code
// says. Only what is always there is on by default (DECISIONS 245).
func (s *Service) usageState(ctx context.Context, t *semperv1.UsageTool, p *semperv1.ProviderStatus) {
	switch {
	case t.Provider != "":
		t.Active = p != nil && p.CredentialSource != "" && p.Health != semperv1.ProviderHealth_PROVIDER_HEALTH_DISCONNECTED
		if p != nil {
			if t.Address == "" {
				t.Address = p.Address
			}
		}
	case t.Id == versionCheckTool || t.Id == appUpdateTool: // the app downloads what the check found (DECISIONS 406)
		if s.opt.Versions == nil {
			t.WhyOff = "This Semper does not check for new versions."
			return
		}
		st := s.opt.Versions.Status()
		t.Active = st.Enabled && st.WhyNot == ""
		switch {
		case st.WhyNot != "":
			t.WhyOff = st.WhyNot
		case !st.Enabled:
			t.WhyOff = "Off in Settings, Version."
		}
	case t.Id == askAnthropicTool || t.Id == askLocalTool || t.Id == askCodexTool:
		if s.opt.AskModels == nil {
			return
		}
		setup, _ := s.opt.AskModels.Current()
		t.Active = t.Id == map[string]string{askmodel.Anthropic: askAnthropicTool, askmodel.Local: askLocalTool, askmodel.Codex: askCodexTool}[setup.Where]
		if t.Active && setup.Where == askmodel.Local {
			t.Address = setup.BaseURL
		}
	case t.Id == botConnTool:
		s.botConnectorsState(ctx, t)
	case t.Id == relayTool:
		s.relayState(ctx, t)
	case t.Id == tunnelTool:
		s.tunnelState(ctx, t)
	case t.Id == siteIconsTool:
		if s.opt.SiteIcons == nil {
			t.WhyOff = "This Semper shows no site icons."
			return
		}
		st := s.opt.SiteIcons.Status()
		t.Active = st.Enabled && st.WhyNot == ""
		switch {
		case st.WhyNot != "":
			t.WhyOff = st.WhyNot
		case !st.Enabled:
			t.WhyOff = "Off in Settings, Appearance."
		}
	case t.Id == mailboxesTool:
		s.mailboxesState(ctx, t)
	default:
		t.Active = true // what is always there: this computer, the desktop app's spellchecker
	}
}

// botConnectorsState is on while the person has a connector for their Semper bots.
func (s *Service) botConnectorsState(ctx context.Context, t *semperv1.UsageTool) {
	if s.opt.BotConnectors == nil {
		t.WhyOff = "This Semper runs no bots of its own."
		return
	}
	list, err := s.opt.BotConnectors.List(ctx)
	switch {
	case err != nil:
		t.WhyOff = "Semper could not read the connectors: " + err.Error()
	case len(list) == 0:
		t.WhyOff = "No connector is added."
	default:
		t.Active = true
	}
}

// relayState is the Semper relay's state, as the connector's setup says it:
// in use while it gets or holds this computer's address. While the relay has
// no domain it is not live, and says so (DECISIONS 233).
func (s *Service) relayState(ctx context.Context, t *semperv1.UsageTool) {
	if s.opt.MCPConnector == nil {
		t.WhyOff = "This Semper does not run the Semper connector."
		return
	}
	// One door and one relay for every platform: any platform's setup says it.
	st, err := s.opt.MCPConnector.Setup(ctx, connector.DuetID, false, false)
	if err != nil {
		t.WhyOff = "Semper could not read the relay's state: " + err.Error()
		return
	}
	if st.Relay == nil {
		t.WhyOff = "This Semper does not run the Semper relay."
		return
	}
	r := st.Relay
	t.Relay = &semperv1.ConnectorRelay{State: r.State, Words: r.Words, Host: r.Host, Domain: r.Domain}
	switch r.State {
	case RelayReady:
		t.Active = true
		if r.Host != "" {
			t.Address = "https://" + r.Host
		}
	case RelayConnecting:
		t.Active = true
	case RelayDegraded:
		t.WhyOff = r.Words
	default:
		switch st.PublicDoor {
		case DoorFunnel:
			t.WhyOff = "Off: the Semper connector uses your own Tailscale Funnel."
		case DoorAddress:
			t.WhyOff = "Off: the Semper connector uses your own address, " + st.Address + "."
		case DoorTunnel:
			t.WhyOff = "Off: the Semper connector uses Semper's Cloudflare tunnel."
		}
	}
}

// otherDoor says which door the connector uses instead, for a row that is off.
func otherDoor(st ConnectorSetup) string {
	switch st.PublicDoor {
	case DoorRelay:
		return "Off: the Semper connector uses the Semper relay."
	case DoorFunnel:
		return "Off: the Semper connector uses your own Tailscale Funnel."
	case DoorAddress:
		return "Off: the Semper connector uses your own address, " + st.Address + "."
	}
	return "Off: no platform is on."
}

// tunnelState is Semper's own tunnel's state, as the connector's setup says
// it (DECISIONS 282): in use while it starts, waits on Cloudflare or holds
// an address; else why not.
func (s *Service) tunnelState(ctx context.Context, t *semperv1.UsageTool) {
	if s.opt.MCPConnector == nil {
		t.WhyOff = "This Semper does not run the Semper connector."
		return
	}
	st, err := s.opt.MCPConnector.Setup(ctx, connector.DuetID, false, false)
	if err != nil {
		t.WhyOff = "Semper could not read the tunnel's state: " + err.Error()
		return
	}
	tu := st.Tunnel
	if tu == nil {
		t.WhyOff = "This Semper does not run its own tunnel."
		return
	}
	switch tu.State {
	case TunnelReady, TunnelChanged, TunnelReconnecting, TunnelStarting, TunnelBusy, TunnelDownloading:
		t.Active = true
		if tu.Host != "" {
			t.Address = "https://" + tu.Host
		}
	case TunnelMissing, TunnelDegraded:
		t.WhyOff = tu.Words
	default:
		t.WhyOff = otherDoor(st)
	}
}

// mailboxesState is on while a watcher is signed in to a mailbox or trying
// to be; else why not, in the Mailboxes section's words.
func (s *Service) mailboxesState(ctx context.Context, t *semperv1.UsageTool) {
	if s.opt.Hooks == nil {
		t.WhyOff = "This Semper has no hooks."
		return
	}
	boxes, err := s.opt.Hooks.Mailboxes(ctx)
	if err != nil {
		t.WhyOff = "Semper could not read the mailboxes: " + err.Error()
		return
	}
	if len(boxes) == 0 {
		t.WhyOff = "No mailbox is connected."
		return
	}
	signedOut := false
	for _, b := range boxes {
		switch b.Status.State {
		case mailbox.StateWatching, mailbox.StateConnecting, mailbox.StateOffline:
			t.Active = true
			return
		case mailbox.StateSignedOut:
			signedOut = true
		}
	}
	if signedOut {
		t.WhyOff = "Signed out: make a new app password and connect again in Settings, Mailboxes."
		return
	}
	t.WhyOff = "No hook is on, so Semper is not signed in to a mailbox."
}

// stoppedWhy is why a stop switched a call off (DECISIONS 180, 181), or ""
// when none did: a stop of every call, or of the call's kind.
func stoppedWhy(c usage.Call, stops []*semperv1.ProviderStop) string {
	for _, s := range stops {
		if s.Scope != engine.StopScopeAll && (c.Kind == "" || s.Scope != c.Kind) {
			continue
		}
		if s.Cause == provider.StopRemote {
			return "Stopped: the Semper team switched this off for every Semper. Semper does not call it."
		}
		what := s.What
		if what == "" {
			what = c.Kind
		}
		return "Stopped: the platform refused Semper's " + what + ". Semper does not call it, and will not try another way."
	}
	return ""
}

func toUsageTool(t usage.Tool, counts map[string]usage.Count, stops []*semperv1.ProviderStop) *semperv1.UsageTool {
	out := &semperv1.UsageTool{
		Id: t.ID, Name: t.Name, Section: usageSection[t.Section], Provider: t.Provider,
		Connects: t.Connects, SignIn: t.SignIn, WritesNote: t.WritesNote, IdentityNote: t.IdentityNote,
		DesktopAppOnly: t.DesktopOnly, OsOnly: t.OS, Note: t.Note,
	}
	for _, h := range t.Hosts {
		out.Hosts = append(out.Hosts, &semperv1.UsageHost{Host: h.Host, What: h.What})
	}
	call := func(c usage.Call) *semperv1.UsageCall {
		pc := &semperv1.UsageCall{Key: c.Key, What: c.What, When: c.When, Host: c.Host, Off: c.Off, OffWhy: c.OffWhy,
			Uncounted: c.Uncounted}
		if n, ok := counts[c.Key]; ok {
			pc.Count, pc.LastAt = n.N, ts(n.Last)
		}
		if why := stoppedWhy(c, stops); why != "" && !c.Off {
			pc.Off, pc.OffWhy = true, why
		}
		return pc
	}
	for _, c := range t.Reads {
		out.Reads = append(out.Reads, call(c))
	}
	for _, c := range t.Writes {
		out.Writes = append(out.Writes, call(c))
	}
	for _, n := range t.Never {
		out.Never = append(out.Never, &semperv1.UsageNever{Key: n.Key, Why: n.Why})
	}
	for _, h := range t.Identity {
		out.Identity = append(out.Identity, &semperv1.UsageHeader{Host: h.Host, Name: h.Name, Value: h.Value})
	}
	for _, i := range t.Inbound {
		out.Inbound = append(out.Inbound, &semperv1.UsageInbound{Address: i.Address, Who: i.Who, Key: i.Key})
	}
	for _, k := range t.Keychain {
		out.Keychain = append(out.Keychain, &semperv1.UsageSecret{Service: k.Service, Item: k.Item, What: k.What})
	}
	for _, f := range t.Files {
		out.Files = append(out.Files, &semperv1.UsageFile{Path: f.Path, What: f.What, Kept: f.Kept})
	}
	// Every count of the tool, the ones no declaration names too: they are
	// its calls all the same.
	for _, n := range counts {
		out.Calls += n.N
		if out.LastCallAt == nil || n.Last.After(out.LastCallAt.AsTime()) {
			out.LastCallAt = ts(n.Last)
		}
	}
	return out
}

var usageSection = map[usage.Section]semperv1.UsageSection{
	usage.Platform: semperv1.UsageSection_USAGE_SECTION_PLATFORM,
	usage.Semper:   semperv1.UsageSection_USAGE_SECTION_SEMPER,
	usage.Computer: semperv1.UsageSection_USAGE_SECTION_COMPUTER,
}

// codeOf is the code from others in this build, from its licenses file.
func codeOf() *semperv1.UsageCode {
	groups, files := licenses.Summary()
	out := &semperv1.UsageCode{}
	for _, g := range groups {
		out.Groups = append(out.Groups, &semperv1.UsagePackages{Where: g.Where, Count: int32(g.Count)})
	}
	for _, f := range files {
		out.Files = append(out.Files, &semperv1.UsageOwnFile{What: f.What, License: f.License})
	}
	return out
}

// UsageDeclarations is GetUsage's answer for tools with no counts and no
// state: the declarations alone, and the code from others. The web app's
// in-page demo reads it from testdata/golden/usage/demo.json.
func UsageDeclarations(tools []usage.Tool, os string) *semperv1.GetUsageResponse {
	out := &semperv1.GetUsageResponse{Demo: true, Os: os, Code: codeOf()}
	for _, t := range tools {
		out.Tools = append(out.Tools, toUsageTool(t, nil, nil))
	}
	return out
}
