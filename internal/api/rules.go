package api

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
)

// Rules (DECISIONS 205): every platform's own standing approval rules, in
// one place, read only through documented surfaces. Semper reads them and
// never writes one (DECISIONS 008). Where no documented surface shows them,
// the platform gets one plain line saying where they live, and a link.

// rulePlatform is one platform Rules names, in Connections' order: Grok
// Bot, Hermes, Duet, dots, Muse, Rakazo and the person's own first, then the platforms the page folds under
// More platforms while they are not connected (DECISIONS 280).
type rulePlatform struct {
	id string
	// providers are the ways Semper reads it: connected when one of them
	// runs.
	providers []provider.ID
	name      string
	line      string
	openURL   string
	openLabel string
}

var rulePlatforms = []rulePlatform{
	{id: "grokbot", providers: []provider.ID{connector.GrokBotID}, name: "Grok Bot",
		line:    "Grok Bot keeps its rules in its own app, with Auto Review on by default. Semper cannot read them.",
		openURL: "https://docs.grok.com/grok-bot/approvals-security-and-privacy", openLabel: "How Grok Bot asks"},
	{id: "hermes", providers: []provider.ID{"hermes"}, name: "Hermes Agent",
		line:    "Hermes keeps its approval mode and allowlist in its config file, on the computer it runs on. Its API does not show them, so Semper cannot read them.",
		openURL: "https://hermesagent.com/docs/user-guide/security", openLabel: "How Hermes asks"},
	{id: "duet", providers: []provider.ID{connector.DuetID}, name: connector.Duet.Name,
		line:    "Duet keeps its rules in its app, under Settings, Rules. Semper cannot read them.",
		openURL: "https://support.claude.com/en/articles/17631495-get-started-with-claude-duet", openLabel: "How Duet asks"},
	{id: "dots", providers: []provider.ID{connector.DotsID}, name: connector.Dots.Name,
		line:    "dots decides in its own automatic review whether to go ahead, ask you or hand over. You answer in ChatGPT's Activity view. Semper cannot read its rules.",
		openURL: "https://learn.chatgpt.com/docs/dots/controls", openLabel: "How dots asks"},
	{id: "muse", providers: []provider.ID{connector.MuseID}, name: connector.Muse.Name,
		line:    "Muse asks in its own app, and keeps what you allow under Settings, Connectors. Semper cannot read it.",
		openURL: "https://platform.muse.ai/docs", openLabel: "How Muse asks"},
	{id: "rakazo", providers: []provider.ID{connector.RakazoID}, name: connector.Rakazo.Name,
		line:    "Rakazo keeps its mode and its Allow and Block lists in its own app, under Settings, Approvals. Semper cannot read them.",
		openURL: "https://rakazo.com/docs/approvals/", openLabel: "How Rakazo asks"},
	{id: "own", providers: []provider.ID{connector.LocalID}, name: "Your own bots",
		line: "Your own bots do what you let them do on this computer. Semper does not hold them back: they ask you only when they are made to."},
	{id: "claude", providers: []provider.ID{"claude"}, name: "Claude Managed Agents",
		line:    "From each agent's settings. A session can change them for itself: Semper shows the agent's.",
		openURL: "https://platform.claude.com/docs/en/managed-agents/permission-policies", openLabel: "How Claude's rules work"},
}

// ListRules lists each platform's standing rules, or where they live.
func (s *Service) ListRules(ctx context.Context, _ *connect.Request[semperv1.ListRulesRequest]) (*connect.Response[semperv1.ListRulesResponse], error) {
	bots, err := engine.AllBots(ctx, steady{s.opt.Reader})
	if err != nil {
		return nil, internal("rules", err)
	}
	connected := s.connectedNow(ctx)
	out := &semperv1.ListRulesResponse{}
	for _, rp := range rulePlatforms {
		p := &semperv1.PlatformRules{Platform: rp.id, Name: rp.name, Connected: slices.ContainsFunc(rp.providers, func(id provider.ID) bool { return connected[id] }),
			Line: rp.line, OpenUrl: rp.openURL, OpenLabel: rp.openLabel}
		if rp.id == "claude" && p.Connected {
			for _, b := range bots {
				if b.Provider != "claude" || b.Gone || b.IsGroup {
					continue
				}
				p.Agents = append(p.Agents, &semperv1.AgentRules{BotKey: BotKey(b.Provider, b.BotID), Name: b.Name, Rules: claudeRules(b.Raw)})
			}
		}
		out.Platforms = append(out.Platforms, p)
	}
	return connect.NewResponse(out), nil
}

// connectedNow is every provider connected now, as Connections says it
// (DECISIONS 245): one the daemon runs, with a sign-in. The daemon starts
// them while it runs, so this reads the providers it runs now, never the
// options. A connector platform runs as soon as it is on, so it counts once a
// connection is approved too, as its row's "On".
func (s *Service) connectedNow(ctx context.Context) map[provider.ID]bool {
	out := map[provider.ID]bool{}
	for _, p := range s.providerInfos() {
		if p.CredentialSource == "" {
			continue
		}
		if cp, ok := connector.ByID(p.ID); ok && cp.Auth == connector.AuthOAuth && s.opt.MCPConnector != nil {
			st, err := s.opt.MCPConnector.Setup(ctx, p.ID, false, false)
			if err != nil {
				// Its row in Connections says what failed; Rules says what runs.
				s.opt.Logger.Warn("rules: could not read a connector platform's connections", "provider", p.ID, "err", err)
			} else if !st.On || len(st.Connections) == 0 {
				continue
			}
		}
		out[p.ID] = true
	}
	return out
}

// claudeAgent is the part of a Claude agent Rules reads: its tools and
// their permission policies (CLAUDE_API 1.4, permission policies).
type claudeAgent struct {
	Tools []struct {
		Type          string        `json:"type"`
		Name          string        `json:"name"`
		MCPServerName string        `json:"mcp_server_name"`
		DefaultConfig *claudeConfig `json:"default_config"`
		Configs       []struct {
			Name string `json:"name"`
			claudeConfig
		} `json:"configs"`
	} `json:"tools"`
}

type claudeConfig struct {
	Enabled          *bool `json:"enabled"`
	PermissionPolicy *struct {
		Type string `json:"type"`
	} `json:"permission_policy"`
}

// claudeRules reads an agent's permission policies. The platform's
// defaults fill what the agent leaves unset: built-in tools run without
// asking, a connector's tools ask every time. A policy or a kind of tool
// Semper does not know is kept and shown as other.
func claudeRules(raw json.RawMessage) []*semperv1.Rule {
	var ag claudeAgent
	if json.Unmarshal(raw, &ag) != nil {
		return nil
	}
	var out []*semperv1.Rule
	for _, t := range ag.Tools {
		var all, each func(name string) string
		var def string
		switch {
		case strings.HasPrefix(t.Type, "agent_toolset_"):
			all, each, def = func(string) string { return "Every built-in tool" }, func(n string) string { return n }, "always_allow"
		case t.Type == "mcp_toolset":
			server := fact.Sanitize(t.MCPServerName)
			all = func(string) string { return "Every tool from " + server }
			each = func(n string) string { return n + " from " + server }
			def = "always_ask"
		case t.Type == "custom":
			if t.DefaultConfig == nil || t.DefaultConfig.PermissionPolicy == nil {
				continue // your own code runs it: no standing rule
			}
			name := fact.Sanitize(t.Name)
			all, each = func(string) string { return name }, func(n string) string { return n }
		default:
			kind := fact.Sanitize(t.Type)
			all, each = func(string) string { return kind }, func(n string) string { return n + " from " + kind }
		}
		base := claudeRule(all(""), t.DefaultConfig, def)
		out = append(out, base)
		for _, c := range t.Configs {
			cfg := c.claudeConfig
			r := claudeRule(each(fact.Sanitize(c.Name)), &cfg, "")
			if r.Policy == semperv1.RulePolicy_RULE_POLICY_UNSPECIFIED && (cfg.PermissionPolicy == nil || cfg.PermissionPolicy.Type == "") {
				// No policy of its own: the toolset's.
				r.Policy, r.Words, r.ByDefault = base.Policy, base.Words, base.ByDefault
			}
			out = append(out, r)
		}
	}
	return out
}

// claudeRule is one policy in words. def is the platform's default for an
// unset policy; empty when there is none to fall back on.
func claudeRule(what string, c *claudeConfig, def string) *semperv1.Rule {
	r := &semperv1.Rule{What: what}
	if c != nil && c.Enabled != nil && !*c.Enabled {
		r.Policy, r.Words = semperv1.RulePolicy_RULE_POLICY_OFF, "Off"
		return r
	}
	policy := def
	if c != nil && c.PermissionPolicy != nil && c.PermissionPolicy.Type != "" {
		policy = c.PermissionPolicy.Type
	} else {
		r.ByDefault = def != ""
	}
	switch policy {
	case "always_ask":
		r.Policy, r.Words = semperv1.RulePolicy_RULE_POLICY_ASK, "Asks you every time"
	case "always_allow":
		r.Policy, r.Words = semperv1.RulePolicy_RULE_POLICY_ALLOW, "Runs without asking"
	case "auto":
		r.Policy, r.Words = semperv1.RulePolicy_RULE_POLICY_PLATFORM_DECIDES, "Claude decides: runs it, asks you or blocks it"
	case "":
		r.Words = "Semper does not know this kind of tool's rule yet."
	default:
		r.Words = "Claude's rule \"" + fact.Sanitize(policy) + "\", which Semper does not know yet."
	}
	return r
}
