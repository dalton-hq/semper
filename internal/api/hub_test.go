package api

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/engine"
)

func evs(from, to int64) []engine.Event {
	var out []engine.Event
	for s := from; s <= to; s++ {
		out = append(out, engine.Event{Seq: s, Type: engine.EvRunUpdated})
	}
	return out
}

func seqs(es []engine.Event) []int64 {
	out := make([]int64, len(es))
	for i, e := range es {
		out[i] = e.Seq
	}
	return out
}

func noDB(context.Context, int64, int64) ([]engine.Event, error) {
	return nil, errors.New("the database should not be read")
}

func TestSubscribeServesTheBacklogFromMemoryThenLiveEvents(t *testing.T) {
	h := NewHub(HubOptions{Size: 100, Backlog: noDB})
	h.Publish(evs(1, 10))
	sub, err := h.Subscribe(context.Background(), 6)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if got := seqs(sub.Backlog); len(got) != 4 || got[0] != 7 || got[3] != 10 {
		t.Fatalf("backlog = %v, want 7 to 10", got)
	}
	h.Publish(evs(11, 12))
	for _, want := range []int64{11, 12} {
		select {
		case e := <-sub.Events:
			if e.Seq != want {
				t.Fatalf("live seq %d, want %d", e.Seq, want)
			}
		case <-time.After(time.Second):
			t.Fatal("no live event")
		}
	}
}

func TestOlderBacklogComesFromTheDatabase(t *testing.T) {
	var asked [2]int64
	h := NewHub(HubOptions{Size: 5, Backlog: func(_ context.Context, after, upTo int64) ([]engine.Event, error) {
		asked = [2]int64{after, upTo}
		return evs(after+1, upTo), nil
	}})
	h.Publish(evs(1, 20)) // only 16 to 20 stay in memory
	sub, err := h.Subscribe(context.Background(), 3)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if asked != [2]int64{3, 15} {
		t.Errorf("database asked for (%d, %d], want (3, 15]", asked[0], asked[1])
	}
	if got := seqs(sub.Backlog); len(got) != 17 || got[0] != 4 || got[16] != 20 {
		t.Errorf("backlog = %v, want 4 to 20", got)
	}
}

func TestAWatcherFromAnOlderBuildMustRefetch(t *testing.T) {
	h := NewHub(HubOptions{Size: 100, EpochStart: 50, Head: 60, Backlog: func(_ context.Context, after, upTo int64) ([]engine.Event, error) {
		return evs(after+1, upTo), nil
	}})
	if _, err := h.Subscribe(context.Background(), 30); !errors.Is(err, ErrReset) {
		t.Errorf("after 30 with the build starting at 50: err = %v, want ErrReset", err)
	}
	if _, err := h.Subscribe(context.Background(), 99); !errors.Is(err, ErrReset) {
		t.Errorf("after 99 with the head at 60: err = %v, want ErrReset", err)
	}
	sub, err := h.Subscribe(context.Background(), 49)
	if err != nil {
		t.Fatalf("after 49 (just before the build): %v", err)
	}
	if got := seqs(sub.Backlog); len(got) != 11 || got[0] != 50 {
		t.Errorf("backlog = %v, want 50 to 60 from the database", got)
	}
}

func TestResetTellsEveryWatcher(t *testing.T) {
	h := NewHub(HubOptions{Size: 100, Backlog: noDB})
	h.Publish(evs(1, 3))
	sub, _ := h.Subscribe(context.Background(), 3)
	h.Reset()
	select {
	case <-sub.Reset:
	case <-time.After(time.Second):
		t.Fatal("no reset")
	}
}

func TestASlowWatcherIsResetNotWaitedFor(t *testing.T) {
	h := NewHub(HubOptions{Size: 100, Backlog: noDB, Buffer: 4})
	slow, _ := h.Subscribe(context.Background(), 0)
	done := make(chan struct{})
	go func() { h.Publish(evs(1, 50)); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Publish blocked on a slow watcher")
	}
	select {
	case <-slow.Reset:
	default:
		t.Error("the slow watcher was not reset")
	}
}

// TestSecurityNoEventIsMissedOrRepeated: watchers join at random points while
// events are published; each sees every later event once, in order.
func TestSecurityNoEventIsMissedOrRepeated(t *testing.T) {
	h := NewHub(HubOptions{Size: 64, Buffer: 100000, Backlog: func(_ context.Context, after, upTo int64) ([]engine.Event, error) {
		return evs(after+1, upTo), nil // the database has every committed event
	}})
	const total = 5000
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	start := make(chan struct{})
	for w := 0; w < 20; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			<-start
			time.Sleep(time.Duration(w) * 200 * time.Microsecond)
			after := h.Head()
			sub, err := h.Subscribe(context.Background(), after)
			if err != nil {
				errs <- err
				return
			}
			defer sub.Close()
			next := after + 1
			check := func(e engine.Event) bool {
				if e.Seq != next {
					errs <- errors.New("out of order or repeated")
					return false
				}
				next++
				return true
			}
			for _, e := range sub.Backlog {
				if !check(e) {
					return
				}
			}
			for next <= total {
				select {
				case e := <-sub.Events:
					if !check(e) {
						return
					}
				case <-time.After(2 * time.Second):
					errs <- errors.New("missed events")
					return
				}
			}
		}(w)
	}
	close(start)
	for s := int64(1); s <= total; s += 10 {
		h.Publish(evs(s, s+9))
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}
