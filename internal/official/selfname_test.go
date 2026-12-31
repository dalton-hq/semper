package official

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
)

// An agent on Claude Duet, OpenAI dots or another MCP agent needs nothing
// pasted (DECISIONS 284): what it must know reaches it through the connector
// itself, in the initialize instructions and in each tool's description, and
// it names itself.

var selfNamed = []struct {
	path, cred string
	p          provider.ID
	app        string // its own app, for the in_app rule; "" for none
	events     bool   // woken by answers_waiting
}{
	{"/mcp/duet", "duet-token", connector.DuetID, "Claude Duet", false},
	{"/mcp/dots", "dots-token", connector.DotsID, "ChatGPT", true},
	{"/mcp/muse", "muse-token", connector.MuseID, "Muse", false},
	{"/mcp/rakazo", "rakazo-token", connector.RakazoID, "Rakazo", false},
	{"/mcp/other", "other-token", connector.OtherID, "", false},
}

// agentDescription is the description of a tool's agent argument.
func agentDescription(t *testing.T, tool *mcp.Tool) string {
	t.Helper()
	b, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Properties map[string]struct {
			Description string `json:"description"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	return s.Properties["agent"].Description
}

func listTools(t *testing.T, s *mcp.ClientSession) map[string]*mcp.Tool {
	t.Helper()
	res, err := s.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*mcp.Tool{}
	for _, tool := range res.Tools {
		out[tool.Name] = tool
	}
	return out
}

func TestTheConnectorTellsTheAgentWhatToDo(t *testing.T) {
	h := newHarness(t, Limits{})
	for _, c := range selfNamed {
		t.Run(string(c.p), func(t *testing.T) {
			s := h.clientAt(c.path, c.cred)
			got := s.InitializeResult().Instructions
			for _, want := range []string{
				"semper_checkin", "semper_answers", "semper_ask", "semper_ask_approval", "semper_report", "semper_suggest",
				"a short name for yourself", "the same every run", "Never send secrets",
				nextTaskLine,                                                                                 // Keep going's next task waits there (DECISIONS 292)
				"gives you a chat id", "never in another one", "check in with job", "in asked", "in details", // DECISIONS 334, 335
			} {
				if !strings.Contains(got, want) {
					t.Errorf("instructions lack %q:\n%s", want, got)
				}
			}
			if has := strings.Contains(got, "in_app"); has != (c.app != "") {
				t.Errorf("instructions name in_app: %v, want %v:\n%s", has, c.app != "", got)
			}
			if c.app != "" && !strings.Contains(got, "only "+c.app+" can approve") {
				t.Errorf("instructions do not keep its own approvals in %s:\n%s", c.app, got)
			}
			if has := strings.Contains(got, "answers_waiting"); has != c.events {
				t.Errorf("instructions name answers_waiting: %v, want %v:\n%s", has, c.events, got)
			}
			if strings.Contains(got, "Semper id") || strings.Contains(got, "—") {
				t.Errorf("instructions ask for an id nobody gave it, or use an em dash:\n%s", got)
			}

			ts := listTools(t, s)
			checkin := agentDescription(t, ts["semper_checkin"])
			for _, want := range []string{"a short name for yourself", "the same every run", "lowercase letters, digits and -", "your own role or name"} {
				if !strings.Contains(checkin, want) {
					t.Errorf("semper_checkin's agent says %q, want %q", checkin, want)
				}
			}
			for _, name := range []string{"semper_report", "semper_ask", "semper_ask_approval", "semper_answers", "semper_suggest"} {
				if d := agentDescription(t, ts[name]); !strings.Contains(d, "check in with") || strings.Contains(d, "Semper id") {
					t.Errorf("%s's agent says %q", name, d)
				}
			}
			if d := ts["semper_checkin"].Description; !strings.Contains(d, "new name") {
				t.Errorf("semper_checkin does not say a new name adds the agent: %q", d)
			}
			if has := strings.Contains(ts["semper_checkin"].Description, "answers_waiting"); has != c.events {
				t.Errorf("semper_checkin names answers_waiting: %v, want %v", has, c.events)
			}
			if c.app != "" && !strings.Contains(ts["semper_ask"].Description, "in_app") {
				t.Errorf("semper_ask does not carry the in_app rule: %q", ts["semper_ask"].Description)
			}
			for tool, want := range map[string]string{"semper_checkin": "gives you a chat id for this conversation", "semper_report": detailsLine} {
				if !strings.Contains(ts[tool].Description, want) {
					t.Errorf("%s does not say %q: %q", tool, want, ts[tool].Description)
				}
			}
			if !strings.Contains(ts["semper_report"].Description, nextTaskLine) {
				t.Errorf("semper_report does not say to pick up the next task: %q", ts["semper_report"].Description)
			}
			if c.app != "" && !strings.Contains(ts["semper_report"].Description, "in_app") {
				t.Errorf("semper_report does not carry the in_app rule: %q", ts["semper_report"].Description)
			}
			for name, tool := range ts {
				if strings.Contains(tool.Description, "your instructions") {
					t.Errorf("%s points at instructions nobody pasted: %q", name, tool.Description)
				}
			}
		})
	}
}

// Grok Bot's official mode keeps its contract: the person gives each agent
// its Semper id, and the skill says to use it exactly.
func TestGrokBotKeepsItsSemperID(t *testing.T) {
	h := newHarness(t, Limits{})
	s := h.client(testKey)
	if got := s.InitializeResult().Instructions; got != Instructions {
		t.Errorf("Grok Bot's instructions changed:\n%s", got)
	}
	for name, tool := range listTools(t, s) {
		if d := agentDescription(t, tool); !strings.Contains(d, "your Semper id, exactly as your instructions give it") {
			t.Errorf("%s's agent on Grok Bot says %q", name, d)
		}
		if strings.Contains(tool.Description, nextTaskLine) {
			t.Errorf("%s on Grok Bot asks for a pickup: its next task comes as a new run", name)
		}
	}
	res, text := call(t, s, "semper_checkin", map[string]any{"agent": "Blog Post"})
	if !res.IsError || !strings.Contains(text, "Semper id") {
		t.Errorf("Grok Bot's refusal = %v %q", res.IsError, text)
	}
	_, text = call(t, s, "semper_checkin", map[string]any{"agent": "blog"})
	if text != "Checked in as blog. Nothing waits for you. Call semper_report when this run ends." {
		t.Errorf("Grok Bot's check-in said %q", text)
	}
}

func TestAnAgentNamesItselfOnItsFirstCheckIn(t *testing.T) {
	h := newHarness(t, Limits{})
	s := h.clientAt("/mcp/duet", "duet-token")
	res, text := call(t, s, "semper_checkin", map[string]any{"agent": "Blog", "run_title": "Daily post"})
	if res.IsError {
		t.Fatalf("check-in: %s", text)
	}
	if !strings.Contains(text, "Checked in as blog") || !strings.Contains(text, "new agent") || !strings.Contains(text, "Use blog every run") {
		t.Errorf("first check-in said %q", text)
	}
	if strings.Contains(text, "also knows") {
		t.Errorf("first agent of the platform was told of others: %q", text)
	}
	if run, ok := h.store.Model().OpenRun(connector.DuetID, "blog"); !ok || run.Summary != "Checked in: Daily post" {
		t.Errorf("open run = %+v, %v", run, ok)
	}
	if strings.Join(h.newOnes, ",") != "blog" {
		t.Errorf("new agents = %v", h.newOnes)
	}
	// The next run, the same name: nothing new to say.
	_, text = call(t, s, "semper_checkin", map[string]any{"agent": "blog", "chat": "chat1"})
	if text != "Checked in as blog. This is chat chat1 again. Nothing waits for you. Call semper_report when this run ends." {
		t.Errorf("second check-in said %q", text)
	}
}

func TestTwoNamesOnOneConnectionAreTwoAgents(t *testing.T) {
	h := newHarness(t, Limits{})
	s := h.clientAt("/mcp/duet", "duet-token")
	call(t, s, "semper_checkin", map[string]any{"agent": "planner", "run_title": "Plan the week"})
	_, text := call(t, s, "semper_checkin", map[string]any{"agent": "writer", "run_title": "Draft the post"})
	if !strings.Contains(text, "new agent") || !strings.Contains(text, "also knows planner") {
		t.Errorf("second agent's check-in said %q", text)
	}
	for _, a := range []string{"planner", "writer"} {
		if _, ok := h.store.Model().OpenRun(connector.DuetID, a); !ok {
			t.Errorf("no open run for %s", a)
		}
	}
	bots, err := h.rosters[connector.DuetID].(*connector.Adapter).ListBots(context.Background())
	if err != nil || len(bots) != 2 || bots[0].ID != "planner" || bots[1].ID != "writer" {
		t.Errorf("roster = %+v, %v", bots, err)
	}
	if strings.Join(h.newOnes, ",") != "planner,writer" {
		t.Errorf("new agents = %v", h.newOnes)
	}
}

func TestABadNameIsRefusedInOneSentence(t *testing.T) {
	h := newHarness(t, Limits{PerMinute: 1 << 20, Burst: 1 << 20}) // 180 calls at one instant
	for _, c := range selfNamed {
		s := h.clientAt(c.path, c.cred)
		for _, name := range []string{"", "Planner Bot", "-blog", "blog!", strings.Repeat("b", 49), "блог"} {
			for tool, args := range map[string]map[string]any{
				"semper_checkin":      {"agent": name},
				"semper_report":       {"agent": name, "status": "done", "summary": "x"},
				"semper_ask":          {"agent": name, "question": "q"},
				"semper_ask_approval": {"agent": name, "action": "a"},
				"semper_answers":      {"agent": name},
				"semper_suggest":      {"agent": name, "tasks": []map[string]string{{"title": "t"}}},
			} {
				res, text := call(t, s, tool, args)
				if !res.IsError || text != SelfNameWords {
					t.Errorf("%s %s %q: error=%v %q, want %q", c.p, tool, name, res.IsError, text, SelfNameWords)
				}
			}
		}
	}
	if !strings.HasSuffix(SelfNameWords, ".") || strings.Count(SelfNameWords, ". ") != 0 || strings.Contains(SelfNameWords, "Semper id") {
		t.Errorf("not one plain sentence: %q", SelfNameWords)
	}
	if n := len(h.store.Inputs()); n != 0 {
		t.Errorf("%d inputs recorded from refused names", n)
	}
}

// An agent that picks another name on a later run becomes a second agent:
// Semper never guesses that two names are one agent, and drops nothing. The
// check-in under the new name says so, and names the others, so the agent
// can go back to its old name at once.
func TestALaterRunUnderAnotherNameKeepsBothAndSaysSo(t *testing.T) {
	h := newHarness(t, Limits{})
	s := h.clientAt("/mcp/duet", "duet-token")
	call(t, s, "semper_checkin", map[string]any{"agent": "blog", "run_title": "Monday post"})
	m := h.store.Model()
	first, ok := m.OpenRun(connector.DuetID, "blog")
	if !ok {
		t.Fatal("no open run for blog")
	}
	call(t, s, "semper_report", map[string]any{"agent": "blog", "chat": first.ChatID, "status": "done", "summary": "Posted Monday's piece"})

	// The next day it calls itself something else.
	res, text := call(t, s, "semper_checkin", map[string]any{"agent": "blogger", "run_title": "Tuesday post"})
	if res.IsError {
		t.Fatalf("check-in: %s", text)
	}
	for _, want := range []string{"Checked in as blogger", "new agent", "also knows blog on Claude Duet", "semper_checkin again with that name"} {
		if !strings.Contains(text, want) {
			t.Errorf("check-in under a new name said %q, want %q", text, want)
		}
	}
	// Both are kept: the old one's history and the new one's run.
	if got, ok := m.Run(first.ID); !ok || got.State != engine.RunSucceeded || got.Summary != "Posted Monday's piece" {
		t.Errorf("blog's run = %+v, %v", got, ok)
	}
	if _, ok := m.OpenRun(connector.DuetID, "blogger"); !ok {
		t.Error("blogger's check-in was dropped")
	}
	// It goes back to its old name: that is blog's run again, with nothing new to say.
	_, text = call(t, s, "semper_checkin", map[string]any{"agent": "blog", "run_title": "Tuesday post"})
	if !strings.HasPrefix(text, "Checked in as blog. ") || strings.Contains(text, "new agent") {
		t.Errorf("back under its old name: %q", text)
	}
	if _, ok := m.OpenRun(connector.DuetID, "blog"); !ok {
		t.Error("no open run for blog")
	}
}

// A long roster is named in part: the first ten, then how many more.
func TestANewNameNamesAtMostTenOthers(t *testing.T) {
	h := newHarness(t, Limits{})
	roster := h.rosters[connector.OtherID].(*connector.Adapter)
	for _, k := range []string{"a01", "a02", "a03", "a04", "a05", "a06", "a07", "a08", "a09", "a10", "a11", "a12"} {
		roster.Saw(k)
	}
	s := h.clientAt("/mcp/other", "other-token")
	_, text := call(t, s, "semper_checkin", map[string]any{"agent": "zed"})
	if !strings.Contains(text, "also knows a01, a02, a03, a04, a05, a06, a07, a08, a09, a10 and 2 more on Another MCP agent") {
		t.Errorf("check-in said %q", text)
	}
}

// The text the person may still paste gives no fixed id: the same text
// works for every agent, and each names itself.
func TestTheOptionalTextNamesNoID(t *testing.T) {
	for _, p := range connector.OAuthPlatforms() {
		got := AgentInstructions(p)
		for _, want := range []string{"short name for yourself", "the same every run", "semper_checkin", "deadline", "`semper_answers` once more", "a chat id", "`job`", "`asked`", "`details`"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: the text lacks %q:\n%s", p.ID, want, got)
			}
		}
		if strings.Contains(got, "Semper id") || strings.Contains(got, "{{") || strings.Contains(got, "—") {
			t.Errorf("%s: the text names an id, a template field or an em dash:\n%s", p.ID, got)
		}
		if has := strings.Contains(got, "answers_waiting"); has != (p.Back == connector.BackEvents) {
			t.Errorf("%s: answers_waiting %v", p.ID, has)
		}
	}
}
