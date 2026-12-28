package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/engine/enginetest"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/store"
)

type fakePoller struct {
	mu      sync.Mutex
	viewing [][]string
	retries int
	intents int
}

func (f *fakePoller) Intent(time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.intents++
}

func (f *fakePoller) SetViewing(ids []string, _ time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.viewing = append(f.viewing, ids)
}

func (f *fakePoller) LastPoll() time.Time { return time.Date(2026, 11, 13, 8, 59, 0, 0, time.UTC) }

func (f *fakePoller) Retry(time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retries++
}

type env struct {
	db     *store.DB
	w      *engine.Writer
	clock  *time.Time // the writer's clock
	hub    *Hub
	poller *fakePoller
	client semperv1connect.SemperServiceClient
	now    time.Time // the service's clock
	svc    *Service  // for what the daemon does directly: AddProvider, RemoveProvider
}

// newEnv runs the writer, the hub and the service on a fresh SQLite file.
// The service's clock is fixed at now.
func newEnv(t *testing.T, now time.Time, set func(*ServiceOptions)) *env {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "semper.db"), store.Options{NormalizeVersion: engine.NormalizerVersion})
	if err != nil {
		t.Fatal(err)
	}
	hub := NewHub(HubOptions{Backlog: func(ctx context.Context, after, upTo int64) ([]engine.Event, error) {
		return engine.EventsBetween(ctx, db.Reader(), after, upTo)
	}})
	clock := new(time.Time)
	w := engine.NewWriter(engine.WriterOptions{Store: engine.NewSQLStore(db.Writer()), Now: func() time.Time { return *clock },
		Publish: hub.Publish, OnReset: hub.Reset})
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()

	fp := &fakePoller{}
	o := ServiceOptions{
		Reader: db.Reader(), Hub: hub, Pollers: map[provider.ID]Poller{"testbot": fp},
		Providers: []ProviderInfo{{ID: "testbot", CredentialSource: "mock"}},
		Now:       func() time.Time { return now }, Heartbeat: time.Hour,
	}
	if set != nil {
		set(&o)
	}
	svc := NewService(o)
	mux := http.NewServeMux()
	mux.Handle(semperv1connect.NewSemperServiceHandler(svc))
	srv := httptest.NewServer(mux)
	t.Cleanup(func() { srv.Close(); cancel(); <-done; db.Close() })
	return &env{db: db, w: w, clock: clock, hub: hub, poller: fp, now: now, svc: svc,
		client: semperv1connect.NewSemperServiceClient(srv.Client(), srv.URL)}
}

// fixtureEnv is newEnv with the fixture stream recorded; the service's clock
// is an hour after the last entry.
func fixtureEnv(t *testing.T, set func(*ServiceOptions)) *env {
	t.Helper()
	_, entries := enginetest.Load(t)
	e := newEnv(t, entries[len(entries)-1].At.Add(time.Hour), set)
	enginetest.Feed(t, e.w, e.clock)
	return e
}

func count(t *testing.T, e *env, query string, args ...any) int {
	t.Helper()
	var n int
	if err := e.db.Reader().QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// recentAndLast counts the closed runs active since a time, and each listed
// agent's last one however old.
const recentAndLast = `SELECT COUNT(*) FROM runs r WHERE closed_at IS NOT NULL AND (last_activity_at >= ? OR id = (
	SELECT l.id FROM runs l JOIN bots b ON b.provider = l.provider AND b.bot_id = l.bot_id AND b.gone = 0
	WHERE l.provider = r.provider AND l.bot_id = r.bot_id AND l.closed_at IS NOT NULL ORDER BY l.opened_at DESC, l.id DESC LIMIT 1))`

// TestAnAgentWithNoEndedRunHasNoShare: 0 would read "Reports back 0% of its
// runs" for an agent whose first run still works.
func TestAnAgentWithNoEndedRunHasNoShare(t *testing.T) {
	e := fixtureEnv(t, nil)
	var fresh string
	if err := e.db.Writer().QueryRow(`UPDATE runs SET closed_at = NULL WHERE bot_id = (SELECT bot_id FROM runs WHERE closed_at IS NOT NULL LIMIT 1) RETURNING provider || ':' || bot_id`).Scan(&fresh); err != nil {
		t.Fatal(err)
	}
	res, err := e.client.GetSnapshot(context.Background(), connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	known := 0
	for _, b := range res.Msg.Bots {
		if b.BotKey == fresh && b.ReceiptCompliance != -1 {
			t.Errorf("%s: share %v with no ended run, want -1", b.Name, b.ReceiptCompliance)
		}
		if b.ReceiptCompliance >= 0 {
			known++
		}
	}
	if known == 0 {
		t.Error("no agent has a share: the fixture says nothing")
	}
}

// An agent that ran a month ago did run: the app has its last run, and what
// it made, whatever `since` says. One run each, never its whole history.
func TestAQuietAgentStillHasItsLastRun(t *testing.T) {
	_, entries := enginetest.Load(t)
	e := newEnv(t, entries[len(entries)-1].At.Add(30*24*time.Hour), nil)
	enginetest.Feed(t, e.w, e.clock)
	if _, err := e.db.Writer().Exec(`INSERT INTO artifacts (id, run_id, kind, url, title, at, context, source)
		SELECT 'made', id, 'doc', 'https://example.com/plan', 'Plan', opened_at, '', 'receipt' FROM runs WHERE id = (
		SELECT id FROM runs WHERE closed_at IS NOT NULL ORDER BY opened_at DESC LIMIT 1)`); err != nil {
		t.Fatal(err)
	}
	res, err := e.client.GetSnapshot(context.Background(), connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*semperv1.Run{}
	for _, r := range res.Msg.RecentRuns {
		if got[r.BotKey] != nil {
			t.Errorf("%s has two old runs", r.BotKey)
		}
		got[r.BotKey] = r
	}
	made := 0
	for _, b := range res.Msg.Bots {
		runs, err := e.client.ListRuns(context.Background(), connect.NewRequest(&semperv1.ListRunsRequest{BotKey: b.BotKey}))
		if err != nil {
			t.Fatal(err)
		}
		var want *semperv1.Run
		for _, r := range runs.Msg.Runs {
			if r.ClosedAt != nil {
				want = r
				break
			}
		}
		if b.Gone || want == nil {
			continue
		}
		if g := got[b.BotKey]; g == nil || g.Id != want.Id || g.Summary != want.Summary || len(g.Artifacts) != len(want.Artifacts) {
			t.Errorf("%s: its last run is %v, want %v", b.Name, g, want)
		}
		made += len(want.Artifacts)
	}
	if len(got) < 2 || made == 0 {
		t.Errorf("the fixture says nothing: %d agents, %d artifacts", len(got), made)
	}
}

func TestSnapshotHasEveryProjectionAtOneSeq(t *testing.T) {
	e := fixtureEnv(t, nil)
	ctx := context.Background()
	since := e.now.Add(-7 * 24 * time.Hour)
	res, err := e.client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{Since: timestamppb.New(since)}))
	if err != nil {
		t.Fatal(err)
	}
	s := res.Msg
	if want := count(t, e, `SELECT MAX(seq) FROM events`); s.Seq != uint64(want) {
		t.Errorf("seq = %d, want %d", s.Seq, want)
	}
	if want := count(t, e, `SELECT COUNT(*) FROM bots`); len(s.Bots) != want || want == 0 {
		t.Errorf("bots = %d, want %d", len(s.Bots), want)
	}
	if want := count(t, e, `SELECT COUNT(*) FROM interrupts WHERE state IN ('open', 'snoozed', 'resolving')`); len(s.Interrupts) != want {
		t.Errorf("interrupts = %d, want %d", len(s.Interrupts), want)
	}
	if want := count(t, e, `SELECT COUNT(*) FROM runs WHERE closed_at IS NULL`); len(s.OpenRuns) != want {
		t.Errorf("open runs = %d, want %d", len(s.OpenRuns), want)
	}
	want := count(t, e, recentAndLast, since.UnixMilli())
	if len(s.RecentRuns) != want || want == 0 {
		t.Errorf("recent runs = %d, want %d", len(s.RecentRuns), want)
	}
	for i := 1; i < len(s.RecentRuns); i++ {
		if s.RecentRuns[i].ClosedAt.AsTime().After(s.RecentRuns[i-1].ClosedAt.AsTime()) {
			t.Fatal("recent runs are not newest first")
		}
	}
	if !s.ServerTime.AsTime().Equal(e.now) {
		t.Errorf("server time = %v, want %v", s.ServerTime.AsTime(), e.now)
	}
	if len(s.Providers) != 1 || s.Providers[0].Provider != "testbot" || s.Providers[0].CredentialSource != "mock" {
		t.Errorf("providers = %v", s.Providers)
	}
	if len(s.Duties) != 0 {
		t.Errorf("duties = %d before M2", len(s.Duties))
	}

	// Every bot counts its open interrupts.
	open := map[string]int32{}
	for _, in := range s.Interrupts {
		if in.State != semperv1.InterruptState_INTERRUPT_STATE_SNOOZED && in.BotKey != "" {
			open[in.BotKey]++
		}
	}
	for _, b := range s.Bots {
		if b.OpenInterrupts != open[b.BotKey] {
			t.Errorf("bot %s open interrupts = %d, want %d", b.BotKey, b.OpenInterrupts, open[b.BotKey])
		}
		if b.Health == semperv1.BotHealth_BOT_HEALTH_UNSPECIFIED {
			t.Errorf("bot %s has no health", b.BotKey)
		}
	}
}

func TestSnapshotSinceDefaultsTo12HoursAndIsClampedTo7Days(t *testing.T) {
	e := fixtureEnv(t, nil)
	ctx := context.Background()
	recent := func(since *timestamppb.Timestamp) int {
		res, err := e.client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{Since: since}))
		if err != nil {
			t.Fatal(err)
		}
		return len(res.Msg.RecentRuns)
	}
	closedAfter := func(d time.Duration) int {
		return count(t, e, recentAndLast, e.now.Add(-d).UnixMilli())
	}
	if got, want := recent(nil), closedAfter(12*time.Hour); got != want {
		t.Errorf("unset since: %d runs, want %d (12 h)", got, want)
	}
	if got, want := recent(timestamppb.New(e.now.Add(-30*24*time.Hour))), closedAfter(7*24*time.Hour); got != want {
		t.Errorf("since 30 days ago: %d runs, want %d (7 days)", got, want)
	}
	if got, want := recent(timestamppb.New(e.now.Add(time.Hour))), closedAfter(-time.Hour); got != want {
		t.Errorf("since in the future: %d runs, want %d (each agent's last)", got, want)
	}
}

func TestListRunsPagesNewestFirstWithoutGapsOrRepeats(t *testing.T) {
	e := fixtureEnv(t, nil)
	ctx := context.Background()
	var botKey string
	var total int
	if err := e.db.Reader().QueryRow(`SELECT provider || ':' || bot_id, COUNT(*) n FROM runs GROUP BY 1 ORDER BY n DESC LIMIT 1`).Scan(&botKey, &total); err != nil {
		t.Fatal(err)
	}
	if total < 3 {
		t.Fatalf("the busiest fixture bot has %d runs, want 3 or more", total)
	}
	seen := map[string]bool{}
	var last time.Time
	before := ""
	for pages := 0; ; pages++ {
		if pages > total {
			t.Fatal("paging does not end")
		}
		res, err := e.client.ListRuns(ctx, connect.NewRequest(&semperv1.ListRunsRequest{BotKey: botKey, BeforeRunId: before, Limit: 2}))
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range res.Msg.Runs {
			if seen[r.Id] {
				t.Fatalf("run %s twice", r.Id)
			}
			seen[r.Id] = true
			if at := r.OpenedAt.AsTime(); !last.IsZero() && at.After(last) {
				t.Fatal("runs are not newest first")
			}
			last = r.OpenedAt.AsTime()
		}
		if before = res.Msg.NextBeforeRunId; before == "" {
			break
		}
	}
	if len(seen) != total {
		t.Errorf("paged %d runs, want %d", len(seen), total)
	}
}

func TestListRunsLimits(t *testing.T) {
	e := fixtureEnv(t, nil)
	ctx := context.Background()
	var botID string
	if err := e.db.Reader().QueryRow(`SELECT bot_id FROM runs LIMIT 1`).Scan(&botID); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		req  *semperv1.ListRunsRequest
		code connect.Code
	}{
		{"bad bot key", &semperv1.ListRunsRequest{BotKey: "no-colon"}, connect.CodeInvalidArgument},
		{"unknown cursor", &semperv1.ListRunsRequest{BotKey: "testbot:" + botID, BeforeRunId: "run_nope"}, connect.CodeNotFound},
		{"too many", &semperv1.ListRunsRequest{BotKey: "testbot:" + botID, Limit: 101}, connect.CodeInvalidArgument},
		{"negative", &semperv1.ListRunsRequest{BotKey: "testbot:" + botID, Limit: -1}, connect.CodeInvalidArgument},
	}
	for _, tt := range tests {
		_, err := e.client.ListRuns(ctx, connect.NewRequest(tt.req))
		if connect.CodeOf(err) != tt.code {
			t.Errorf("%s: %v, want %v", tt.name, err, tt.code)
		}
	}
	res, err := e.client.ListRuns(ctx, connect.NewRequest(&semperv1.ListRunsRequest{BotKey: "testbot:unknown-bot"}))
	if err != nil || len(res.Msg.Runs) != 0 {
		t.Errorf("unknown bot: %v, %d runs; want none and no error", err, len(res.Msg.Runs))
	}
}

func TestGetRunHasItsMessagesOldestFirst(t *testing.T) {
	e := fixtureEnv(t, nil)
	ctx := context.Background()
	var runID string
	var n int
	if err := e.db.Reader().QueryRow(`SELECT run_id, COUNT(*) c FROM messages WHERE run_id IS NOT NULL GROUP BY run_id ORDER BY c DESC LIMIT 1`).Scan(&runID, &n); err != nil {
		t.Fatal(err)
	}
	res, err := e.client.GetRun(ctx, connect.NewRequest(&semperv1.GetRunRequest{RunId: runID}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Msg.Run.GetId() != runID || len(res.Msg.Messages) != n {
		t.Fatalf("run %q with %d messages, want %q with %d", res.Msg.Run.GetId(), len(res.Msg.Messages), runID, n)
	}
	for i, m := range res.Msg.Messages {
		if m.RunId != runID || m.Role == semperv1.MessageRole_MESSAGE_ROLE_UNSPECIFIED {
			t.Errorf("message %d: run %q role %v", i, m.RunId, m.Role)
		}
		if i > 0 && m.At.AsTime().Before(res.Msg.Messages[i-1].At.AsTime()) {
			t.Error("messages are not oldest first")
		}
	}
	if _, err := e.client.GetRun(ctx, connect.NewRequest(&semperv1.GetRunRequest{RunId: "run_nope"})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("unknown run: %v, want not found", err)
	}
}

func TestViewingAndRetryReachThePoller(t *testing.T) {
	e := newEnv(t, time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), nil)
	ctx := context.Background()
	_, err := e.client.SetViewing(ctx, connect.NewRequest(&semperv1.SetViewingRequest{BotKeys: []string{"testbot:a", "testbot:b", "other:c", "bad"}}))
	if err != nil {
		t.Fatal(err)
	}
	e.poller.mu.Lock()
	viewing := fmt.Sprint(e.poller.viewing)
	e.poller.mu.Unlock()
	if viewing != "[[a b]]" {
		t.Errorf("viewing = %v, want [[a b]]", viewing)
	}
	res, err := e.client.RetryProvider(ctx, connect.NewRequest(&semperv1.RetryProviderRequest{Provider: "testbot"}))
	if err != nil {
		t.Fatal(err)
	}
	e.poller.mu.Lock()
	retries := e.poller.retries
	e.poller.mu.Unlock()
	if retries != 1 || res.Msg.Status.GetProvider() != "testbot" {
		t.Errorf("retries = %d, status = %v", retries, res.Msg.Status)
	}
	if _, err := e.client.RetryProvider(ctx, connect.NewRequest(&semperv1.RetryProviderRequest{Provider: "nope"})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("unknown provider: %v, want not found", err)
	}
}

// Opening an agent is the person's intent and wakes sleeping agents; the
// screen's 20 s heartbeat for one already open is not.
func TestOpeningAnAgentIsIntentTheHeartbeatIsNot(t *testing.T) {
	e := newEnv(t, time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), nil)
	ctx := context.Background()
	intents := func() int {
		e.poller.mu.Lock()
		defer e.poller.mu.Unlock()
		return e.poller.intents
	}
	if _, err := e.client.SetViewing(ctx, connect.NewRequest(&semperv1.SetViewingRequest{BotKeys: []string{"testbot:a"}})); err != nil {
		t.Fatal(err)
	}
	if n := intents(); n != 0 {
		t.Errorf("intents after a heartbeat = %d, want 0", n)
	}
	if _, err := e.client.SetViewing(ctx, connect.NewRequest(&semperv1.SetViewingRequest{BotKeys: []string{"testbot:a"}, Opened: true})); err != nil {
		t.Fatal(err)
	}
	if n := intents(); n != 1 {
		t.Errorf("intents after opening = %d, want 1", n)
	}
}

// Sleeping agents reach the app as their own state, with the reason.
func TestProviderStatusSaysAsleep(t *testing.T) {
	e := newEnv(t, time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), nil)
	ctx := context.Background()
	if err := e.w.RecordHealth(ctx, "testbot", "asleep", "asleep"); err != nil {
		t.Fatal(err)
	}
	res, err := e.client.GetProviderStatus(ctx, connect.NewRequest(&semperv1.GetProviderStatusRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if p := res.Msg.Providers; len(p) != 1 || p[0].Health != semperv1.ProviderHealth_PROVIDER_HEALTH_ASLEEP || p[0].Reason != "asleep" {
		t.Errorf("providers = %v, want grokbot asleep", p)
	}
}

func TestProviderStatusBeforeAndAfterAPoll(t *testing.T) {
	e := newEnv(t, time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), nil)
	ctx := context.Background()
	res, err := e.client.GetProviderStatus(ctx, connect.NewRequest(&semperv1.GetProviderStatusRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if p := res.Msg.Providers; len(p) != 1 || p[0].Health != semperv1.ProviderHealth_PROVIDER_HEALTH_UNSPECIFIED {
		t.Errorf("before any poll: %v, want one provider with no health yet", p)
	}
	*e.clock = time.Date(2026, 11, 13, 8, 0, 0, 0, time.UTC)
	if err := e.w.RecordHealth(ctx, "testbot", "auth_expired", "sign in again"); err != nil {
		t.Fatal(err)
	}
	res, err = e.client.GetProviderStatus(ctx, connect.NewRequest(&semperv1.GetProviderStatusRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if p := res.Msg.Providers; len(p) != 1 || p[0].Health != semperv1.ProviderHealth_PROVIDER_HEALTH_AUTH_EXPIRED || p[0].CredentialSource != "mock" {
		t.Errorf("after auth expired: %v", p)
	}
	if got := res.Msg.Providers[0].LastPollAt.AsTime(); !got.Equal(time.Date(2026, 11, 13, 8, 59, 0, 0, time.UTC)) {
		t.Errorf("last poll = %v, want the poller's", got)
	}
}

func TestDutiesWaitForM2(t *testing.T) {
	e := newEnv(t, time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), nil)
	res, err := e.client.ListDuties(context.Background(), connect.NewRequest(&semperv1.ListDutiesRequest{}))
	if err != nil || len(res.Msg.Duties) != 0 {
		t.Errorf("ListDuties: %v, %v; want an empty list", err, res)
	}
}

// ---- WatchEvents ----

type watcher struct {
	stream *connect.ServerStreamForClient[semperv1.WatchEventsResponse]
	msgs   chan *semperv1.WatchEventsResponse
	errc   chan error
}

func watch(t *testing.T, e *env, ctx context.Context, after uint64) *watcher {
	t.Helper()
	s, err := e.client.WatchEvents(ctx, connect.NewRequest(&semperv1.WatchEventsRequest{AfterSeq: after}))
	if err != nil {
		t.Fatal(err)
	}
	w := &watcher{stream: s, msgs: make(chan *semperv1.WatchEventsResponse, 100000), errc: make(chan error, 1)}
	go func() {
		for s.Receive() {
			w.msgs <- s.Msg()
		}
		w.errc <- s.Err()
		close(w.msgs)
	}()
	return w
}

func (w *watcher) next(t *testing.T) *semperv1.WatchEventsResponse {
	t.Helper()
	select {
	case m, ok := <-w.msgs:
		if !ok {
			t.Fatalf("stream ended: %v", <-w.errc)
		}
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("no message")
		return nil
	}
}

// nextEvent skips heartbeats.
func (w *watcher) nextEvent(t *testing.T) *semperv1.WatchEventsResponse {
	t.Helper()
	for {
		if m := w.next(t); !m.Heartbeat {
			return m
		}
	}
}

func userEntry(id string, seq int64, at time.Time, text string) provider.RawEntry {
	return enginetest.Raw("bot-a", seq, at, map[string]any{"id": id, "role": "user", "text": text})
}

func record(t *testing.T, e *env, entries ...provider.RawEntry) {
	t.Helper()
	last := entries[len(entries)-1]
	if err := e.w.RecordPage(context.Background(), "testbot", "bot-a", provider.Page{Entries: entries,
		Next: provider.Cursor{LastEntryID: last.EntryID, LastSeq: last.Seq}}); err != nil {
		t.Fatal(err)
	}
}

func TestWatchSendsTheBacklogThenLiveEventsWithTheirEntity(t *testing.T) {
	start := time.Date(2026, 11, 13, 8, 0, 0, 0, time.UTC)
	e := newEnv(t, start.Add(time.Hour), nil)
	*e.clock = start
	if err := e.w.RecordRoster(context.Background(), "testbot", []provider.Bot{{ID: "bot-a", Name: "Helper", Raw: json.RawMessage(`{"id":"bot-a","name":"Helper"}`)}}); err != nil {
		t.Fatal(err)
	}
	record(t, e, userEntry("e1", 1, start, "first"))
	head := e.hub.Head()
	if head < 2 {
		t.Fatalf("head = %d after a roster and a message", head)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := watch(t, e, ctx, 0)
	for seq := uint64(1); seq <= uint64(head); seq++ {
		m := w.next(t)
		if m.Seq != seq {
			t.Fatalf("backlog seq %d, want %d", m.Seq, seq)
		}
		checkEntity(t, m)
	}
	*e.clock = start.Add(time.Minute)
	record(t, e, userEntry("e2", 2, start.Add(time.Minute), "second"))
	var sawMessage bool
	for seq := uint64(head) + 1; seq <= uint64(e.hub.Head()); seq++ {
		m := w.next(t)
		if m.Seq != seq {
			t.Fatalf("live seq %d, want %d", m.Seq, seq)
		}
		checkEntity(t, m)
		if m.Type == engine.EvMessageRecorded {
			sawMessage = m.GetMessage().GetEntryId() == "e2"
		}
	}
	if !sawMessage {
		t.Error("the live message event did not carry the message")
	}
}

// checkEntity: every event names its type and carries the entity it changed.
func checkEntity(t *testing.T, m *semperv1.WatchEventsResponse) {
	t.Helper()
	if m.Type == "" {
		t.Errorf("seq %d has no type", m.Seq)
	}
	var ok bool
	switch m.Type {
	case engine.EvBotSeen, engine.EvBotChanged, engine.EvBotGone:
		ok = m.GetBot() != nil
	case engine.EvMessageRecorded:
		ok = m.GetMessage() != nil
	case engine.EvRunOpened, engine.EvRunUpdated, engine.EvRunStateChanged, engine.EvRunClosed, engine.EvReceiptParsed, engine.EvArtifactFound:
		ok = m.GetRun() != nil
	case engine.EvInterruptRaised, engine.EvInterruptCleared:
		ok = m.GetInterrupt() != nil
	case engine.EvProviderDegraded, engine.EvProviderRecover, engine.EvAuthExpired:
		ok = m.GetProvider() != nil
	case engine.EvSendRequested, engine.EvSendAccepted, engine.EvSendRejected, engine.EvSendUnknown:
		ok = m.GetSend() != nil
	default:
		ok = true
	}
	if !ok {
		t.Errorf("seq %d %s carries no entity", m.Seq, m.Type)
	}
}

func TestWatchFromTheFutureIsReset(t *testing.T) {
	e := newEnv(t, time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := watch(t, e, ctx, 99)
	if m := w.nextEvent(t); !m.Reset_ {
		t.Errorf("first message = %v, want a reset", m)
	}
}

func TestWatchResetsAfterAReplay(t *testing.T) {
	e := newEnv(t, time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := watch(t, e, ctx, 0)
	if m := w.next(t); !m.Heartbeat {
		t.Fatalf("first message = %v, want a heartbeat: the stream opens at once", m)
	}
	e.hub.Reset()
	if m := w.nextEvent(t); !m.Reset_ {
		t.Errorf("message = %v, want a reset", m)
	}
}

func TestWatchSendsHeartbeats(t *testing.T) {
	e := newEnv(t, time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) { o.Heartbeat = 20 * time.Millisecond })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := watch(t, e, ctx, 0)
	for i := 0; i < 3; i++ { // the first at once, then on the ticker
		if m := w.next(t); !m.Heartbeat || m.Seq != 0 {
			t.Errorf("message %d = %v, want a heartbeat with seq 0", i, m)
		}
	}
}

// TestSecuritySnapshotThenWatchNeverMissesOrRepeats is the T1.7 acceptance
// test at the API: while the writer commits, clients take a snapshot and
// watch from its seq. Each sees every later event once, in order.
func TestSecuritySnapshotThenWatchNeverMissesOrRepeats(t *testing.T) {
	start := time.Date(2026, 11, 13, 8, 0, 0, 0, time.UTC)
	e := newEnv(t, start.Add(24*time.Hour), nil)
	*e.clock = start
	if err := e.w.RecordRoster(context.Background(), "testbot", []provider.Bot{{ID: "bot-a", Name: "Helper", Raw: json.RawMessage(`{"id":"bot-a","name":"Helper"}`)}}); err != nil {
		t.Fatal(err)
	}
	const pages = 150
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	writing := make(chan struct{})
	go func() {
		defer close(writing)
		for i := int64(1); i <= pages; i++ {
			at := start.Add(time.Duration(i) * time.Second)
			*e.clock = at
			if err := e.w.RecordPage(ctx, "testbot", "bot-a", provider.Page{Entries: []provider.RawEntry{userEntry(fmt.Sprintf("e%d", i), i, at, "hi")},
				Next: provider.Cursor{LastEntryID: fmt.Sprintf("e%d", i)}}); err != nil {
				return
			}
		}
	}()

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for c := 0; c < 8; c++ {
		wg.Add(1)
		go func(c int) {
			defer wg.Done()
			time.Sleep(time.Duration(c) * 5 * time.Millisecond)
			snap, err := e.client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
			if err != nil {
				errs <- err
				return
			}
			s, err := e.client.WatchEvents(ctx, connect.NewRequest(&semperv1.WatchEventsRequest{AfterSeq: snap.Msg.Seq}))
			if err != nil {
				errs <- err
				return
			}
			next := snap.Msg.Seq + 1
			for s.Receive() {
				m := s.Msg()
				if m.Heartbeat {
					continue
				}
				if m.Reset_ {
					errs <- fmt.Errorf("client %d was reset", c)
					return
				}
				if m.Seq != next {
					errs <- fmt.Errorf("client %d: seq %d, want %d", c, m.Seq, next)
					return
				}
				next++
				if m.Type == engine.EvMessageRecorded && m.GetMessage().GetEntryId() == fmt.Sprintf("e%d", pages) {
					return
				}
			}
			if err := s.Err(); err != nil && !errors.Is(ctx.Err(), context.Canceled) {
				errs <- fmt.Errorf("client %d: %w", c, err)
			}
		}(c)
	}
	finished := make(chan struct{})
	go func() { wg.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(30 * time.Second):
		t.Fatal("clients did not see the last event")
	}
	<-writing
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// ---- SendPrompt ----

// sendEnv is newEnv with one agent and the writer as the sender.
func sendEnv(t *testing.T, allowed func(provider.ID, string) error) (*env, *int) {
	t.Helper()
	wakes := new(int)
	var e *env
	e = newEnv(t, time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) {
		o.Sender = SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
			r, err := e.w.RecordSend(ctx, p, botID, c)
			*wakes++
			return r, err
		})
		o.SendAllowed = allowed
	})
	*e.clock = time.Date(2026, 11, 13, 8, 0, 0, 0, time.UTC)
	if err := e.w.RecordRoster(context.Background(), "testbot", []provider.Bot{
		{ID: "bot-a", Name: "Helper", Raw: json.RawMessage(`{"id":"bot-a","name":"Helper"}`)},
		{ID: "team", Name: "Team", IsGroup: true, Raw: json.RawMessage(`{"id":"team","name":"Team","isGroup":true}`)},
	}); err != nil {
		t.Fatal(err)
	}
	return e, wakes
}

func TestSendPromptQueuesOnceAndTellsTheWatchers(t *testing.T) {
	e, wakes := sendEnv(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := watch(t, e, ctx, uint64(e.hub.Head()))

	req := &semperv1.SendPromptRequest{BotKey: "testbot:bot-a", Text: "Draft the weekly note", ClientRequestId: "req-1"}
	first, err := e.client.SendPrompt(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	if first.Msg.Nonce == "" || first.Msg.State != semperv1.SendState_SEND_STATE_QUEUED {
		t.Errorf("response = %v, want a nonce and queued", first.Msg)
	}
	again, err := e.client.SendPrompt(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	if again.Msg.Nonce != first.Msg.Nonce {
		t.Errorf("retry nonce %s, want %s: one request is one send", again.Msg.Nonce, first.Msg.Nonce)
	}
	if n := count(t, e, `SELECT COUNT(*) FROM outbox`); n != 1 {
		t.Errorf("outbox rows = %d, want 1", n)
	}
	if *wakes != 2 {
		t.Errorf("sender called %d times, want 2 (it dedupes)", *wakes)
	}
	m := w.nextEvent(t)
	if m.Type != engine.EvSendRequested || m.GetSend().GetNonce() != first.Msg.Nonce || m.GetSend().GetBotKey() != "testbot:bot-a" ||
		m.GetSend().GetClientRequestId() != "req-1" || m.GetSend().GetState() != semperv1.SendState_SEND_STATE_QUEUED {
		t.Errorf("event = %v, want send.requested with the send", m)
	}
}

// Semper sets no length of its own: a whole pasted page goes, and the provider
// says if it is too long. Only a runaway paste past the safety cap is refused
// (DECISIONS 168).
func TestSendPromptTakesALongPaste(t *testing.T) {
	if maxPromptChars != 1_000_000 {
		t.Fatalf("maxPromptChars = %d, want the 1,000,000 safety cap", maxPromptChars)
	}
	e, _ := sendEnv(t, nil)
	page := strings.Repeat("A whole web page, menus and all. ", 3_000) // about 99,000 characters
	res, err := e.client.SendPrompt(context.Background(), connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "testbot:bot-a", Text: page}))
	if err != nil {
		t.Fatalf("a %d-character paste: %v, want it queued", len(page), err)
	}
	if res.Msg.State != semperv1.SendState_SEND_STATE_QUEUED {
		t.Errorf("state = %v, want queued", res.Msg.State)
	}
	_, err = e.client.SendPrompt(context.Background(), connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "testbot:bot-a", Text: strings.Repeat("x", maxPromptChars+1)}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "1,000,000") {
		t.Errorf("past the cap: %v, want INVALID_ARGUMENT naming 1,000,000", err)
	}
}

func TestSendPromptRefusesWhatItCannotSend(t *testing.T) {
	e, wakes := sendEnv(t, func(_ provider.ID, botID string) error {
		if botID == "bot-a" {
			return nil
		}
		return errors.New("Sending to this agent is off in this build.")
	})
	ctx := context.Background()
	tests := []struct {
		name string
		req  *semperv1.SendPromptRequest
		code connect.Code
	}{
		{"empty", &semperv1.SendPromptRequest{BotKey: "testbot:bot-a", Text: "  \n "}, connect.CodeInvalidArgument},
		{"past the safety cap", &semperv1.SendPromptRequest{BotKey: "testbot:bot-a", Text: strings.Repeat("é", maxPromptChars+1)}, connect.CodeInvalidArgument},
		{"bad key", &semperv1.SendPromptRequest{BotKey: "bot-a", Text: "hi"}, connect.CodeInvalidArgument},
		{"unknown agent", &semperv1.SendPromptRequest{BotKey: "testbot:nobody", Text: "hi"}, connect.CodeNotFound},
		{"group", &semperv1.SendPromptRequest{BotKey: "testbot:team", Text: "hi"}, connect.CodeFailedPrecondition},
		{"long request id", &semperv1.SendPromptRequest{BotKey: "testbot:bot-a", Text: "hi", ClientRequestId: strings.Repeat("x", 201)}, connect.CodeInvalidArgument},
	}
	for _, tt := range tests {
		_, err := e.client.SendPrompt(ctx, connect.NewRequest(tt.req))
		if connect.CodeOf(err) != tt.code {
			t.Errorf("%s: %v, want %v", tt.name, err, tt.code)
		}
		// A provider's group chat is named as one, not as Semper's saved groups (DECISIONS 146).
		if tt.name == "group" && err != nil && !strings.Contains(err.Error(), "this is a group chat:") {
			t.Errorf("group: %v", err)
		}
	}
	// The guardrail (DECISIONS 016) answers with its own words.
	e2, _ := sendEnv(t, func(provider.ID, string) error { return errors.New("Sending to this agent is off in this build.") })
	_, err := e2.client.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "testbot:bot-a", Text: "hi"}))
	if connect.CodeOf(err) != connect.CodePermissionDenied || !strings.Contains(err.Error(), "off in this build") {
		t.Errorf("guardrail: %v", err)
	}
	if *wakes != 0 {
		t.Errorf("sender called %d times for refused sends", *wakes)
	}
	if n := count(t, e, `SELECT COUNT(*) FROM outbox`); n != 0 {
		t.Errorf("outbox rows = %d after refusals, want 0", n)
	}
}

// A group chat takes a message like an agent, when the adapter says
// it sends to group chats (DECISIONS 124): the same send, to the group's id.
func TestSendPromptToAGroupChat(t *testing.T) {
	var e *env
	e = newEnv(t, time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) {
		o.Sender = SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
			return e.w.RecordSend(ctx, p, botID, c)
		})
		o.Capabilities = func(provider.ID) provider.Capabilities { return provider.Capabilities{Send: true, GroupChats: true} }
	})
	if err := e.w.RecordRoster(context.Background(), "testbot", []provider.Bot{
		{ID: "bot-a", Name: "Helper", Raw: json.RawMessage(`{"id":"bot-a"}`)},
		{ID: "team", Name: "Team", IsGroup: true, MemberIDs: []string{"bot-a"}, Raw: json.RawMessage(`{"id":"team","isGroup":true}`)},
	}); err != nil {
		t.Fatal(err)
	}
	res, err := e.client.SendPrompt(context.Background(), connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "testbot:team", Text: "Who takes the release notes?"}))
	if err != nil {
		t.Fatalf("send to a group chat: %v", err)
	}
	if res.Msg.State != semperv1.SendState_SEND_STATE_QUEUED {
		t.Errorf("state = %v, want queued", res.Msg.State)
	}
	if n := count(t, e, `SELECT COUNT(*) FROM outbox WHERE bot_id = 'team'`); n != 1 {
		t.Errorf("outbox rows for the group = %d, want 1", n)
	}
}

func TestWithoutASenderSendingIsUnavailable(t *testing.T) {
	e := newEnv(t, time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), nil)
	_, err := e.client.SendPrompt(context.Background(), connect.NewRequest(&semperv1.SendPromptRequest{BotKey: "testbot:a", Text: "hi"}))
	if connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("err = %v, want unimplemented", err)
	}
}

func TestLastOkFollowsTheLastPollWhileHealthy(t *testing.T) {
	e := newEnv(t, time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), nil)
	*e.clock = time.Date(2026, 11, 13, 8, 0, 0, 0, time.UTC)
	if err := e.w.RecordHealth(context.Background(), "testbot", "ok", "connected"); err != nil {
		t.Fatal(err)
	}
	res, err := e.client.GetProviderStatus(context.Background(), connect.NewRequest(&semperv1.GetProviderStatusRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	// The poller last read at 08:59 (fakePoller) and health is ok, so that read was good.
	if got := res.Msg.Providers[0].LastOkAt.AsTime(); !got.Equal(time.Date(2026, 11, 13, 8, 59, 0, 0, time.UTC)) {
		t.Errorf("last ok = %v, want the last poll while healthy", got)
	}
}

// ---- AnswerAsk ----

func mergeAsk() fact.Ask {
	return fact.Ask{Kind: fact.AskChoice, Open: true, Title: "Merge them?",
		Options: []fact.Option{{Label: "Merge", Value: "merge-both", Primary: true}, {Label: "Keep", Value: "keep"}}}
}

// answerEnv has one agent with an open choice (t1s1) and an open secret request (t1s2).
func answerEnv(t *testing.T, canAnswer bool, allowed func(provider.ID, string) error) (*env, map[string]string) {
	t.Helper()
	var e *env
	return answerEnvWith(t, canAnswer, allowed, nil, &e)
}

// answerEnvWith is answerEnv with more options set; *out is the env before
// the service's first call, for options that reach its writer.
func answerEnvWith(t *testing.T, canAnswer bool, allowed func(provider.ID, string) error, set func(*ServiceOptions), out **env) (*env, map[string]string) {
	t.Helper()
	var e *env
	e = newEnv(t, time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) {
		o.Answer = SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
			return e.w.RecordAnswer(ctx, p, botID, c)
		})
		o.Capabilities = func(provider.ID) provider.Capabilities {
			c := provider.Capabilities{DeepLinks: true, AskReplies: true}
			if canAnswer {
				c.Asks = map[string][]string{"choice": {provider.AnswerChoose, provider.AnswerSkip}}
			}
			return c
		}
		o.SendAllowed = allowed
		if set != nil {
			set(o)
		}
	})
	*out = e
	*e.clock = time.Date(2026, 11, 13, 8, 0, 0, 0, time.UTC)
	ctx := context.Background()
	if err := e.w.RecordRoster(ctx, "testbot", []provider.Bot{{ID: "bot-a", Name: "Helper", Raw: json.RawMessage(`{"id":"bot-a","name":"Helper"}`)}}); err != nil {
		t.Fatal(err)
	}
	if err := e.w.RecordPage(ctx, "testbot", "bot-a", provider.Page{Entries: []provider.RawEntry{
		askEntry("t1s1", 1, mergeAsk()),
		askEntry("t1s2", 2, fact.Ask{Kind: fact.AskSecret, Open: true, Title: "Paste the API key"}),
	}}); err != nil {
		t.Fatal(err)
	}
	snap, err := e.client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, in := range snap.Msg.Interrupts {
		ids[in.GetAsk().GetKind()] = in.Id
	}
	return e, ids
}

func TestAsksSayWhatSemperCanDo(t *testing.T) {
	e, _ := answerEnv(t, true, nil)
	snap, err := e.client.GetSnapshot(context.Background(), connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	byKind := map[string]*semperv1.Ask{}
	for _, in := range snap.Msg.Interrupts {
		byKind[in.GetAsk().GetKind()] = in.GetAsk()
	}
	choice := byKind["choice"]
	if choice == nil || choice.EntryId != "t1s1" || choice.EntryHash == "" || len(choice.Options) != 2 ||
		choice.Options[0].Value != "merge-both" || !choice.Options[0].Primary {
		t.Fatalf("choice = %v", choice)
	}
	if fmt.Sprint(choice.Actions) != "[ASK_ACTION_CHOOSE ASK_ACTION_SKIP ASK_ACTION_REPLY ASK_ACTION_HAND_OFF]" || choice.WhyNot != "" {
		t.Errorf("choice actions = %v, why not %q", choice.Actions, choice.WhyNot)
	}
	secret := byKind["secret"]
	// No form: Semper has nothing to fill in, and says where to answer it.
	if secret == nil || fmt.Sprint(secret.Actions) != "[ASK_ACTION_REPLY ASK_ACTION_HAND_OFF]" || !strings.Contains(secret.WhyNot, "Answer it in testbot") {
		t.Errorf("secret = %v", secret)
	}

	e2, _ := answerEnv(t, false, nil)
	snap, _ = e2.client.GetSnapshot(context.Background(), connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	for _, in := range snap.Msg.Interrupts {
		if a := in.GetAsk(); a.GetKind() == "choice" && (fmt.Sprint(a.Actions) != "[ASK_ACTION_REPLY ASK_ACTION_HAND_OFF]" || a.WhyNot == "") {
			t.Errorf("choice without answers = %v", a)
		}
	}
}

func TestAnswerAskQueuesTheAnswerOnce(t *testing.T) {
	e, ids := answerEnv(t, true, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := watch(t, e, ctx, uint64(e.hub.Head()))
	req := &semperv1.AnswerAskRequest{InterruptId: ids["choice"], Action: semperv1.AskAction_ASK_ACTION_CHOOSE, Values: []string{"merge-both"}, ClientRequestId: "req-1"}
	res, err := e.client.AnswerAsk(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	if res.Msg.Interrupt.State != semperv1.InterruptState_INTERRUPT_STATE_RESOLVING || res.Msg.Status.State != semperv1.ActionState_ACTION_STATE_QUEUED ||
		res.Msg.Interrupt.GetPending().GetState() != semperv1.ActionState_ACTION_STATE_QUEUED {
		t.Errorf("response = %v", res.Msg)
	}
	if _, err := e.client.AnswerAsk(ctx, connect.NewRequest(req)); err != nil {
		t.Errorf("the same request again: %v, want the first result", err)
	}
	if n := count(t, e, `SELECT COUNT(*) FROM outbox WHERE kind = 'resolve_approval'`); n != 1 {
		t.Errorf("outbox rows = %d, want 1", n)
	}
	for {
		m := w.nextEvent(t)
		if m.GetAction() != nil {
			if m.Type != engine.EvActionRequested || m.GetAction().GetInterruptId() != ids["choice"] || m.GetAction().GetClientRequestId() != "req-1" {
				t.Errorf("event = %v", m)
			}
			break
		}
	}
	// A second, different answer while one is on its way is refused.
	req2 := &semperv1.AnswerAskRequest{InterruptId: ids["choice"], Action: semperv1.AskAction_ASK_ACTION_SKIP, ClientRequestId: "req-2"}
	if _, err := e.client.AnswerAsk(ctx, connect.NewRequest(req2)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("second answer: %v, want failed precondition", err)
	}
}

func TestAnswerAskRefusesWhatItShouldNotSend(t *testing.T) {
	e, ids := answerEnv(t, true, nil)
	ctx := context.Background()
	choose := func(v ...string) *semperv1.AnswerAskRequest {
		return &semperv1.AnswerAskRequest{InterruptId: ids["choice"], Action: semperv1.AskAction_ASK_ACTION_CHOOSE, Values: v}
	}
	tests := []struct {
		name string
		req  *semperv1.AnswerAskRequest
		code connect.Code
	}{
		{"unknown ask", &semperv1.AnswerAskRequest{InterruptId: "int_nope", Action: semperv1.AskAction_ASK_ACTION_SKIP}, connect.CodeNotFound},
		{"not an option", choose("delete-all"), connect.CodeInvalidArgument},
		{"two values", choose("merge-both", "keep"), connect.CodeInvalidArgument},
		{"no action", &semperv1.AnswerAskRequest{InterruptId: ids["choice"]}, connect.CodeInvalidArgument},
		{"approve a choice", &semperv1.AnswerAskRequest{InterruptId: ids["choice"], Action: semperv1.AskAction_ASK_ACTION_APPROVE}, connect.CodeInvalidArgument},
		{"a secret", &semperv1.AnswerAskRequest{InterruptId: ids["secret"], Action: semperv1.AskAction_ASK_ACTION_CHOOSE, Values: []string{"x"}}, connect.CodeFailedPrecondition},
		{"a changed ask", &semperv1.AnswerAskRequest{InterruptId: ids["choice"], Action: semperv1.AskAction_ASK_ACTION_SKIP, EntryHash: "old"}, connect.CodeFailedPrecondition},
	}
	for _, tt := range tests {
		if _, err := e.client.AnswerAsk(ctx, connect.NewRequest(tt.req)); connect.CodeOf(err) != tt.code {
			t.Errorf("%s: %v, want %v", tt.name, err, tt.code)
		}
	}
	e2, ids2 := answerEnv(t, false, nil)
	if _, err := e2.client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: ids2["choice"], Action: semperv1.AskAction_ASK_ACTION_SKIP})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("provider without answers: %v", err)
	}
	e3, ids3 := answerEnv(t, true, func(provider.ID, string) error { return errors.New("answering this agent is off in this build") })
	if _, err := e3.client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: ids3["choice"], Action: semperv1.AskAction_ASK_ACTION_SKIP})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("guardrail: %v", err)
	}
	if n := count(t, e, `SELECT COUNT(*) FROM outbox`); n != 0 {
		t.Errorf("outbox rows after refusals = %d, want 0", n)
	}
}

// TestCancelledReadsNeverLeaveAStaleConnection: a snapshot cancelled partway
// (a page reload, a closed window) must not leave its connection pinned to an
// old view of the database. Sessions made afterwards must be visible.
func TestCancelledReadsNeverLeaveAStaleConnection(t *testing.T) {
	e := fixtureEnv(t, nil)
	var runID, botID string
	e.db.Reader().QueryRow(`SELECT id, bot_id FROM runs LIMIT 1`).Scan(&runID, &botID)
	for i := 0; i < 300; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(i%7)*200*time.Microsecond)
		switch i % 4 {
		case 0, 1:
			_, _ = e.client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
		case 2:
			_, _ = e.client.GetRun(ctx, connect.NewRequest(&semperv1.GetRunRequest{RunId: runID}))
		case 3:
			_, _ = e.client.ListRuns(ctx, connect.NewRequest(&semperv1.ListRunsRequest{BotKey: "testbot:" + botID}))
		}
		cancel()
	}
	sessions := SQLSessions{Writer: e.db.Writer(), Reader: e.db.Reader()}
	now := time.Now()
	for i := 0; i < 20; i++ {
		h := fmt.Sprintf("hash-%d", i)
		if err := sessions.Create(context.Background(), h, now, now.Add(time.Hour), "test"); err != nil {
			t.Fatal(err)
		}
		ok, err := sessions.Valid(context.Background(), h, now)
		if err != nil || !ok {
			t.Fatalf("session %d made after cancelled reads is not visible: %v, %v", i, ok, err)
		}
	}
}

// TestAsksOfBlockedAgentsOfferNoOptions: when the dev guardrail blocks an
// agent, its asks say so instead of offering options that would be refused.
func TestAsksOfBlockedAgentsOfferNoOptions(t *testing.T) {
	e, _ := answerEnv(t, true, func(provider.ID, string) error { return errors.New("off") })
	snap, err := e.client.GetSnapshot(context.Background(), connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range snap.Msg.Interrupts {
		a := in.GetAsk()
		if a.GetKind() != "choice" {
			continue
		}
		if fmt.Sprint(a.Actions) != "[ASK_ACTION_HAND_OFF]" || !strings.Contains(a.WhyNot, "dev build") || !strings.Contains(a.WhyNot, "Semper app") {
			t.Errorf("blocked choice = actions %v, why not %q", a.Actions, a.WhyNot)
		}
	}
}

// TestHermesClarifyTakesAnOptionWordsOrSkip: a Hermes clarify question offers
// choose, skip and a typed answer, never Reply or Open in an app (Hermes has
// none), and the answer carries the run, prompt id and generation it quotes.
func TestHermesClarifyTakesAnOptionWordsOrSkip(t *testing.T) {
	var e *env
	e = newEnv(t, time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC), func(o *ServiceOptions) {
		o.Answer = SenderFunc(func(ctx context.Context, p provider.ID, botID string, c engine.CommandInput) (engine.OutboxRow, error) {
			return e.w.RecordAnswer(ctx, p, botID, c)
		})
		o.Capabilities = func(p provider.ID) provider.Capabilities {
			if p != "hermes" {
				return provider.Capabilities{}
			}
			return provider.Capabilities{Asks: map[string][]string{
				"permission": {provider.AnswerApprove, provider.AnswerDeny},
				"choice":     {provider.AnswerChoose, provider.AnswerCustom, provider.AnswerSkip}}}
		}
	})
	*e.clock = time.Date(2026, 11, 15, 8, 59, 0, 0, time.UTC)
	ctx := context.Background()
	raw, _ := json.Marshal(map[string]any{"kind": "ask", "id": "ask:run_1:c1", "run_id": "run_1", "session_id": "semper-1",
		"seen_at_ms": time.Date(2026, 11, 15, 8, 59, 0, 0, time.UTC).UnixMilli(), "timeout_s": 90, "state": "pending",
		"prompt": map[string]any{"kind": "clarify", "prompt_id": "c1", "execution_generation": 4, "question": "Which environment?",
			"choices": []string{"Staging", "Production"}, "multi_select": false}})
	if err := e.w.RecordPage(ctx, "hermes", "hermes-agent", provider.Page{Entries: []provider.RawEntry{
		{Provider: "hermes", BotID: "hermes-agent", EntryID: "ask:run_1:c1", JSON: raw}}}); err != nil {
		t.Fatal(err)
	}
	snap, err := e.client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	var in *semperv1.Interrupt
	for _, i := range snap.Msg.Interrupts {
		if i.BotKey == "hermes:hermes-agent" {
			in = i
		}
	}
	if in == nil || fmt.Sprint(in.Ask.Actions) != "[ASK_ACTION_CHOOSE ASK_ACTION_SKIP ASK_ACTION_CUSTOM]" || in.DeadlineAt == nil {
		t.Fatalf("clarify = %v", in)
	}
	for _, bad := range []*semperv1.AnswerAskRequest{
		{InterruptId: in.Id, Action: semperv1.AskAction_ASK_ACTION_CUSTOM, Text: "   "},
		{InterruptId: in.Id, Action: semperv1.AskAction_ASK_ACTION_SKIP, Text: "x"},
		{InterruptId: in.Id, Action: semperv1.AskAction_ASK_ACTION_APPROVE},
	} {
		if _, err := e.client.AnswerAsk(ctx, connect.NewRequest(bad)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%v: %v, want invalid argument", bad, err)
		}
	}
	if _, err := e.client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: in.Id,
		Action: semperv1.AskAction_ASK_ACTION_CUSTOM, Text: " Staging, but only the web app ", ClientRequestId: "c1"})); err != nil {
		t.Fatal(err)
	}
	var body string
	if err := e.db.Reader().QueryRow(`SELECT body FROM outbox WHERE client_request_id = 'c1'`).Scan(&body); err != nil {
		t.Fatal(err)
	}
	var b engine.AnswerBody
	json.Unmarshal([]byte(body), &b)
	if b.Action != "custom" || b.Text != "Staging, but only the web app" || b.RunID != "run_1" || b.RequestID != "c1" || b.Generation == nil || *b.Generation != 4 {
		t.Errorf("queued answer = %+v", b)
	}
}

// TestAnAgentWhosePlatformSemperDoesNotReadSaysSo: a platform disconnected
// here, or stopped until the person acts, leaves its agents in the history.
// What they last did is not what they do now: none is working, none can be
// stopped, and nothing of theirs is in "what needs me" (DECISIONS 321).
func TestAnAgentWhosePlatformSemperDoesNotReadSaysSo(t *testing.T) {
	for _, tt := range []struct {
		name string
		stop func(e *env)
		away bool
	}{
		{"connected", func(*env) {}, false},
		{"disconnected", func(e *env) { e.svc.RemoveProvider("testbot") }, true},
		{"its key is gone", func(e *env) {
			e.svc.AddProvider(ProviderInfo{ID: "testbot", CredentialSource: "keychain", Problem: "The key is not in your keychain."}, nil)
		}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e, _ := controlEnv(t, controlCaps)
			ctx := context.Background()
			ask := askEntry("w1s1", 2, permission("w1", "git push"))
			ask.BotID = "bot-b"
			if err := e.w.RecordPage(ctx, "testbot", "bot-b", provider.Page{Entries: []provider.RawEntry{ask}}); err != nil {
				t.Fatal(err)
			}
			tt.stop(e)

			snap, err := e.client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
			if err != nil {
				t.Fatal(err)
			}
			for _, b := range snap.Msg.Bots {
				want := tt.away && b.Provider == "testbot"
				if got := b.Health == semperv1.BotHealth_BOT_HEALTH_NOT_CONNECTED; got != want {
					t.Errorf("%s = %v, want not connected %v", b.BotKey, b.Health, want)
				}
				if want && (b.Running || b.OpenRunId != "") {
					t.Errorf("%s = running %v, run %q, on a platform Semper does not read", b.BotKey, b.Running, b.OpenRunId)
				}
			}

			all, err := e.client.PreviewStopAll(ctx, connect.NewRequest(&semperv1.PreviewStopAllRequest{}))
			if err != nil {
				t.Fatal(err)
			}
			listed := false
			for _, s := range all.Msg.Targets {
				listed = listed || strings.HasPrefix(s.BotKey, "testbot:")
			}
			if listed == tt.away {
				t.Errorf("Stop all lists its agents = %v, want %v", listed, !tt.away)
			}

			needs, err := e.client.AskSemper(ctx, connect.NewRequest(&semperv1.AskSemperRequest{Text: "what needs me"}))
			if err != nil {
				t.Fatal(err)
			}
			if got := len(needs.Msg.Answer.Rows); (got == 0) != tt.away {
				t.Errorf("what needs me = %d rows, away %v", got, tt.away)
			}
			if got := strings.Contains(needs.Msg.Answer.Coverage, "Semper is not connected to testbot"); got != tt.away {
				t.Errorf("coverage = %q, says not connected %v, want %v", needs.Msg.Answer.Coverage, got, tt.away)
			}
		})
	}
}
