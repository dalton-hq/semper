package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/provider"
)

// TestRulesListEveryPlatformsStandingRules: Claude's permission policies
// read from each agent's own settings, with the platform's defaults where
// the agent sets none; for the platforms whose rules no documented surface
// shows, one line and a link. Semper writes none (DECISIONS 205).
func TestRulesListEveryPlatformsStandingRules(t *testing.T) {
	e, _ := controlEnv(t, controlCaps)
	res, err := e.client.ListRules(context.Background(), connect.NewRequest(&semperv1.ListRulesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	byID := map[string]*semperv1.PlatformRules{}
	for _, p := range res.Msg.Platforms {
		order = append(order, p.Platform)
		byID[p.Platform] = p
		if p.Platform == "own" && p.Line != "" && p.OpenUrl == "" {
			continue // the person's own code has no page to send them to
		}
		if p.Line == "" || p.OpenUrl == "" || p.OpenLabel == "" || !strings.HasPrefix(p.OpenUrl, "https://") {
			t.Errorf("%s: line %q, link %q %q: every platform says where its rules live", p.Platform, p.Line, p.OpenLabel, p.OpenUrl)
		}
	}
	// The six first, then the rest, as Connections lists them (DECISIONS 280).
	if got := strings.Join(order, " "); got != "grokbot hermes duet dots muse rakazo own claude" {
		t.Errorf("order = %s, want Grok Bot, Hermes, Duet, dots, Muse, Rakazo and the person's own first, then Claude Managed Agents", got)
	}
	for _, id := range []string{"hermes", "claude"} {
		if !byID[id].Connected {
			t.Errorf("%s is connected", id)
		}
	}
	for _, id := range []string{"grokbot", "hermes", "duet", "dots", "muse", "rakazo"} {
		if len(byID[id].Agents) != 0 {
			t.Errorf("%s: no documented surface shows its rules, so Semper lists none: %v", id, byID[id].Agents)
		}
	}
	if byID["duet"].Connected || byID["dots"].Connected || byID["grokbot"].Connected {
		t.Error("Duet, dots and Grok Bot are not connected")
	}

	claude := byID["claude"]
	if len(claude.Agents) != 1 || claude.Agents[0].BotKey != "claude:agent_1" || claude.Agents[0].Name != "research" {
		t.Fatalf("claude agents = %v", claude.Agents)
	}
	type want struct {
		what   string
		policy semperv1.RulePolicy
		words  string
		byDef  bool
	}
	wants := []want{
		{"Every built-in tool", semperv1.RulePolicy_RULE_POLICY_ALLOW, "Runs without asking", false},
		{"bash", semperv1.RulePolicy_RULE_POLICY_ASK, "Asks you every time", false},
		{"web_fetch", semperv1.RulePolicy_RULE_POLICY_OFF, "Off", false},
		{"Every tool from github", semperv1.RulePolicy_RULE_POLICY_ASK, "Asks you every time", true},
	}
	got := claude.Agents[0].Rules
	if len(got) != len(wants) {
		t.Fatalf("rules = %v, want %d", got, len(wants))
	}
	for i, w := range wants {
		r := got[i]
		if r.What != w.what || r.Policy != w.policy || r.Words != w.words || r.ByDefault != w.byDef {
			t.Errorf("rule %d = %v, want %+v", i, r, w)
		}
	}
}

// TestRulesSayWhatIsConnectedNow: the daemon starts every provider while it
// runs (AddProvider), never in the options, so Rules reads the providers
// that run now, as Connections does (DECISIONS 245). Grok Bot is connected
// either way, read privately or in official mode; Claude Duet and OpenAI dots
// once they are on with a connection approved, as Connections' "On".
func TestRulesSayWhatIsConnectedNow(t *testing.T) {
	conn := &fakeMCPConnector{on: map[provider.ID]bool{"claude-duet": true, "openai-dots": true},
		waiting: map[provider.ID]bool{"openai-dots": true}, door: DoorRelay}
	e := newEnv(t, time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) {
		o.Providers, o.Pollers = nil, nil
		o.MCPConnector = conn
	})
	rules := func() map[string]*semperv1.PlatformRules {
		t.Helper()
		res, err := e.client.ListRules(context.Background(), connect.NewRequest(&semperv1.ListRulesRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]*semperv1.PlatformRules{}
		for _, p := range res.Msg.Platforms {
			out[p.Platform] = p
		}
		return out
	}
	connected := func(want map[string]bool) {
		t.Helper()
		got := rules()
		for id, w := range want {
			if got[id].Connected != w {
				t.Errorf("%s connected = %v, want %v", id, got[id].Connected, w)
			}
		}
	}
	connected(map[string]bool{"grokbot": false, "hermes": false, "claude": false, "duet": false, "dots": false})

	e.svc.AddProvider(ProviderInfo{ID: "grokbot-official", CredentialSource: "keychain"}, nil)
	e.svc.AddProvider(ProviderInfo{ID: "hermes", CredentialSource: "keychain", Address: "http://127.0.0.1:8642"}, nil)
	e.svc.AddProvider(ProviderInfo{ID: "claude-duet", CredentialSource: "oauth"}, nil)
	e.svc.AddProvider(ProviderInfo{ID: "openai-dots", CredentialSource: "oauth"}, nil)
	connected(map[string]bool{"grokbot": true, "hermes": true, "claude": false, "duet": true, "dots": false})

	e.svc.RemoveProvider("hermes")
	connected(map[string]bool{"grokbot": true, "hermes": false})
	e.svc.RemoveProvider("grokbot-official")
	connected(map[string]bool{"grokbot": false})

	// The names are Connections' names.
	got := rules()
	if got["duet"].Name != "Claude Duet" || got["dots"].Name != "OpenAI dots" {
		t.Errorf("names = %q, %q, want Connections' Claude Duet and OpenAI dots", got["duet"].Name, got["dots"].Name)
	}
}

// TestClaudeRulesKeepWhatSemperDoesNotKnow: a policy or a tool kind Semper
// has not seen is shown as other, never dropped (DECISIONS 205).
func TestClaudeRulesKeepWhatSemperDoesNotKnow(t *testing.T) {
	tests := []struct {
		name  string
		raw   string
		whats []string
		pols  []semperv1.RulePolicy
	}{
		{"auto mode", `{"tools":[{"type":"agent_toolset_20260401","default_config":{"permission_policy":{"type":"auto"}}}]}`,
			[]string{"Every built-in tool"}, []semperv1.RulePolicy{semperv1.RulePolicy_RULE_POLICY_PLATFORM_DECIDES}},
		{"no tools", `{"tools":[]}`, nil, nil},
		{"the built-in default", `{"tools":[{"type":"agent_toolset_20260401"}]}`,
			[]string{"Every built-in tool"}, []semperv1.RulePolicy{semperv1.RulePolicy_RULE_POLICY_ALLOW}},
		{"a connector's tool", `{"tools":[{"type":"mcp_toolset","mcp_server_name":"linear","configs":[{"name":"create_issue","permission_policy":{"type":"always_allow"}}]}]}`,
			[]string{"Every tool from linear", "create_issue from linear"},
			[]semperv1.RulePolicy{semperv1.RulePolicy_RULE_POLICY_ASK, semperv1.RulePolicy_RULE_POLICY_ALLOW}},
		{"an unknown policy", `{"tools":[{"type":"agent_toolset_20260401","default_config":{"permission_policy":{"type":"ask_twice"}}}]}`,
			[]string{"Every built-in tool"}, []semperv1.RulePolicy{semperv1.RulePolicy_RULE_POLICY_UNSPECIFIED}},
		{"an unknown tool kind", `{"tools":[{"type":"robot_arm_20270101"}]}`,
			[]string{"robot_arm_20270101"}, []semperv1.RulePolicy{semperv1.RulePolicy_RULE_POLICY_UNSPECIFIED}},
		{"a custom tool", `{"tools":[{"type":"custom","name":"lookup"}]}`, nil, nil},
		{"not JSON Semper reads", `{"tools":"many"}`, nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rules := claudeRules(json.RawMessage(tt.raw))
			if len(rules) != len(tt.whats) {
				t.Fatalf("rules = %v, want %v", rules, tt.whats)
			}
			for i, r := range rules {
				if r.What != tt.whats[i] || r.Policy != tt.pols[i] || r.Words == "" {
					t.Errorf("rule %d = %v, want %s %s with words", i, r, tt.whats[i], tt.pols[i])
				}
			}
		})
	}
}
