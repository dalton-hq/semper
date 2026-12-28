package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/official"
	"github.com/dalton-hq/semper/internal/provider"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
)

// ownApp is an app of the person's own, connected as "Another MCP agent".
type ownApp struct {
	t      *testing.T
	client semperv1connect.SemperServiceClient
	s      *mcp.ClientSession
	chat   string
}

func newOwnApp(t *testing.T) *ownApp {
	t.Helper()
	port, ports := freePort(t), make(chan int, 4)
	r := start(t, shortDir(t), func(o *Options) {
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: port}, ""), Listening: func(p int, _ string) { ports <- p },
			Connector: &MCPConnectorOptions{Store: NewMemMCPConnectorStore(MCPConnectorSettings{On: []provider.ID{mcpconn.OtherID}, PublicHost: publicHost}),
				Funnel: func(_ context.Context, p int) official.Funnel {
					return official.Funnel{Tailscale: official.Tailscale{Installed: true, LoggedIn: true, DNSName: publicHost}, Public: p == port}
				}}}
	})
	select {
	case <-ports:
	case <-time.After(15 * time.Second):
		t.Fatal("the door never listened")
	}
	a := &ownApp{t: t, client: apiClient(r, signIn(t, r))}
	token := connDoor{t: t, base: fmt.Sprintf("http://127.0.0.1:%d", port)}.connect(mcpconn.Other, "http://localhost:4000/back", a.client)
	a.s = mcpAt(t, port, "/mcp/other", token)
	var in struct {
		Chat string `json:"chat"`
	}
	a.call("semper_checkin", map[string]any{"job": "Posts going out"}, &in)
	a.chat = in.Chat
	return a
}

// call is one tool call as the app: its words, and false when Semper refused it.
func (a *ownApp) call(tool string, args map[string]any, into any) (string, bool) {
	a.t.Helper()
	args["agent"] = "poster"
	res, err := a.s.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		a.t.Fatalf("%s: %v", tool, err)
	}
	if into != nil {
		b, _ := json.Marshal(res.StructuredContent)
		if err := json.Unmarshal(b, into); err != nil {
			a.t.Fatalf("%s: %v in %s", tool, err, b)
		}
	}
	var words strings.Builder
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			words.WriteString(t.Text)
		}
	}
	return words.String(), !res.IsError
}

func (a *ownApp) ask(question string, more map[string]any) (id string) {
	a.t.Helper()
	args := map[string]any{"question": question, "options": []string{"Send it", "Skip it"}, "chat": a.chat}
	for k, v := range more {
		args[k] = v
	}
	var out struct {
		ID string `json:"ask_id"`
	}
	if words, ok := a.call("semper_ask", args, &out); !ok || out.ID == "" {
		a.t.Fatalf("ask: %q", words)
	}
	return out.ID
}

// open are the app's questions that still need you.
func (a *ownApp) open() (out []*semperv1.Interrupt) {
	a.t.Helper()
	snap, err := a.client.GetSnapshot(context.Background(), connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		a.t.Fatal(err)
	}
	for _, in := range snap.Msg.Interrupts {
		if in.BotKey == "mcp-agent:poster" {
			out = append(out, in)
		}
	}
	return out
}

// An app asks "planned for 19:00, send it?". At 23:00 that must not stand in
// the Inbox any more: the app says when it stops mattering, and when it was
// decided in the app (DECISIONS 359).
func TestYourAppEndsItsOwnQuestions(t *testing.T) {
	t.Parallel()
	a := newOwnApp(t)

	id := a.ask("Planned for 19:00. Send it?", map[string]any{"expires_in": 3600})
	got := a.open()
	if len(got) != 1 || !got[0].DeadlineHard || got[0].DeadlineAt == nil {
		t.Fatalf("a question with a time = %+v", got)
	}
	if left := time.Until(got[0].DeadlineAt.AsTime()); left < 55*time.Minute || left > time.Hour {
		t.Errorf("it ends in %s", left)
	}
	if words, ok := a.call("semper_take_back", map[string]any{"ask_id": id}, nil); !ok || !strings.Contains(words, "Taken back") {
		t.Fatalf("take back: %v %q", ok, words)
	}
	if got := a.open(); len(got) != 0 {
		t.Fatalf("still in the Inbox: %+v", got)
	}
	if words, ok := a.call("semper_take_back", map[string]any{"ask_id": id}, nil); !ok || !strings.Contains(words, "over already") {
		t.Errorf("twice: %v %q", ok, words)
	}
	runs, err := a.client.ListRuns(context.Background(), connect.NewRequest(&semperv1.ListRunsRequest{BotKey: "mcp-agent:poster"}))
	if err != nil || len(runs.Msg.Runs) != 1 {
		t.Fatalf("runs = %v, %v", runs, err)
	}
	run, err := a.client.GetRun(context.Background(), connect.NewRequest(&semperv1.GetRunRequest{RunId: runs.Msg.Runs[0].Id}))
	if err != nil {
		t.Fatal(err)
	}
	said := ""
	for _, m := range run.Msg.Messages {
		if m.Ask != nil && m.Ask.EntryId == id {
			said = m.Ask.Status
		}
	}
	if said != "taken_back" {
		t.Errorf("its thread does not say who ended it: %q", said)
	}

	// One whose time is over goes by itself.
	a.ask("Now or never?", map[string]any{"expires_in": 1})
	eventually(t, "the question ends", func() bool { return len(a.open()) == 0 })

	// An answer the person gave is never lost to a take back.
	id = a.ask("The next one?", nil)
	in := a.open()[0]
	if _, err := a.client.AnswerAsk(context.Background(), connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: in.Id, ClientRequestId: "a1",
		Action: semperv1.AskAction_ASK_ACTION_CHOOSE, Values: []string{"Send it"}})); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the answer is in", func() bool { return len(a.open()) == 0 })
	if words, ok := a.call("semper_take_back", map[string]any{"ask_id": id}, nil); !ok || !strings.Contains(words, "semper_answers") {
		t.Errorf("after an answer: %v %q", ok, words)
	}
	if words, _ := a.call("semper_answers", map[string]any{"chat": a.chat}, nil); !strings.Contains(words, "Send it") {
		t.Errorf("the answer = %q", words)
	}

	if words, ok := a.call("semper_take_back", map[string]any{"ask_id": "ask_made_up"}, nil); ok || !strings.Contains(words, "no question") {
		t.Errorf("an id Semper never gave: %v %q", ok, words)
	}
}
