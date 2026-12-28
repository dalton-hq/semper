package daemon

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/suggest"
)

// The demo has an agent on Claude Duet, OpenAI dots, Meta Muse and Rakazo
// (DECISIONS 304, 336). Each has a night behind it, all but the last one
// question in the Inbox, and an answer given in Semper comes back as work done
// with it, through Semper's own door.
func TestTheDemosAgentsOnEveryMakerWorkWithYourAnswer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opt := makersDemo(ctx, nil)
	ports := make(chan int, 1)
	opt.Listening = func(port int, _ string) { ports <- port }
	r := start(t, shortDir(t), func(o *Options) { o.Demo, o.Official = true, opt })
	client := apiClient(r, signIn(t, r))

	asks := map[string]*semperv1.Interrupt{}
	snap := waitFor(t, client, "a question from each maker's agent", func(s *semperv1.GetSnapshotResponse) bool {
		for _, in := range s.Interrupts {
			if in.Ask != nil {
				asks[in.BotKey] = in
			}
		}
		return asks["claude-duet:planner"] != nil && asks["openai-dots:travel"] != nil && asks["meta-muse:studio"] != nil
	})
	nights := 0
	for _, b := range snap.Bots {
		if strings.HasPrefix(b.BotKey, "claude-duet:") || strings.HasPrefix(b.BotKey, "openai-dots:") || strings.HasPrefix(b.BotKey, "meta-muse:") || strings.HasPrefix(b.BotKey, "rakazo:") {
			nights++
			runs, err := client.ListRuns(ctx, connect.NewRequest(&semperv1.ListRunsRequest{BotKey: b.BotKey}))
			if err != nil || len(runs.Msg.Runs) == 0 {
				t.Fatalf("%s's night: %v, %v", b.BotKey, runs, err)
			}
			for _, run := range runs.Msg.Runs {
				if run.OpenedAt.AsTime().After(time.Now().Add(-30 * time.Minute)) {
					t.Errorf("%s: the run %q is not from the night: %v", b.BotKey, run.Summary, run.OpenedAt.AsTime())
				}
			}
		}
	}

	if nights != 4 {
		t.Errorf("%d agents with a night behind them, want 4", nights)
	}
	if asks["rakazo:mailroom"] != nil {
		t.Error("mailroom asks for nothing: a bot that only reports is part of the story")
	}

	port := <-ports
	for _, a := range opt.Connector.demoAgents {
		go a.play(ctx, port, slog.Default(), time.Second)
	}
	want := map[string]struct{ value, report string }{
		"claude-duet:planner": {"Move the review", "Move the review: done."},
		"openai-dots:travel":  {"08:10, direct", "Holding the 08:10, direct until 18:00 today."},
		"meta-muse:studio":    {"The lake", "Cover: The lake."},
	}
	for key, w := range want {
		in := asks[key]
		if _, err := client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: in.Id, EntryHash: in.Ask.EntryHash,
			Action: semperv1.AskAction_ASK_ACTION_CHOOSE, Values: []string{w.value}, ClientRequestId: "answer-" + key})); err != nil {
			t.Fatalf("answer %s: %v", key, err)
		}
	}
	waitFor(t, client, "each agent's report on its answer", func(*semperv1.GetSnapshotResponse) bool {
		for key, w := range want {
			runs, err := client.ListRuns(ctx, connect.NewRequest(&semperv1.ListRunsRequest{BotKey: key}))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(runs.Msg.Runs, func(r *semperv1.Run) bool { return strings.Contains(r.Summary, w.report) }) {
				return false
			}
		}
		return true
	})
}

// A message to the demo's Rakazo bot waits in Semper, and mailroom does what
// it asks the next time it checks in (DECISIONS 336).
func TestTheDemosRakazoBotWorksOnYourMessage(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opt := makersDemo(ctx, nil)
	ports := make(chan int, 1)
	opt.Listening = func(port int, _ string) { ports <- port }
	r := start(t, shortDir(t), func(o *Options) { o.Demo, o.Official = true, opt })
	client := apiClient(r, signIn(t, r))
	waitFor(t, client, "mailroom", func(s *semperv1.GetSnapshotResponse) bool {
		return slices.ContainsFunc(s.Bots, func(b *semperv1.Bot) bool { return b.BotKey == "rakazo:mailroom" })
	})
	port := <-ports
	for _, a := range opt.Connector.demoAgents {
		go a.play(ctx, port, slog.Default(), time.Second)
	}
	if _, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "rakazo:mailroom", Text: "What is still open for Lisbon?", ClientRequestId: "open"})); err != nil {
		t.Fatal(err)
	}
	waitFor(t, client, "mailroom's report on it", func(*semperv1.GetSnapshotResponse) bool {
		runs, err := client.ListRuns(ctx, connect.NewRequest(&semperv1.ListRunsRequest{BotKey: "rakazo:mailroom"}))
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(runs.Msg.Runs, func(r *semperv1.Run) bool { return strings.Contains(r.Summary, "Two emails about Lisbon") })
	})
}

// Work goes from one maker's agent to another's (DECISIONS 307): planner on
// Claude Duet moves the review, then suggests a task for travel on OpenAI
// dots. Nothing reaches travel until the person sends it; then travel does it.
func TestTheDemosAgentsHandWorkToEachOther(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opt := makersDemo(ctx, nil)
	ports := make(chan int, 1)
	opt.Listening = func(port int, _ string) { ports <- port }
	r := start(t, shortDir(t), func(o *Options) { o.Demo, o.Official = true, opt })
	client := apiClient(r, signIn(t, r))
	var ask *semperv1.Interrupt
	waitFor(t, client, "planner's question", func(s *semperv1.GetSnapshotResponse) bool {
		for _, in := range s.Interrupts {
			if in.Ask != nil && in.BotKey == "claude-duet:planner" {
				ask = in
			}
		}
		return ask != nil
	})
	port := <-ports
	for _, a := range opt.Connector.demoAgents {
		go a.play(ctx, port, slog.Default(), time.Second)
	}
	if _, err := client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: ask.Id, EntryHash: ask.Ask.EntryHash,
		Action: semperv1.AskAction_ASK_ACTION_CHOOSE, Values: []string{"Move the review"}, ClientRequestId: "answer"})); err != nil {
		t.Fatal(err)
	}
	var task *semperv1.Suggestion
	waitFor(t, client, "planner's task for travel", func(s *semperv1.GetSnapshotResponse) bool {
		for _, x := range s.Suggestions {
			if x.ForAgent == "travel" {
				task = x
			}
		}
		return task != nil
	})
	if task.BotKey != "claude-duet:planner" || task.State != semperv1.SuggestionState_SUGGESTION_STATE_OPEN || task.RunId == "" {
		t.Fatalf("the task = %v, want planner's, open, in its run", task)
	}
	text := suggest.StartText(task.Title, task.Why) + "\n\nFrom planner in Claude Duet."
	if _, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "openai-dots:travel", Text: text, SuggestionId: task.Id, ClientRequestId: "hand",
		Handoffs: []*semperv1.Handoff{{BotKey: task.BotKey, RunId: task.RunId, EntryId: task.EntryId, Kind: semperv1.HandoffKind_HANDOFF_KIND_MESSAGE}}})); err != nil {
		t.Fatal(err)
	}
	var did *semperv1.GetRunResponse
	waitFor(t, client, "travel's report on the task", func(s *semperv1.GetSnapshotResponse) bool {
		for _, x := range s.Suggestions {
			if x.Id != task.Id || x.StartRunId == "" {
				continue
			}
			run, err := client.GetRun(ctx, connect.NewRequest(&semperv1.GetRunRequest{RunId: x.StartRunId}))
			if err != nil {
				t.Fatal(err)
			}
			did = run.Msg
			return run.Msg.Run.BotKey == "openai-dots:travel" && strings.Contains(run.Msg.Run.Summary, "Booked a quiet room")
		}
		return false
	})
	from, err := client.GetRun(ctx, connect.NewRequest(&semperv1.GetRunRequest{RunId: task.RunId}))
	if err != nil || len(from.Msg.HandedOff) != 1 || from.Msg.HandedOff[0].ToBotKey != "openai-dots:travel" {
		t.Errorf("planner's run = %v, %v, want it to say it was sent to travel", from.Msg.GetHandedOff(), err)
	}

	// Send back (DECISIONS 308): travel's run says whose words it worked from,
	// and its report goes to planner, which goes on with it.
	var whose []string
	for _, m := range did.Messages {
		for _, h := range m.Handoffs {
			whose = append(whose, h.BotKey)
		}
	}
	if len(whose) != 1 || whose[0] != task.BotKey {
		t.Fatalf("travel's run worked from %v, want planner's words", whose)
	}
	if _, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: task.BotKey, Text: did.Run.Summary + "\n\nFrom travel in OpenAI dots.", ClientRequestId: "back",
		Handoffs: []*semperv1.Handoff{{BotKey: did.Run.BotKey, RunId: did.Run.Id, Kind: semperv1.HandoffKind_HANDOFF_KIND_RUN}}})); err != nil {
		t.Fatal(err)
	}
	waitFor(t, client, "planner's report on what came back", func(s *semperv1.GetSnapshotResponse) bool {
		run, err := client.GetRun(ctx, connect.NewRequest(&semperv1.GetRunRequest{RunId: did.Run.Id}))
		if err != nil {
			t.Fatal(err)
		}
		if len(run.Msg.HandedOff) != 1 || run.Msg.HandedOff[0].ToRunId == "" {
			return false
		}
		next, err := client.GetRun(ctx, connect.NewRequest(&semperv1.GetRunRequest{RunId: run.Msg.HandedOff[0].ToRunId}))
		if err != nil {
			t.Fatal(err)
		}
		return next.Msg.Run.BotKey == task.BotKey && strings.Contains(next.Msg.Run.Summary, "The room is in Thursday's invite")
	})
}

// The demo's connections exist in the demo only. With the same options and no
// demo, nothing is connected and nothing is written: for a person, every
// connection waits for a click on Allow (DECISIONS 283).
func TestOnlyTheDemoConnectsItself(t *testing.T) {
	for _, demo := range []bool{true, false} {
		opt := makersDemo(context.Background(), nil)
		opt.Demo, opt.Listening = demo, nil
		opt.Store = NewMemOfficialStore(OfficialSettings{Port: freePort(t)}, "")
		r := start(t, shortDir(t), func(o *Options) { o.Demo, o.Official = demo, opt })
		client := apiClient(r, signIn(t, r))
		want := 0
		if demo {
			want = 1
		}
		for _, p := range []string{"claude-duet", "openai-dots", "meta-muse", "rakazo"} {
			st, err := client.GetConnectorSetup(context.Background(), connect.NewRequest(&semperv1.GetConnectorSetupRequest{Provider: p}))
			if err != nil {
				t.Fatal(err)
			}
			if got := len(st.Msg.Setup.Connections); got != want {
				t.Errorf("demo %v: %s has %d connections, want %d", demo, p, got, want)
			}
		}
	}
	a, b := newDemoAgents(), newDemoAgents()
	if a[0].token == b[0].token || a[0].token == a[1].token {
		t.Error("the demo's tokens are made new each time, one for each agent")
	}
	if got := demoPlatforms(a); len(got) != 4 || got[2] != mcpconn.MuseID || got[3] != mcpconn.RakazoID {
		t.Errorf("the demo's platforms = %v", got)
	}
}
