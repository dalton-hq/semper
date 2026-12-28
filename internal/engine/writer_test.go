package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/engine/enginetest"
	"github.com/dalton-hq/semper/internal/provider"
)

// recorder collects published events.
type recorder struct {
	mu     sync.Mutex
	events []Event
}

func (r *recorder) Publish(evs []Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, evs...)
}

func (r *recorder) all() []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Event(nil), r.events...)
}

func newWriter(t *testing.T, now func() time.Time) (*Writer, *MemStore, *recorder) {
	t.Helper()
	st := NewMemStore()
	rec := &recorder{}
	w := NewWriter(WriterOptions{Store: st, Now: now, Publish: rec.Publish})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return w, st, rec
}

func rawEntry(id string, at time.Time, e map[string]any) provider.RawEntry {
	e["id"] = id
	e["at_ms"] = at.UnixMilli()
	b, _ := json.Marshal(e)
	var seq int64
	fmt.Sscanf(id, "e%d", &seq)
	return provider.RawEntry{Provider: "testbot", BotID: bot, EntryID: id, Seq: &seq, JSON: b}
}

func page(entries ...provider.RawEntry) provider.Page {
	last := entries[len(entries)-1]
	return provider.Page{Entries: entries, Next: provider.Cursor{LastEntryID: last.EntryID, LastSeq: last.Seq}}
}

func TestRecordPageStoresEntriesOnceAndMovesTheCursor(t *testing.T) {
	clock := t0
	w, st, rec := newWriter(t, func() time.Time { return clock })
	ctx := context.Background()
	p := page(rawEntry("e1", t0, map[string]any{"role": "bot", "text": "Hi"}),
		rawEntry("e2", t0.Add(time.Second), map[string]any{"role": "bot", "text": "More"}))
	if err := w.RecordPage(ctx, "testbot", bot, p); err != nil {
		t.Fatal(err)
	}
	if n := len(st.Inputs()); n != 2 {
		t.Fatalf("inputs = %d, want 2", n)
	}
	for _, in := range st.Inputs() {
		if !in.At.Equal(t0) {
			t.Errorf("input at %v, want the one clock reading of the job", in.At)
		}
	}
	if c := st.Cursor("testbot", bot); c.LastEntryID != "e2" {
		t.Errorf("cursor = %+v, want e2", c)
	}
	firstEvents := len(rec.all())

	clock = t0.Add(time.Minute)
	if err := w.RecordPage(ctx, "testbot", bot, p); err != nil { // the same entries, seen again
		t.Fatal(err)
	}
	if n := len(st.Inputs()); n != 2 || len(rec.all()) != firstEvents {
		t.Errorf("inputs = %d, events = %d; want nothing new for entries seen before", n, len(rec.all()))
	}

	changed := rawEntry("e2", t0.Add(time.Second), map[string]any{"role": "bot", "text": "Edited"})
	if err := w.RecordPage(ctx, "testbot", bot, page(changed)); err != nil {
		t.Fatal(err)
	}
	if n := len(st.Inputs()); n != 3 {
		t.Errorf("inputs = %d, want a new input for the changed content", n)
	}
	if m, _ := st.Model().Message("testbot", bot, "e2"); m.Text != "Edited" {
		t.Errorf("message = %q, want the new version", m.Text)
	}
}

func TestEventsArePublishedAfterCommitInSeqOrder(t *testing.T) {
	w, st, rec := newWriter(t, func() time.Time { return t0 })
	ctx := context.Background()
	for i := 1; i <= 3; i++ {
		e := rawEntry(fmt.Sprintf("e%d", i), t0.Add(time.Duration(i)*time.Second), map[string]any{"role": "bot", "text": "x"})
		if err := w.RecordPage(ctx, "testbot", bot, page(e)); err != nil {
			t.Fatal(err)
		}
	}
	evs := rec.all()
	if len(evs) == 0 || len(evs) != len(st.Events()) {
		t.Fatalf("published %d, stored %d", len(evs), len(st.Events()))
	}
	for i := 1; i < len(evs); i++ {
		if evs[i].Seq <= evs[i-1].Seq {
			t.Fatalf("event seqs not increasing: %d then %d", evs[i-1].Seq, evs[i].Seq)
		}
	}
}

func TestAFailedJobCommitsNothing(t *testing.T) {
	w, st, rec := newWriter(t, func() time.Time { return t0 })
	st.FailNextCommit()
	e := rawEntry("e1", t0, map[string]any{"role": "bot", "text": "x"})
	if err := w.RecordPage(context.Background(), "testbot", bot, page(e)); err == nil {
		t.Fatal("want the commit error")
	}
	if len(st.Inputs()) != 0 || len(rec.all()) != 0 || !st.Cursor("testbot", bot).Empty() {
		t.Errorf("after a failed commit: inputs %d, published %d, cursor %+v; want nothing", len(st.Inputs()), len(rec.all()), st.Cursor("testbot", bot))
	}
}

func TestRosterIsRecordedOnlyWhenSomethingVisibleChanged(t *testing.T) {
	w, st, _ := newWriter(t, func() time.Time { return t0 })
	ctx := context.Background()
	bots := []provider.Bot{{ID: "b1", Name: "standup", Raw: json.RawMessage(`{"snapshotSeq":1}`)}}
	for i := 0; i < 3; i++ {
		bots[0].Raw = json.RawMessage(fmt.Sprintf(`{"snapshotSeq":%d}`, i))
		if err := w.RecordRoster(ctx, "testbot", bots); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(st.Inputs()); n != 1 {
		t.Errorf("roster inputs = %d, want 1: only counters changed", n)
	}
	bots[0].Running = true
	if err := w.RecordRoster(ctx, "testbot", bots); err != nil {
		t.Fatal(err)
	}
	if n := len(st.Inputs()); n != 2 {
		t.Errorf("roster inputs = %d, want 2 after the agent started running", n)
	}
}

func TestGapsAndHealthAreInputs(t *testing.T) {
	w, st, _ := newWriter(t, func() time.Time { return t0 })
	ctx := context.Background()
	e := rawEntry("e1", t0, map[string]any{"role": "note", "text": "x"})
	pg := page(e)
	pg.GapWalk = true
	if err := w.RecordPage(ctx, "testbot", bot, pg); err != nil {
		t.Fatal(err)
	}
	if err := w.RecordHealth(ctx, "testbot", "degraded", "not answering"); err != nil {
		t.Fatal(err)
	}
	kinds := []InputKind{}
	for _, in := range st.Inputs() {
		kinds = append(kinds, in.Kind)
	}
	if fmt.Sprint(kinds) != "[provider raw provider]" {
		t.Errorf("inputs = %v, want the gap note first, then the entry, then the health change", kinds)
	}
}

func TestReplayRebuildsTheSameProjections(t *testing.T) {
	w, st, _ := newWriter(t, func() time.Time { return t0 })
	ctx := context.Background()
	_, entries := enginetest.Load(t)
	for _, e := range entries[:40] {
		var seq int64
		r := provider.RawEntry{Provider: e.Provider, BotID: e.Bot, EntryID: e.ID, Seq: &seq, JSON: e.JSON}
		if err := w.RecordPage(ctx, e.Provider, e.Bot, provider.Page{Entries: []provider.RawEntry{r}}); err != nil {
			t.Fatal(err)
		}
	}
	before, _ := st.Model().Dump()
	lastSeq := st.Events()[len(st.Events())-1].Seq
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	after, _ := st.Model().Dump()
	if !bytes.Equal(before, after) {
		t.Error("replay changed the projections")
	}
	if first := st.Events()[0].Seq; first <= lastSeq {
		t.Errorf("event seq after replay starts at %d, want it to keep growing past %d", first, lastSeq)
	}
}

func TestManyCallersOneWriter(t *testing.T) {
	w, st, _ := newWriter(t, time.Now)
	ctx := context.Background()
	var wg sync.WaitGroup
	for b := 0; b < 8; b++ {
		wg.Add(1)
		go func(b int) {
			defer wg.Done()
			for i := 1; i <= 10; i++ {
				e := rawEntry(fmt.Sprintf("e%d", i), t0.Add(time.Duration(i)*time.Second), map[string]any{"role": "bot", "text": "x"})
				e.BotID = fmt.Sprintf("bot-%d", b)
				if err := w.RecordPage(ctx, "testbot", e.BotID, page(e)); err != nil {
					t.Error(err)
				}
			}
		}(b)
	}
	wg.Wait()
	ins := st.Inputs()
	if len(ins) != 80 {
		t.Errorf("inputs = %d, want 80", len(ins))
	}
	for i := 1; i < len(ins); i++ {
		if ins[i].Seq != ins[i-1].Seq+1 {
			t.Fatalf("input seqs not consecutive at %d", i)
		}
	}
}

// A caller that gives up while its job runs waits for the job to end: the
// job still writes the answer the caller returns, and the caller must learn
// whether it was committed.
func TestACanceledCallerWaitsForAJobThatStarted(t *testing.T) {
	w, _, _ := newWriter(t, func() time.Time { return t0 })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started, finish := make(chan struct{}), make(chan struct{})
	answer := ""
	returned := make(chan error, 1)
	go func() {
		returned <- w.submit(ctx, job{fn: func(Tx, time.Time, *[]Event) error {
			close(started)
			<-finish
			answer = "written"
			return nil
		}})
	}()
	<-started
	cancel()
	select {
	case err := <-returned:
		t.Errorf("submit returned %v while its job was still running", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(finish)
	if t.Failed() {
		return
	}
	if err := <-returned; err != nil || answer != "written" {
		t.Errorf("submit = %v with answer %q, want the committed job's", err, answer)
	}
}

// A caller that gives up before its job starts does not wait, and nothing runs.
func TestACanceledCallerDoesNotWaitForAJobThatNeverStarted(t *testing.T) {
	w := NewWriter(WriterOptions{Store: NewMemStore()}) // not running
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := w.submit(ctx, job{fn: func(Tx, time.Time, *[]Event) error { t.Error("the job ran"); return nil }})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("submit = %v, want context.Canceled", err)
	}
}

// Once the writer stopped, a job is refused at once: its caller would wait for
// somebody who is gone (DECISIONS 366).
func TestAStoppedWriterRefusesJobs(t *testing.T) {
	w := NewWriter(WriterOptions{Store: NewMemStore()})
	ctx, stop := context.WithCancel(context.Background())
	waits := make(chan error, 1)
	ran := make(chan struct{})
	go func() { defer close(ran); w.Run(ctx) }()
	stop()
	<-ran
	go func() { waits <- w.RecordHealth(context.Background(), "hermes", "ok", "") }()
	select {
	case err := <-waits:
		if !errors.Is(err, ErrStopped) {
			t.Errorf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("it waits for a writer that is gone")
	}
}
