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

// claudeEvents records Claude Managed Agents events for agent_1, as the
// adapter does, each at its own time.
func (e *env) claudeEvents(t *testing.T, at time.Time, events ...map[string]any) {
	t.Helper()
	var entries []provider.RawEntry
	for i, ev := range events {
		when := at.Add(time.Duration(i) * time.Second)
		id, _ := ev["id"].(string)
		ev["processed_at"] = when.UTC().Format(time.RFC3339Nano)
		seq := when.UnixMilli()
		raw, _ := json.Marshal(map[string]any{"kind": "event", "id": "sesn_1:" + id, "seq": seq,
			"session": map[string]any{"id": "sesn_1"}, "event": ev})
		entries = append(entries, provider.RawEntry{Provider: "claude", BotID: "agent_1", EntryID: "sesn_1:" + id, Seq: &seq, JSON: raw})
	}
	*e.clock = at.Add(time.Minute)
	last := entries[len(entries)-1]
	if err := e.w.RecordPage(context.Background(), "claude", "agent_1", provider.Page{Entries: entries,
		Next: provider.Cursor{LastEntryID: last.EntryID, LastSeq: last.Seq}}); err != nil {
		t.Fatal(err)
	}
}

func text(typ, id, words string) map[string]any {
	return map[string]any{"type": typ, "id": id, "content": []any{map[string]any{"type": "text", "text": words}}}
}

// TestRunsCarryStepsUsageAndTheirStarter: GetRun and ListRuns say what a
// run used and what started it, and each message its tool steps
// (DECISIONS 215 to 217).
func TestRunsCarryStepsUsageAndTheirStarter(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	e := newEnv(t, now, nil)
	ctx := context.Background()
	routine := provider.Routine{ID: "depl_1", Name: "Daily brief", State: provider.RoutineActive,
		Runs: []provider.RoutineRun{{ID: "drun_1", At: now.Add(-time.Hour), State: provider.RunStarted, SessionID: "sesn_1"}}}
	if err := e.w.RecordRoster(ctx, "claude", []provider.Bot{{ID: "agent_1", Name: "builder", Routines: []provider.Routine{routine}}}); err != nil {
		t.Fatal(err)
	}
	e.claudeEvents(t, now.Add(-time.Hour),
		text("user.message", "sevt_1", "Write the daily brief."),
		map[string]any{"type": "agent.tool_use", "id": "sevt_2", "name": "web_search", "input": map[string]any{"query": "launch news"}, "evaluated_permission": "allow"},
		map[string]any{"type": "span.model_request_end", "id": "sevt_3", "model_usage": map[string]any{"input_tokens": 12000, "output_tokens": 400}},
		text("agent.message", "sevt_4", "Brief is ready."),
	)
	runs, err := e.client.ListRuns(ctx, connect.NewRequest(&semperv1.ListRunsRequest{BotKey: "claude:agent_1"}))
	if err != nil || len(runs.Msg.Runs) != 1 {
		t.Fatalf("runs = %v, %v", runs, err)
	}
	r := runs.Msg.Runs[0]
	if u := r.Usage; u == nil || u.InputTokens != 12000 || u.OutputTokens != 400 {
		t.Errorf("usage = %v", u)
	}
	if s := r.StartedBy; s == nil || s.Kind != "routine" || s.Name != "Daily brief" || s.Id != "depl_1" {
		t.Errorf("started by = %v", s)
	}
	got, err := e.client.GetRun(ctx, connect.NewRequest(&semperv1.GetRunRequest{RunId: r.Id}))
	if err != nil {
		t.Fatal(err)
	}
	var steps []*semperv1.ToolStep
	for _, m := range got.Msg.Messages {
		steps = append(steps, m.Steps...)
	}
	if len(steps) != 1 || steps[0].Tool != "web_search" || steps[0].Target != "launch news" || steps[0].CallId != "sevt_2" {
		t.Errorf("steps = %v", steps)
	}
	if len(got.Msg.Messages) != 3 {
		t.Errorf("messages = %d, want 3: a usage report is no message", len(got.Msg.Messages))
	}

	tokens, err := e.client.GetAgentTokens(ctx, connect.NewRequest(&semperv1.GetAgentTokensRequest{BotKey: "claude:agent_1"}))
	if err != nil || tokens.Msg.Runs_7Days != 1 || tokens.Msg.Last_7Days.GetInputTokens() != 12000 || tokens.Msg.Runs_30Days != 1 {
		t.Errorf("tokens = %v, %v", tokens, err)
	}
	none, err := e.client.GetAgentTokens(ctx, connect.NewRequest(&semperv1.GetAgentTokensRequest{BotKey: "testbot:nobody"}))
	if err != nil || none.Msg.Runs_30Days != 0 || none.Msg.Last_30Days.GetInputTokens() != 0 {
		t.Errorf("an agent with no counts = %v, %v", none, err)
	}
	if _, err := e.client.GetAgentTokens(ctx, connect.NewRequest(&semperv1.GetAgentTokensRequest{BotKey: "nokey"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a bad key = %v", err)
	}
}

// TestSearchThreadFindsWordsInOneAgentsThread: the hits are that agent's,
// newest first, with the matched words marked; it records nothing (DECISIONS 214).
func TestSearchThreadFindsWordsInOneAgentsThread(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	e := newEnv(t, now, nil)
	ctx := context.Background()
	if err := e.w.RecordRoster(ctx, "testbot", []provider.Bot{{ID: "blog", Name: "blog"}, {ID: "inbox", Name: "inbox"}}); err != nil {
		t.Fatal(err)
	}
	e.say(t, "blog", "b1", now.Add(-3*time.Hour), "Drafted the launch post.")
	e.say(t, "blog", "b2", now.Add(-time.Hour), "Published the launch post on the blog.")
	e.say(t, "inbox", "i1", now.Add(-time.Hour), "The launch mail is answered.")
	before := count(t, e, `SELECT COUNT(*) FROM inputs`)

	res, err := e.client.SearchThread(ctx, connect.NewRequest(&semperv1.SearchThreadRequest{BotKey: "testbot:blog", Query: "launch po"}))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, h := range res.Msg.Hits {
		var b strings.Builder
		for _, p := range h.Parts {
			if p.Match {
				b.WriteString("[" + p.Text + "]")
			} else {
				b.WriteString(p.Text)
			}
		}
		got = append(got, h.EntryId+": "+b.String())
		if h.RunId == "" || h.Role != semperv1.MessageRole_MESSAGE_ROLE_BOT || h.At == nil {
			t.Errorf("hit = %v", h)
		}
	}
	want := "b2: Published the [launch] [post] on the blog.|b1: Drafted the [launch] [post]."
	if strings.Join(got, "|") != want || res.Msg.More {
		t.Errorf("hits = %q, more %v, want %q", strings.Join(got, "|"), res.Msg.More, want)
	}
	if after := count(t, e, `SELECT COUNT(*) FROM inputs`); after != before {
		t.Errorf("inputs went from %d to %d: a search must record nothing", before, after)
	}

	for _, tc := range []struct {
		name string
		req  *semperv1.SearchThreadRequest
		code connect.Code
	}{
		{"no bot key", &semperv1.SearchThreadRequest{Query: "x"}, connect.CodeInvalidArgument},
		{"a limit too big", &semperv1.SearchThreadRequest{BotKey: "testbot:blog", Query: "x", Limit: 101}, connect.CodeInvalidArgument},
		{"a query too long", &semperv1.SearchThreadRequest{BotKey: "testbot:blog", Query: strings.Repeat("a", 1001)}, connect.CodeInvalidArgument},
	} {
		if _, err := e.client.SearchThread(ctx, connect.NewRequest(tc.req)); connect.CodeOf(err) != tc.code {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.code)
		}
	}
	if empty, err := e.client.SearchThread(ctx, connect.NewRequest(&semperv1.SearchThreadRequest{BotKey: "testbot:blog", Query: " ! "})); err != nil || len(empty.Msg.Hits) != 0 {
		t.Errorf("an empty query = %v, %v", empty, err)
	}
}
