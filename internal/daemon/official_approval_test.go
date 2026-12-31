package daemon

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/official"
	"github.com/dalton-hq/semper/internal/provider/grokofficial"
)

// TestAnApprovalGoesFromTheAgentToThePersonAndBack: two Grok Bot agents ask
// before they act (DECISIONS 408). One has a webhook routine, so a yes starts
// one run with what was approved. The other has none, so its no waits until
// it looks. Nothing goes out before the person answers.
func TestAnApprovalGoesFromTheAgentToThePersonAndBack(t *testing.T) {
	routine := newFakeRoutine(t)
	u, _ := url.Parse(routine.srv.URL)
	store := NewMemOfficialStore(OfficialSettings{On: true, Port: freePort(t), Agents: []OfficialAgentSettings{
		{Key: "herald", WebhookURL: routine.srv.URL + "/r/aut_1"}}}, "semper_mcp_test_key")
	store.SetWebhookKey("herald", "rk_routine_key")
	ports := make(chan int, 1)
	r := start(t, shortDir(t), func(o *Options) {
		o.Official = &OfficialOptions{Store: store,
			Adapter:   grokofficial.Options{Policy: grokofficial.Policy{Domains: []string{u.Hostname()}, Port: u.Port()}, Client: routine.srv.Client()},
			Tailscale: func(context.Context) official.Tailscale { return official.Tailscale{} },
			Listening: func(port int, _ string) { ports <- port }}
	})
	var port int
	select {
	case port = <-ports:
	case <-time.After(15 * time.Second):
		t.Fatal("the MCP server never listened")
	}
	client := apiClient(r, signIn(t, r))
	ctx := context.Background()
	s := mcpClient(t, port, "semper_mcp_test_key")

	ids := map[string]string{}
	for agent, action := range map[string]string{"herald": "Send the March invoice to dana@example.com", "blog": "Delete the old repo"} {
		callTool(t, s, "semper_checkin", map[string]any{"agent": agent, "run_title": "Clean up"})
		res := callTool(t, s, "semper_ask_approval", map[string]any{"agent": agent, "action": action, "details": "All of it, for " + agent})
		b, _ := json.Marshal(res.StructuredContent)
		var out struct {
			AskID string `json:"ask_id"`
		}
		_ = json.Unmarshal(b, &out)
		ids[agent] = out.AskID
	}
	asks := map[string]*semperv1.Interrupt{}
	waitFor(t, client, "both approvals", func(s *semperv1.GetSnapshotResponse) bool {
		for _, in := range s.Interrupts {
			if in.Ask != nil {
				asks[strings.TrimPrefix(in.BotKey, "grokbot-official:")] = in
			}
		}
		return len(asks) == 2
	})
	for agent, in := range asks {
		want := []semperv1.AskAction{semperv1.AskAction_ASK_ACTION_APPROVE, semperv1.AskAction_ASK_ACTION_DENY, semperv1.AskAction_ASK_ACTION_CHANGE}
		if in.Ask.Kind != "permission" || !slices.Equal(in.Ask.Actions, want) || in.Ask.WhyNot != "" {
			t.Errorf("%s: the person can do %v (%s) with a %s", agent, in.Ask.Actions, in.Ask.WhyNot, in.Ask.Kind)
		}
		if len(in.Ask.Details) != 1 || in.Ask.Details[0].Value != "All of it, for "+agent {
			t.Errorf("%s: shows %v", agent, in.Ask.Details)
		}
	}
	// It waits: no yes went anywhere on its own.
	if got := pickedUp(t, s, "blog"); len(routine.calls()) != 0 || len(got) != 0 {
		t.Fatalf("before any answer: the routine got %v, blog got %v", routine.calls(), got)
	}

	answer := func(agent, request, text string, action semperv1.AskAction) error {
		_, err := client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: asks[agent].Id, EntryHash: asks[agent].Ask.EntryHash,
			Action: action, Text: text, ClientRequestId: request}))
		return err
	}
	// An approval takes a yes or a no: words alone are neither.
	if err := answer("herald", "w1", "yes", semperv1.AskAction_ASK_ACTION_CUSTOM); err == nil {
		t.Error("words were taken for a yes")
	}
	if err := answer("herald", "y1", "", semperv1.AskAction_ASK_ACTION_APPROVE); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for len(routine.calls()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the yes never reached the routine")
		}
		time.Sleep(50 * time.Millisecond)
	}
	got := routine.calls()[0]
	if got["kind"] != "answer" || got["decision"] != "approved" || got["ask_id"] != ids["herald"] || got["question"] != "Send the March invoice to dana@example.com" ||
		got["details"] != "All of it, for herald" || !strings.Contains(got["text"].(string), "I approved this in Semper") {
		t.Errorf("the routine got %v", got)
	}

	if err := answer("blog", "n1", "Archive it instead", semperv1.AskAction_ASK_ACTION_CHANGE); err != nil {
		t.Fatal(err)
	}
	var items []official.Item
	for deadline := time.Now().Add(15 * time.Second); len(items) == 0; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the no never waited for the agent")
		}
		items = pickedUp(t, s, "blog")
	}
	if it := items[0]; it.Decision != "denied" || it.AskID != ids["blog"] || it.Question != "Delete the old repo" || it.Details != "All of it, for blog" ||
		!strings.Contains(it.Text, "Do not do it") || !strings.Contains(it.Text, "Archive it instead") {
		t.Errorf("blog got %+v", it)
	}

	// Both are over, on record as what they were, and a second yes goes nowhere.
	waitFor(t, client, "both to leave the inbox", func(s *semperv1.GetSnapshotResponse) bool {
		return !slices.ContainsFunc(s.Interrupts, func(in *semperv1.Interrupt) bool { return in.Id == asks["herald"].Id || in.Id == asks["blog"].Id })
	})
	if err := answer("herald", "y2", "", semperv1.AskAction_ASK_ACTION_APPROVE); err == nil {
		t.Error("a second yes was taken")
	}
	if n := len(routine.calls()); n != 1 {
		t.Errorf("the routine was called %d times", n)
	}
}

// pickedUp is what semper_answers hands an agent now.
func pickedUp(t *testing.T, s *mcp.ClientSession, agent string) []official.Item {
	t.Helper()
	res := callTool(t, s, "semper_answers", map[string]any{"agent": agent})
	b, _ := json.Marshal(res.StructuredContent)
	var out struct {
		Items []official.Item `json:"items"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out.Items
}
