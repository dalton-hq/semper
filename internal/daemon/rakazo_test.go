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

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/official"
	"github.com/dalton-hq/semper/internal/provider"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
)

// A stand-in for a Rakazo the person runs on this computer (DECISIONS 336,
// 337): it registers with its docs' return address, waits for the person's
// Allow, its bot checks in, and it asks Semper at its interval whether
// something waits. The person's message is one event, once, without its words.
// Never the real Rakazo: nobody has tried that yet.
func TestARakazoOnThisComputerConnectsAndWatches(t *testing.T) {
	port := freePort(t)
	funnel := httptest.NewTLSServer(httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", port)}))
	t.Cleanup(funnel.Close)
	ports := make(chan int, 4)
	r := start(t, shortDir(t), func(o *Options) {
		o.Official = &OfficialOptions{Store: NewMemOfficialStore(OfficialSettings{Port: port}, ""),
			Listening: func(p int, _ string) { ports <- p },
			Connector: &MCPConnectorOptions{Store: NewMemMCPConnectorStore(MCPConnectorSettings{On: []provider.ID{mcpconn.RakazoID}, PublicHost: publicHost}),
				Funnel: func(_ context.Context, p int) official.Funnel {
					return official.Funnel{Tailscale: official.Tailscale{Installed: true, LoggedIn: true, DNSName: publicHost}, Public: p == port}
				},
				DoorClient: toServer(funnel)}}
	})
	select {
	case <-ports:
	case <-time.After(15 * time.Second):
		t.Fatal("the door never listened")
	}
	client := apiClient(r, signIn(t, r))
	ctx := context.Background()
	if got, err := client.GetConnectorSetup(ctx, connect.NewRequest(&semperv1.GetConnectorSetupRequest{Provider: "rakazo", CheckFunnel: true})); err != nil ||
		got.Msg.Setup.ConnectorUrl != "https://"+publicHost+"/mcp/rakazo" {
		t.Fatalf("setup = %+v, %v", got, err)
	}
	d := connDoor{t: t, base: fmt.Sprintf("http://127.0.0.1:%d", port)}
	token := d.connect(mcpconn.Rakazo, "http://127.0.0.1:5173/mcp/oauth/callback", client)
	bot := mcpAt(t, port, "/mcp/rakazo", token)
	callTool(t, bot, "semper_checkin", map[string]any{"agent": "mailroom", "run_title": "Sort the mail"})
	waitFor(t, client, "the bot", func(s *semperv1.GetSnapshotResponse) bool { return hasBot(s, "rakazo:mailroom") })

	type polled struct {
		Events []struct {
			Name string            `json:"name"`
			Data map[string]string `json:"data"`
		} `json:"events"`
		Cursor string `json:"cursor"`
	}
	poll := func(cursor string) polled {
		t.Helper()
		from := "null"
		if cursor != "" {
			from = fmt.Sprintf("%q", cursor)
		}
		res, body := d.rpc("/mcp/rakazo", token, `{"jsonrpc":"2.0","id":1,"method":"events/poll","params":{"name":"answers_waiting","arguments":{"agent":"mailroom"},"cursor":`+from+`,"maxEvents":10,"maxAgeMs":172800000}}`)
		var out struct {
			Result *polled `json:"result"`
		}
		if err := json.Unmarshal([]byte(body), &out); err != nil || res.StatusCode != http.StatusOK || out.Result == nil || out.Result.Cursor == "" {
			t.Fatalf("poll = %d %s", res.StatusCode, body)
		}
		if strings.Contains(body, "Lisbon") {
			t.Fatalf("a poll carries your words: %s", body)
		}
		return *out.Result
	}
	first := poll("")
	if len(first.Events) != 0 {
		t.Fatalf("the first look = %+v", first)
	}
	if _, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "rakazo:mailroom", Text: "Which emails about Lisbon are open?", ClientRequestId: "m1"})); err != nil {
		t.Fatal(err)
	}
	var next polled
	waitStatus(t, "the watch to hear that something waits", func() bool { next = poll(first.Cursor); return len(next.Events) == 1 })
	if e := next.Events[0]; e.Name != "answers_waiting" || len(e.Data) != 1 || e.Data["agent"] != "mailroom" {
		t.Errorf("the event = %+v", e)
	}
	if again := poll(next.Cursor); len(again.Events) != 0 {
		t.Errorf("one message woke it twice: %+v", again)
	}
	res := callTool(t, bot, "semper_answers", map[string]any{"agent": "mailroom"})
	if b, _ := json.Marshal(res.StructuredContent); !strings.Contains(string(b), "about Lisbon") {
		t.Errorf("semper_answers = %s", b)
	}
}
