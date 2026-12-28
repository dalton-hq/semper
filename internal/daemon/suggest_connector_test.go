package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/official"
	"github.com/dalton-hq/semper/internal/provider"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/suggest"
)

// TestSuggestedTasksThroughTheConnector: Claude Duet and an OpenAI dot, each
// connected with the person's code, get Suggest tasks the way they get any
// words (Duet at its next semper_answers, the dot woken by one event),
// answer through semper_suggest, and get Start's words the same way. Dismiss
// sends nothing (DECISIONS 260, 263).
func TestSuggestedTasksThroughTheConnector(t *testing.T) {
	dot := &fakeDot{}
	chatgpt := httptest.NewTLSServer(dot)
	t.Cleanup(chatgpt.Close)
	port := freePort(t)
	funnel := httptest.NewTLSServer(httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", port)}))
	t.Cleanup(funnel.Close)
	ports := make(chan int, 4)
	r := start(t, shortDir(t), func(o *Options) {
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: port}, ""),
			Listening: func(p int, _ string) { ports <- p },
			Connector: &MCPConnectorOptions{Store: NewMemMCPConnectorStore(MCPConnectorSettings{On: []provider.ID{mcpconn.DuetID, mcpconn.DotsID}}),
				Funnel: func(_ context.Context, p int) official.Funnel {
					return official.Funnel{Tailscale: official.Tailscale{Installed: true, LoggedIn: true, DNSName: publicHost}, Public: p == port}
				},
				DoorClient: toServer(funnel), EventsClient: toServer(chatgpt)}}
	})
	select {
	case <-ports:
	case <-time.After(15 * time.Second):
		t.Fatal("the door never listened")
	}
	client := apiClient(r, signIn(t, r))
	ctx := context.Background()
	if _, err := client.GetConnectorSetup(ctx, connect.NewRequest(&semperv1.GetConnectorSetupRequest{Provider: "claude-duet", CheckFunnel: true})); err != nil {
		t.Fatal(err)
	}
	d := connDoor{t: t, base: fmt.Sprintf("http://127.0.0.1:%d", port)}
	duet := mcpAt(t, port, "/mcp/duet", d.connect(mcpconn.Duet, duetBack, client))
	dotsToken := d.connect(mcpconn.Dots, "https://chatgpt.com/connector_platform_oauth_redirect", client)
	sub := fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"events/subscribe","params":{"name":"answers_waiting","arguments":{"agent":"scout"},"delivery":{"mode":"webhook","url":%q,"secret":%q}}}`, dotsHook, dotsSecret)
	if res, body := d.rpc("/mcp/dots", dotsToken, sub); res.StatusCode != http.StatusOK {
		t.Fatalf("subscribe = %d %s", res.StatusCode, body)
	}
	dots := mcpAt(t, port, "/mcp/dots", dotsToken)

	for _, tt := range []struct {
		name, agent, botKey string
		s                   *mcp.ClientSession
		woken               int // events the dot has got once the words wait
	}{
		{"Claude Duet", "planner", "claude-duet:planner", duet, 0},
		{"OpenAI dots", "scout", "openai-dots:scout", dots, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			callTool(t, tt.s, "semper_checkin", map[string]any{"agent": tt.agent, "run_title": "Weekly plan"})
			waitFor(t, client, "the agent", func(s *semperv1.GetSnapshotResponse) bool { return hasBot(s, tt.botKey) })

			// Suggest tasks: Semper's fixed words and the tool line, held for the agent.
			if _, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: tt.botKey,
				Text: suggest.Prompt(true), Suggest: true, ClientRequestId: "ask-" + tt.agent})); err != nil {
				t.Fatal(err)
			}
			if tt.woken > 0 {
				waitStatus(t, "the dot was woken", func() bool { evs, _ := dot.got(); return len(evs) == tt.woken })
			}
			picked := func(want string) {
				t.Helper()
				waitStatus(t, "semper_answers hands over "+want, func() bool {
					res := callTool(t, tt.s, "semper_answers", map[string]any{"agent": tt.agent})
					b, _ := json.Marshal(res.StructuredContent)
					return strings.Contains(string(b), want)
				})
			}
			picked(suggest.ToolLine)

			callTool(t, tt.s, "semper_suggest", map[string]any{"agent": tt.agent, "tasks": []map[string]string{
				{"title": "Plan the launch week", "why": "Thursday is the deadline."}, {"title": "Close the stale issues"}}})
			snap := waitFor(t, client, "the suggestions", func(s *semperv1.GetSnapshotResponse) bool {
				a := askOf(s, tt.botKey)
				return len(suggestedBy(s, tt.botKey, semperv1.SuggestionSource_SUGGESTION_SOURCE_TOOL)) == 2 &&
					a != nil && a.State == semperv1.SuggestAskState_SUGGEST_ASK_STATE_READ
			})
			var plan, stale *semperv1.Suggestion
			for _, x := range snap.Suggestions {
				if x.BotKey == tt.botKey && x.Title == "Plan the launch week" {
					plan = x
				}
				if x.BotKey == tt.botKey && x.Title == "Close the stale issues" {
					stale = x
				}
			}
			if plan == nil || stale == nil || plan.Why != "Thursday is the deadline." {
				t.Fatalf("suggestions = %v", snap.Suggestions)
			}

			// Start: the task's words, held for the agent like any message.
			start := suggest.StartText(plan.Title, plan.Why)
			if _, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: tt.botKey,
				Text: start, SuggestionId: plan.Id, ClientRequestId: "start-" + tt.agent})); err != nil {
				t.Fatal(err)
			}
			picked(start)
			// Dismiss: nothing reaches the agent.
			if _, err := client.DismissSuggestion(ctx, connect.NewRequest(&semperv1.DismissSuggestionRequest{SuggestionId: stale.Id})); err != nil {
				t.Fatal(err)
			}
			waitFor(t, client, "started and dismissed", func(s *semperv1.GetSnapshotResponse) bool {
				states := map[string]semperv1.SuggestionState{}
				for _, x := range s.Suggestions {
					states[x.Id] = x.State
				}
				_, shown := states[stale.Id]
				return states[plan.Id] == semperv1.SuggestionState_SUGGESTION_STATE_STARTED && !shown
			})
			res := callTool(t, tt.s, "semper_answers", map[string]any{"agent": tt.agent})
			if b, _ := json.Marshal(res.StructuredContent); strings.Contains(string(b), "stale") {
				t.Errorf("a dismissed suggestion reached the agent: %s", b)
			}
		})
	}
	// The dot's events carried no words: only its name, each time.
	evs, _ := dot.got()
	for _, e := range evs {
		if s := fmt.Sprint(e); strings.Contains(s, "launch") || strings.Contains(s, "Suggested") {
			t.Errorf("an event carried words: %v", e)
		}
	}
}
