package daemon

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dalton-hq/semper/internal/official"
)

// DemoOfficialKey is the demo's made-up key. It opens nothing but the demo's
// own MCP server on 127.0.0.1.
const DemoOfficialKey = official.KeyPrefix + "demo_not_a_real_key"

// DemoOfficialAgent is the demo's agent that reports to Semper.
const DemoOfficialAgent = "scout"

// OfficialDemo is Semper's MCP server for --scenario demo: official mode
// (DECISIONS 175) with a made-up key and scout, a scripted agent that checks
// in, reports and asks through it with the official MCP SDK's client, the
// way a Grok Bot agent would; and the demo's Claude Duet, OpenAI dots,
// Meta Muse and Rakazo agents (connectordemo.go). When the person answers, each picks
// the answer up and reports again. Nothing reaches a platform.
func OfficialDemo(ctx context.Context, log *slog.Logger) *OfficialOptions {
	o := makersDemo(ctx, log)
	o.Store = NewMemOfficialStore(OfficialSettings{On: true, Agents: []OfficialAgentSettings{{Key: DemoOfficialAgent}}}, DemoOfficialKey)
	// The Inbox shows one made-up card that says another MCP agent's address
	// changed (DECISIONS 287).
	o.Connector.DemoAddressChange = true
	play := o.Listening
	var once sync.Once
	o.Listening = func(port int, key string) {
		play(port, key)
		once.Do(func() { go runScout(ctx, port, DemoOfficialKey, log, time.Second) })
	}
	return o
}

// BotsDemo is Semper's MCP server for --scenario bots (DECISIONS 304, 405):
// official mode with a made-up key and three Grok Bot agents, planner, travel
// and studio. The other platforms start off, as they do for a person.
func BotsDemo(ctx context.Context, log *slog.Logger) *OfficialOptions {
	if log == nil {
		log = slog.Default()
	}
	agents := newGrokBotDemoAgents()
	var settings []OfficialAgentSettings
	for _, a := range agents {
		settings = append(settings, OfficialAgentSettings{Key: a.agent.Name})
	}
	return &OfficialOptions{
		Store:      NewMemOfficialStore(OfficialSettings{On: true, Agents: settings}, DemoOfficialKey),
		Demo:       true,
		demoAgents: agents,
		Connector:  &MCPConnectorOptions{Store: NewMemMCPConnectorStore(MCPConnectorSettings{})},
		Listening:  playOnce(ctx, agents, log),
	}
}

// playOnce starts the demo's agents the first time the door listens.
func playOnce(ctx context.Context, agents []*demoAgent, log *slog.Logger) func(port int, key string) {
	var once sync.Once
	return func(port int, _ string) {
		once.Do(func() {
			for _, a := range agents {
				go a.play(ctx, port, log, demoAgentBeat)
			}
		})
	}
}

// makersDemo is the part of --scenario demo that reports through the Semper
// connector: the Claude Duet, OpenAI dots, Meta Muse and Rakazo agents. The
// connector's public address and its door check are made up: nothing leaves
// this computer.
func makersDemo(ctx context.Context, log *slog.Logger) *OfficialOptions {
	if log == nil {
		log = slog.Default()
	}
	agents := newDemoAgents()
	return &OfficialOptions{
		Store:     NewMemOfficialStore(OfficialSettings{}, ""),
		Demo:      true,
		Connector: &MCPConnectorOptions{Store: NewMemMCPConnectorStore(MCPConnectorSettings{On: demoPlatforms(agents)}), demoAgents: agents},
		Listening: playOnce(ctx, agents, log),
	}
}

type bearerTransport struct{ key string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.key)
	return http.DefaultTransport.RoundTrip(r)
}

// runScout plays the demo's agent. beat paces it.
func runScout(ctx context.Context, port int, key string, log *slog.Logger, beat time.Duration) {
	if log == nil {
		log = slog.Default()
	}
	c := mcp.NewClient(&mcp.Implementation{Name: "semper-demo-scout", Version: "1"}, nil)
	tr := &mcp.StreamableClientTransport{Endpoint: fmt.Sprintf("http://127.0.0.1:%d%s", port, official.Path),
		HTTPClient: &http.Client{Transport: bearerTransport{key}, Timeout: 30 * time.Second}, MaxRetries: -1}
	wait := func(n int) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(time.Duration(n) * beat):
			return true
		}
	}
	// The demo's other agents open the door too, maybe before official mode has
	// its key: scout tries again until it is let in.
	s, err := c.Connect(ctx, tr, nil)
	for tries := 1; err != nil && tries < 10; tries++ {
		if !wait(1) {
			return
		}
		s, err = c.Connect(ctx, tr, nil)
	}
	if err != nil {
		log.Warn("the demo's scout could not reach the MCP server", "err", err)
		return
	}
	defer s.Close()
	call := func(tool string, args map[string]any) (*mcp.CallToolResult, bool) {
		args["agent"] = DemoOfficialAgent
		res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil || res.IsError {
			log.Warn("the demo's scout call failed", "tool", tool, "err", err)
			return nil, false
		}
		return res, true
	}
	steps := []struct {
		beats int
		tool  string
		args  map[string]any
	}{
		{2, "semper_checkin", map[string]any{"run_title": "Morning scan of release notes"}},
		{3, "semper_report", map[string]any{"status": "done", "summary": "Read 14 release notes. Two change how your agents sign in.",
			"links": []map[string]string{{"url": "https://github.com/example/agent-kit/releases/tag/v2.4.0", "title": "agent-kit 2.4.0 release notes"}}}},
		{2, "semper_suggest", map[string]any{"tasks": scoutSuggests}},
		{4, "semper_checkin", map[string]any{"run_title": "Plan tomorrow's scan"}},
		{1, "semper_ask", map[string]any{"question": "Which source should I read first tomorrow?",
			"options": []string{"Hacker News", "GitHub releases", "Lobsters"}, "urgency": "normal"}},
	}
	for _, st := range steps {
		if !wait(st.beats) {
			return
		}
		if _, ok := call(st.tool, st.args); !ok {
			return
		}
	}
	// scout checks for the answer now and then, as a run would at its start.
	for wait(4) {
		res, ok := call("semper_answers", map[string]any{})
		if !ok {
			return
		}
		answer := answerText(res)
		if answer == "" {
			continue
		}
		if strings.Contains(answer, "semper_suggest") {
			// Suggest tasks: scout answers through the tool and waits on.
			call("semper_suggest", map[string]any{"tasks": scoutSuggests[:1]})
			continue
		}
		call("semper_checkin", map[string]any{"run_title": "Act on your answer"})
		if !wait(2) {
			return
		}
		call("semper_report", map[string]any{"status": "done", "summary": "Noted. Tomorrow I start with " + answer + "."})
		return
	}
}

// scoutSuggests is what scout suggests through semper_suggest (DECISIONS 260).
var scoutSuggests = []map[string]string{
	{"title": "Move two agents to the new agent-kit sign-in", "why": "agent-kit 2.4.0 drops the old token flow next month."},
	{"title": "Add Lobsters to the morning scan", "why": "Three of this week's best links were there first."},
}

// answerText is the first item's words from semper_answers, or "".
func answerText(res *mcp.CallToolResult) string {
	m, ok := res.StructuredContent.(map[string]any)
	if !ok {
		return ""
	}
	items, _ := m["items"].([]any)
	if len(items) == 0 {
		return ""
	}
	first, _ := items[0].(map[string]any)
	text, _ := first["text"].(string)
	return strings.TrimSpace(text)
}
