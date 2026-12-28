package official

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dalton-hq/semper/internal/official/connlog"
	"github.com/dalton-hq/semper/internal/official/quietlog"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
)

// logLines are a platform's connection log, oldest first: why, agent, tool,
// words and the count.
func (h *harness) logLines(p provider.ID) []string {
	h.t.Helper()
	es, err := h.connLog.List(context.Background(), p, 100)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []string
	for i := len(es) - 1; i >= 0; i-- {
		e := es[i]
		if e.Kind != connlog.KindRefused {
			h.t.Fatalf("a call made a %s entry: %+v", e.Kind, e)
		}
		out = append(out, fmt.Sprintf("%s|%s|%s|%s x%d", e.Outcome, e.Agent, e.Tool, e.Words, e.Count))
	}
	return out
}

func mcpPost(t *testing.T, h *harness, path, token string) int {
	t.Helper()
	res := postAt(t, h, path, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, func(r *http.Request) {
		r.Header.Del("Authorization")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
	})
	return res.StatusCode
}

// An app that calls a platform that is off reads why, and the person hears of
// it, but not of a browser or of somebody who only looks (DECISIONS 358).
func TestACallToAPlatformThatIsOff(t *testing.T) {
	h := newHarness(t, Limits{})
	h.mu.Lock()
	h.rosters[connector.OtherID] = nil
	h.mu.Unlock()
	var heard []provider.ID
	h.srv.opt.Knocked = func(p provider.ID) { heard = append(heard, p) }
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize"}`
	ask := func(method, path string, with func(*http.Request)) string {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if with != nil {
			with(r)
		}
		w := httptest.NewRecorder()
		h.srv.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d", method, path, w.Code)
		}
		return strings.TrimSpace(w.Body.String())
	}
	if got := ask("POST", "/mcp/other", nil); got != "Another MCP agent is off in Semper. Turn it on in Semper's Settings, under Connections, then connect again." {
		t.Errorf("it reads %q", got)
	}
	if len(heard) != 1 || heard[0] != connector.OtherID {
		t.Errorf("heard %v", heard)
	}
	ask("GET", "/mcp/other", nil)
	ask("POST", "/mcp/other", func(r *http.Request) { r.Header.Set("Origin", "https://example.com") })
	ask("POST", "/mcp/other", func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	if got := ask("POST", "/", nil); !strings.HasPrefix(got, "This is not a platform's address in Semper. Copy the whole address") {
		t.Errorf("it reads %q", got)
	}
	if len(heard) != 1 {
		t.Errorf("heard %v", heard)
	}
}

// TestRefusedCallsAreInTheConnectionLog (DECISIONS 298): a call the door or
// a tool refused leaves no input, so the platform's connection log says why,
// in words: a path no platform has, a platform that is off, a token Semper
// does not take, arguments it cannot keep, a name it cannot keep, a tool it
// does not have. The same refusal again is one line with a count. A call
// that went through writes nothing there. No token is ever written.
func TestRefusedCallsAreInTheConnectionLog(t *testing.T) {
	h := newHarness(t, Limits{})

	// The door: paths, tokens and a platform that is off.
	for path, want := range map[string]int{"/mcp/duett": 404, "/": 404, "/wp-login.php": 404} {
		if got := mcpPost(t, h, path, "duet-token"); got != want {
			t.Fatalf("%s: %d", path, got)
		}
	}
	for _, c := range []struct {
		token string
		want  int
	}{{"", 401}, {"smp_at_old_revoked_token", 401}, {"smp_at_old_revoked_token", 401}, {"dots-token", 401}} {
		if got := mcpPost(t, h, "/mcp/duet", c.token); got != c.want {
			t.Fatalf("token %q: %d", c.token, got)
		}
	}
	h.mu.Lock()
	h.rosters[connector.OtherID] = nil
	h.mu.Unlock()
	if got := mcpPost(t, h, "/mcp/other", "other-token"); got != 404 {
		t.Fatalf("a platform that is off: %d", got)
	}
	// Grok Bot's path keeps its own sheet: a wrong key writes nothing here.
	if got := mcpPost(t, h, "/mcp", "nope"); got != 401 {
		t.Fatalf("Grok Bot without its key: %d", got)
	}

	// The tools: arguments, names, a schema and a tool Semper does not have.
	s := h.clientAt("/mcp/duet", "duet-token")
	call(t, s, "semper_checkin", map[string]any{"agent": "blog"})
	call(t, s, "semper_report", map[string]any{"agent": "blog", "status": "done", "summary": "Posted."})
	for range 2 {
		if res, _ := call(t, s, "semper_report", map[string]any{"agent": "blog", "status": "finished", "summary": "Posted."}); !res.IsError {
			t.Fatal("a status Semper does not know")
		}
	}
	if res, _ := call(t, s, "semper_checkin", map[string]any{"agent": "Blog Post!"}); !res.IsError {
		t.Fatal("a name Semper cannot keep")
	}
	if res, _ := call(t, s, "semper_report", map[string]any{"agent": "blog", "status": "done", "summary": 42}); !res.IsError {
		t.Fatal("a summary that is not text")
	}
	if res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: "semper_delete_everything", Arguments: map[string]any{"agent": "blog"}}); err == nil && !res.IsError {
		t.Fatal("a tool Semper does not have")
	}

	door := h.logLines("")
	wantDoor := []string{
		"unknown_path|||Refused a call to /mcp/duett: no platform has that path. Each platform's address ends in /mcp/duet, /mcp/dots, /mcp/muse, /mcp/rakazo or /mcp/other. x1",
		"unknown_path|||Refused a call to /: no platform has that path. Each platform's address ends in /mcp/duet, /mcp/dots, /mcp/muse, /mcp/rakazo or /mcp/other. x1",
		"unknown_path|||Refused a call to a path Semper does not serve. x1",
	}
	if !sameSet(door, wantDoor) {
		t.Errorf("the door's log:\n%s", strings.Join(door, "\n"))
	}
	duet := h.logLines(connector.DuetID)
	wantDuet := []string{
		"no_token|||Refused a call with no connection. Claude does this when it starts to connect: you then Allow it in Semper. x1",
		"unknown_token|||Refused a call with a token Semper does not know: from a revoked connection, or one that expired long ago. Claude must connect again, and you Allow it in Semper. x2",
		"other_platform|||Refused a call to /mcp/duet with a token Semper made for OpenAI dots. Give Claude Duet its own address, ending in /mcp/duet. x1",
		"arguments|blog|semper_report|Refused semper_report from blog: status must be one of done, failed, blocked or working. x2",
		"agent||semper_checkin|Refused semper_checkin: " + SelfNameWords + " x1",
		"arguments|blog|semper_report|Refused semper_report from blog: its arguments did not match the tool, so Semper kept nothing. x1",
		"arguments|blog|a tool|Refused a tool from blog: Semper has no tool by that name. x1",
	}
	if strings.Join(duet, "\n") != strings.Join(wantDuet, "\n") {
		t.Errorf("Claude Duet's log:\n%s\nwant:\n%s", strings.Join(duet, "\n"), strings.Join(wantDuet, "\n"))
	}
	other := h.logLines(connector.OtherID)
	if len(other) != 1 || !strings.Contains(other[0], "platform_off|||Refused a call: Another MCP agent is off in Semper.") {
		t.Errorf("a platform that is off: %v", other)
	}
	if g := h.logLines(connector.GrokBotID); len(g) != 0 {
		t.Errorf("Grok Bot's official mode wrote %v", g)
	}
	all := strings.Join(append(append(door, duet...), other...), "\n")
	for _, secret := range []string{"duet-token", "dots-token", "other-token", "smp_at_old_revoked_token", testKey} {
		if strings.Contains(all, secret) {
			t.Fatalf("the connection log keeps a token: %s", secret)
		}
		// Nor does Semper's own log, for either way in: OAuth tokens and Grok Bot's key.
		if strings.Contains(h.logs.String(), secret) {
			t.Fatalf("Semper's log keeps a token: %s\n%s", secret, h.logs.String())
		}
	}
}

// Anyone who knows Semper's address can be refused without end (DECISIONS
// 312). The door writes a few of those down, never all, and never a long
// stranger's text.
func TestAFloodOfRefusalsIsNotAllWrittenDown(t *testing.T) {
	h := newHarness(t, Limits{PerMinute: 10, Burst: 10})
	long := "/mcp/" + strings.Repeat("x", 8000)
	codes := map[int]int{}
	for i := range 500 {
		codes[from(h, "127.0.0.1:1", fmt.Sprintf("/mcp/%d", i), "")]++
		codes[from(h, "127.0.0.1:1", long, "")]++
	}
	if codes[http.StatusNotFound] != 10 || codes[http.StatusTooManyRequests] != 990 {
		t.Errorf("answers: %v", codes)
	}
	if n := len(h.logLines("")); n > 10 {
		t.Errorf("%d lines in the connection log", n)
	}
	if got := h.logs.String(); strings.Count(got, "mcp request refused") != quietlog.PerMinute || len(got) > 10_000 {
		t.Errorf("Semper's log: %d lines, %d bytes", strings.Count(got, "\n"), len(got))
	}
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := map[string]int{}
	for _, x := range a {
		seen[x]++
	}
	for _, x := range b {
		if seen[x]--; seen[x] < 0 {
			return false
		}
	}
	return true
}
