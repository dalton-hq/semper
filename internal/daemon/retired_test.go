package daemon

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/store"
)

// oldDatabase is the database of a Semper that still had the provider this
// version no longer has: an agent, a few entries in a shape nothing here
// knows, a send it never delivered, and an older normalizer's version. The
// rows are made up.
func oldDatabase(t *testing.T, path string) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(ctx, path, store.Options{NormalizeVersion: engine.NormalizerVersion})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	w := engine.NewWriter(engine.WriterOptions{Store: engine.NewSQLStore(db.Writer())})
	wctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.Run(wctx); close(done) }()
	defer func() { cancel(); <-done }()

	now := time.Now().Add(-48 * time.Hour).UnixMilli()
	var page provider.Page
	for i, body := range []string{
		`{"id":"e%d","when":%d,"role":"user","text":"Write the post"}`,
		`{"id":"e%d","when":%d,"body":{"content":"The draft is ready."}}`,
		`{"id":"e%d","when":%d,"body":{"card":{"title":"Publish it?","state":"pending","choices":[{"text":"Yes"}]}}}`,
	} {
		seq := int64(i + 1)
		page.Entries = append(page.Entries, provider.RawEntry{Provider: engine.RetiredGrokBot, BotID: "b1", EntryID: fmt.Sprintf("e%d", seq), Seq: &seq,
			JSON: fmt.Appendf(nil, body, seq, now+seq*60_000)})
	}
	for _, err := range []error{
		w.RecordRoster(ctx, engine.RetiredGrokBot, []provider.Bot{{ID: "b1", Name: "blog", Raw: []byte(`{}`)}}),
		w.RecordHealth(ctx, engine.RetiredGrokBot, "ok", ""),
		w.RecordPage(ctx, engine.RetiredGrokBot, "b1", page),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.RecordSend(ctx, engine.RetiredGrokBot, "b1", engine.CommandInput{Kind: "send", Nonce: "old-send", Text: "One more thing"}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetMeta(ctx, db.Writer(), store.MetaNormalizeVersion, "1"); err != nil {
		t.Fatal(err)
	}
}

// TestAnOldDatabaseOpensWithItsHistoryAndNothingRuns: a database that holds
// a provider this Semper no longer has opens and is rebuilt. Its agent and
// its messages are there as plain history: nothing waits for the person,
// nothing reads the provider or sends to it, and a message to it is refused
// with what to do.
func TestAnOldDatabaseOpensWithItsHistoryAndNothingRuns(t *testing.T) {
	dir := shortDir(t)
	oldDatabase(t, filepath.Join(dir, "semper.db"))
	r := start(t, dir, nil)
	client := apiClient(r, signIn(t, r))
	ctx := context.Background()
	const old = "grokbot:b1"
	snap := waitFor(t, client, "the old agent beside Claude's", func(s *semperv1.GetSnapshotResponse) bool {
		return hasBot(s, old) && hasBot(s, supportBot) && providerOK(s, "claude")
	})
	for _, in := range snap.Interrupts {
		if in.BotKey == old {
			t.Errorf("%q waits, and nothing can answer it", in.Title)
		}
	}
	for _, p := range snap.Providers {
		if p.Provider == "grokbot" && (p.CredentialSource != "" || len(p.Verbs) != 0) {
			t.Errorf("the provider runs: %+v", p)
		}
	}
	runs, err := client.ListRuns(ctx, connect.NewRequest(&semperv1.ListRunsRequest{BotKey: old}))
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, run := range runs.Msg.Runs {
		got, err := client.GetRun(ctx, connect.NewRequest(&semperv1.GetRunRequest{RunId: run.Id}))
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range got.Msg.Messages {
			said = append(said, m.Text)
		}
	}
	if got := strings.Join(said, " | "); got != "Write the post | The draft is ready. | Publish it?" {
		t.Errorf("history = %q", got)
	}

	for name, call := range map[string]func() error{
		"a message": func() error {
			_, err := client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: old, Text: "hello", ClientRequestId: "o1"}))
			return err
		},
		"a stop": func() error {
			_, err := client.StopRun(ctx, connect.NewRequest(&semperv1.StopRunRequest{BotKey: old, ClientRequestId: "o2"}))
			return err
		},
		"connecting it": func() error {
			_, err := client.ConnectProvider(ctx, connect.NewRequest(&semperv1.ConnectProviderRequest{Provider: "grokbot"}))
			return err
		},
	} {
		if err := call(); err == nil {
			t.Errorf("%s was taken", name)
		} else if name == "a message" && !strings.Contains(err.Error(), "Set up official mode in Settings, Connections.") {
			t.Errorf("%s: %v, want what to do", name, err)
		}
	}

	// The send an older Semper never delivered stays where it is.
	time.Sleep(300 * time.Millisecond)
	if row := outboxRow(t, r.db, "old-send"); !strings.HasPrefix(row, "state queued") {
		t.Errorf("the old send = %s, want it untouched", row)
	}
}
