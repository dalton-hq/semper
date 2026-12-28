package askmodel

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

func newToolbox(t *testing.T) *toolbox {
	t.Helper()
	return &toolbox{read: readerOf(fixtureDB(t)), now: now, loc: jerusalem, lastVisit: now.Add(-6 * 3600e9), refs: newRefs()}
}

func run(t *testing.T, tb *toolbox, name, input string) (map[string]any, bool) {
	t.Helper()
	res := tb.call(context.Background(), Call{ID: "c", Name: name, Input: json.RawMessage(input)})
	var out map[string]any
	if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
		t.Fatalf("%s(%s): %v in %s", name, input, err, res.Content)
	}
	return out, res.IsError
}

func list(m map[string]any, key string) []map[string]any {
	raw, _ := m[key].([]any)
	out := make([]map[string]any, len(raw))
	for i, r := range raw {
		out[i], _ = r.(map[string]any)
	}
	return out
}

func TestToolsReadTheStore(t *testing.T) {
	for _, tc := range []struct {
		name, tool, input string
		check             func(t *testing.T, out map[string]any)
	}{
		{"agents with what they are for", "list_agents", `{}`, func(t *testing.T, out map[string]any) {
			agents := list(out, "agents")
			if len(agents) != 3 || agents[0]["name"] != "blog" || agents[0]["ref"] != "agent1" ||
				agents[0]["description"] != "Drafts posts and opens pull requests on the site." || agents[1]["state"] != "working now" {
				t.Errorf("agents = %v", agents)
			}
			if chats := list(out, "group_chats"); len(chats) != 1 || chats[0]["name"] != "Launch room" {
				t.Errorf("group chats = %v", chats)
			}
			if saved := list(out, "saved_groups"); len(saved) != 1 || saved[0]["name"] != "Launch team" {
				t.Errorf("saved groups = %v", saved)
			}
		}},
		{"search finds stemmed words, runs and messages", "search", `{"words": "launching semper"}`, func(t *testing.T, out map[string]any) {
			res := list(out, "results")
			if out["matched"] != "every word" || len(res) != 2 || res[0]["kind"] != "run report" || res[0]["ref"] != "run1" {
				t.Errorf("search = %v", out)
			}
			for _, r := range res[1:] {
				if r["kind"] != "message" || r["run"] != "run1" {
					t.Errorf("a message hit = %v", r)
				}
			}
		}},
		{"search falls back to any word", "search", `{"words": "pricing launch", "since": "30d"}`, func(t *testing.T, out map[string]any) {
			if out["matched"] != "any word" || len(list(out, "results")) == 0 {
				t.Errorf("search = %v", out)
			}
		}},
		{"search keeps to its window", "search", `{"words": "pricing"}`, func(t *testing.T, out map[string]any) {
			if len(list(out, "results")) != 0 || out["note"] == nil {
				t.Errorf("a 20-day-old message in the default 7 days: %v", out)
			}
		}},
		{"search by one agent", "search", `{"words": "launch", "agent": "triage"}`, func(t *testing.T, out map[string]any) {
			for _, r := range list(out, "results") {
				if r["agent"] != "triage" {
					t.Errorf("another agent's hit: %v", r)
				}
			}
		}},
		{"runs in a window, newest first", "list_runs", `{"since": "2026-11-16T06:00", "until": "2026-11-16T10:00"}`, func(t *testing.T, out map[string]any) {
			runs := list(out, "runs")
			if out["total"] != 3.0 || len(runs) != 3 || runs[0]["agent"] != "triage" || runs[0]["state"] != "working now" {
				t.Errorf("runs = %v", out)
			}
		}},
		{"runs by state", "list_runs", `{"state": "waiting"}`, func(t *testing.T, out map[string]any) {
			if runs := list(out, "runs"); len(runs) != 1 || runs[0]["agent"] != "standup" {
				t.Errorf("waiting = %v", runs)
			}
		}},
		{"no runs", "list_runs", `{"since": "2026-01-01", "until": "2026-01-02"}`, func(t *testing.T, out map[string]any) {
			if runs := list(out, "runs"); len(runs) != 0 || out["total"] != 0.0 {
				t.Errorf("runs = %v", out)
			}
		}},
		{"open asks", "list_open_asks", `{}`, func(t *testing.T, out map[string]any) {
			asks := list(out, "open")
			if len(asks) != 1 || asks[0]["ref"] != "ask1" || asks[0]["agent"] != "standup" || asks[0]["run"] == nil {
				t.Errorf("asks = %v", asks)
			}
		}},
		{"deadlines", "list_deadlines", `{"since": "1d"}`, func(t *testing.T, out map[string]any) {
			ds := list(out, "deadlines")
			if len(ds) != 1 || ds[0]["name"] != "Daily post" || ds[0]["next_due"] == nil || len(list(ds[0], "came_due")) != 1 ||
				list(ds[0], "came_due")[0]["state"] != "on time" {
				t.Errorf("deadlines = %v", ds)
			}
		}},
		{"outputs", "list_outputs", `{"words": "github"}`, func(t *testing.T, out map[string]any) {
			outs := list(out, "outputs")
			if len(outs) != 1 || outs[0]["url"] != "https://github.com/dalton-hq/site/pull/42" || outs[0]["ref"] != "out1" {
				t.Errorf("outputs = %v", out)
			}
		}},
		{"the time", "current_time", `{}`, func(t *testing.T, out map[string]any) {
			if out["now"] != "2026-11-16T10:00:00+02:00" || out["time_zone"] != "Asia/Jerusalem" || out["weekday"] != "Monday" {
				t.Errorf("time = %v", out)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, isErr := run(t, newToolbox(t), tc.tool, tc.input)
			if isErr {
				t.Fatalf("error: %v", out)
			}
			tc.check(t, out)
		})
	}
}

func TestToolsRefuseInWordsTheModelCanRead(t *testing.T) {
	tb := newToolbox(t)
	for _, tc := range []struct{ tool, input, want string }{
		{"send_message", `{"agent": "triage", "text": "hi"}`, "there is no tool named"},
		{"approve", `{}`, "there is no tool named"},
		{"search", `{"words": "!!"}`, "at least one word"},
		{"search", `{"words": "x", "agent": "nobody"}`, `no agent called "nobody"`},
		{"list_runs", `{"since": "last tuesday"}`, "cannot read the time"},
		{"list_runs", `{"since": "1d", "until": "3d"}`, "ends before it starts"},
		{"get_run", `{"run": "run9"}`, "came up in this question"},
		{"get_run", `{"run": "r-launch"}`, "came up in this question"},
	} {
		out, isErr := run(t, tb, tc.tool, tc.input)
		if !isErr || !strings.Contains(out["error"].(string), tc.want) {
			t.Errorf("%s(%s) = %v, want an error with %q", tc.tool, tc.input, out, tc.want)
		}
	}
	res := tb.call(context.Background(), Call{ID: "c", Name: "search", Input: json.RawMessage(`{"words": "laun`), Bad: true})
	if !res.IsError || !strings.Contains(res.Content, "INVALID_JSON") {
		t.Errorf("bad input = %v", res)
	}
}

func TestGetRunReadsARunTheQuestionFound(t *testing.T) {
	tb := newToolbox(t)
	if _, isErr := run(t, tb, "list_runs", `{"agent": "agent1"}`); !isErr {
		t.Fatal("agent1 is not a ref before list_agents")
	}
	run(t, tb, "list_agents", `{}`)
	runs, _ := run(t, tb, "list_runs", `{"agent": "agent1"}`)
	ref := list(runs, "runs")[0]["ref"].(string)
	out, isErr := run(t, tb, "get_run", `{"run": "`+ref+`"}`)
	if isErr {
		t.Fatal(out)
	}
	msgs := list(out, "messages")
	if out["agent"] != "blog" || len(msgs) != 2 || msgs[0]["from"] != "the person" || !strings.HasPrefix(msgs[0]["ref"].(string), "msg") {
		t.Errorf("run = %v", out)
	}
	if rep, _ := out["report"].(map[string]any); rep["summary"] != "Drafted the launch post for Semper and opened a pull request." {
		t.Errorf("report = %v", out["report"])
	}
	if outs := list(out, "outputs"); len(outs) != 1 || outs[0]["made"] != true {
		t.Errorf("outputs = %v", out["outputs"])
	}
	// The ref keeps meaning the same run, and stands for its row.
	row, ok := tb.refs.row(ref)
	if !ok || row.RunID != "r-launch" || row.BotKey != "hermes:b1" || row.Text != "Drafted the launch post for Semper and opened a pull request." {
		t.Errorf("row = %+v", row)
	}
}

func TestFitCutsLongListsAndSaysSo(t *testing.T) {
	var items []map[string]any
	for range 400 {
		items = append(items, map[string]any{"text": strings.Repeat("x", 100)})
	}
	out := fit(map[string]any{"runs": items})
	if len(out) > maxResultBytes || !strings.Contains(out, `"left_out"`) {
		t.Errorf("len %d: %.200s", len(out), out)
	}
}

// TestOpenAsksSayWhenADeadlineIsOnlyAGuess: a deadline that is not the
// provider's own only sorts its item, so the model hears it may expire, never
// that it must be answered by then; Hermes Agent's own deadline stays firm
// (DECISIONS 273).
func TestOpenAsksSayWhenADeadlineIsOnlyAGuess(t *testing.T) {
	db := fixtureDB(t)
	at := now.Add(-time.Hour)
	for _, q := range []string{
		`INSERT INTO interrupts (id, kind, state, provider, bot_id, title, created_at, deadline_at, approval_kind) VALUES ('int2', 'approval', 'open', 'hermes', 'b1', 'Run the migration?', ?, ?, 'an-unknown-kind')`,
		`INSERT INTO interrupts (id, kind, state, provider, bot_id, title, created_at, deadline_at, approval_kind) VALUES ('int3', 'approval', 'open', 'hermes', 'b2', 'Delete the branch?', ?, ?, 'permission')`,
	} {
		due := at.Add(30 * time.Minute)
		if strings.Contains(q, "int3") {
			due = at.Add(300 * time.Second)
		}
		if _, err := db.Writer().ExecContext(context.Background(), q, at.UnixMilli(), due.UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	tb := &toolbox{read: readerOf(db), now: now, loc: jerusalem, lastVisit: now.Add(-6 * time.Hour), refs: newRefs()}
	out, isErr := run(t, tb, "list_open_asks", `{}`)
	if isErr {
		t.Fatalf("list_open_asks: %v", out)
	}
	byText := map[string]map[string]any{}
	for _, a := range list(out, "open") {
		text, _ := a["text"].(string)
		byText[strings.TrimPrefix(text, "Waits for you: ")] = a
	}
	guess, firm := byText["Run the migration?"], byText["Delete the branch?"]
	if guess == nil || firm == nil {
		t.Fatalf("asks = %v", list(out, "open"))
	}
	if guess["answer_by"] != nil || guess["may_expire_at"] == nil {
		t.Errorf("a guessed deadline = %v, want may_expire_at and no answer_by", guess)
	}
	if firm["answer_by"] == nil || firm["may_expire_at"] != nil {
		t.Errorf("a provider's own deadline = %v, want answer_by", firm)
	}
}

// A question the person answered is not one that waits: the model sees what
// they said (DECISIONS 365).
func TestAnAnsweredQuestionSaysWhatThePersonSaid(t *testing.T) {
	db := fixtureDB(t)
	ask := func(entry, text, card string) {
		if _, err := db.Writer().Exec(`INSERT INTO messages (provider, bot_id, entry_id, run_id, role, text, at, at_source, input_seq, approval)
			VALUES ('grokbot', 'b1', ?, 'r-launch', 'bot', ?, ?, 'entry', 1, ?)`, entry, text, now.Add(-160*time.Minute).UnixMilli(), card); err != nil {
			t.Fatal(err)
		}
	}
	ask("q1", "Which zebra goes first?", `{"kind":"choice","open":false,"status":"answered","title":"Which zebra goes first?","answer":"The striped one"}`)
	ask("q2", "Which zebra goes second?", `{"kind":"choice","open":true,"title":"Which zebra goes second?"}`)
	ask("q3", "Which zebra goes third?", `{"kind":"choice","open":false,"status":"expired","title":"Which zebra goes third?"}`)
	ask("q4", "Send the zebra?", `{"kind":"tool","open":false,"title":"Send the zebra?"}`)
	ask("q5", "Which zebras stay?", `{"kind":"choice","open":false,"status":"answered","steps":[{"prompt":"Old","answer":["A","B"]},{"prompt":"New","answer":["C"]}]}`)
	tb := &toolbox{read: readerOf(db), now: now, loc: jerusalem, refs: newRefs()}
	out, isErr := run(t, tb, "search", `{"words": "zebra"}`)
	if isErr {
		t.Fatal(out)
	}
	got := map[string]map[string]any{}
	for _, it := range list(out, "results") {
		got[it["text"].(string)] = it
	}
	for text, want := range map[string][2]string{
		"Which zebra goes first?":  {"answered", "The striped one"},
		"Which zebra goes second?": {"waits for the person", ""},
		"Which zebra goes third?":  {"expired", ""},
		"Send the zebra?":          {"answered", ""},
		"Which zebras stay?":       {"answered", "A, B, C"},
	} {
		it := got[text]
		ans, _ := it["the_person_answered"].(string)
		if it["asked"] != want[0] || ans != want[1] {
			t.Errorf("%s = %v", text, it)
		}
	}
}

// Times carry their weekday, which models otherwise make up, and what the
// model copies from one goes back in as it is (DECISIONS 365).
func TestTimesSayTheirDay(t *testing.T) {
	tb := newToolbox(t)
	at := time.Date(2026, 12, 27, 21, 55, 0, 0, time.UTC)
	said := tb.when(at)
	if said != "Sunday 27 December 2026, 23:55" {
		t.Errorf("when = %q", said)
	}
	for s, want := range map[string]time.Time{said: at, "27 December 2026, 23:55": at, "Sunday 27 December 2026": time.Date(2026, 12, 27, 0, 0, 0, 0, jerusalem),
		"27 December 2026": time.Date(2026, 12, 27, 0, 0, 0, 0, jerusalem), "today": time.Date(2026, 11, 16, 0, 0, 0, 0, jerusalem),
		"Yesterday": time.Date(2026, 11, 15, 0, 0, 0, 0, jerusalem), "now": now} {
		if got, err := tb.instant(s); err != nil || !got.Equal(want) {
			t.Errorf("%q = %v, %v; want %v", s, got, err, want)
		}
	}
}

// The model hears a tool by the name the person knows it by.
func TestToolsAreNamedAsThePersonKnowsThem(t *testing.T) {
	for id, want := range map[provider.ID]string{"grokbot": "Grok Bot", "hermes": "Hermes Agent", "claude-duet": "Claude Duet", "meta-muse": "Meta Muse", "rakazo": "Rakazo",
		"semper": "Semper (a bot made here)", "local": "the person's own bot, on this computer", "mcp-agent": "the person's own MCP agent", "new-one": "new-one"} {
		if got := toolName(id); got != want {
			t.Errorf("%s = %q, want %q", id, got, want)
		}
	}
}
