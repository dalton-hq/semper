package api

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/dalton-hq/semper/internal/engine"
)

// ErrReset means the watcher's position is from another build of the events
// (a replay ran) or from the future: it must fetch the snapshot again.
var ErrReset = errors.New("events were rebuilt: fetch the snapshot again")

// HubOptions configures a Hub.
type HubOptions struct {
	Size       int   // events kept in memory; default 10000 (ARCHITECTURE 12)
	Buffer     int   // events queued per watcher before it is reset; default 1024
	Head       int64 // the last committed event seq at start
	EpochStart int64 // the first seq of the current build of the events
	// Backlog reads committed events with after < seq <= upTo, in order, from the events table.
	Backlog func(ctx context.Context, after, upTo int64) ([]engine.Event, error)
}

// Hub fans committed events out to watchers (ARCHITECTURE 12). Publishing and
// subscribing share one lock, so a watcher sees every event after its
// position exactly once: first as backlog, then live.
type Hub struct {
	opt HubOptions

	mu         sync.Mutex
	ring       []engine.Event
	head       int64
	epochStart int64
	subs       map[*Subscription]struct{}
}

// Subscription is one watcher.
type Subscription struct {
	Backlog []engine.Event      // events after the position, before Events starts
	Events  <-chan engine.Event // live events
	Reset   <-chan struct{}     // closed when the watcher must refetch
	events  chan engine.Event
	reset   chan struct{}
	h       *Hub
	once    sync.Once
}

// NewHub returns a hub.
func NewHub(o HubOptions) *Hub {
	if o.Size <= 0 {
		o.Size = 10000
	}
	if o.Buffer <= 0 {
		o.Buffer = 1024
	}
	return &Hub{opt: o, head: o.Head, epochStart: o.EpochStart, subs: map[*Subscription]struct{}{}}
}

// Head is the last published seq.
func (h *Hub) Head() int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.head
}

// Publish hands committed events to every watcher. It never blocks: a watcher
// that falls behind is reset.
func (h *Hub) Publish(events []engine.Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, e := range events {
		if e.Seq <= h.head {
			continue // published already
		}
		h.ring = append(h.ring, e)
		h.head = e.Seq
		if h.epochStart == 0 {
			h.epochStart = e.Seq
		}
		for s := range h.subs {
			select {
			case s.events <- e:
			default:
				h.dropLocked(s)
			}
		}
	}
	if extra := len(h.ring) - h.opt.Size; extra > 0 {
		h.ring = append([]engine.Event(nil), h.ring[extra:]...)
	}
}

// Reset drops the events in memory and tells every watcher to refetch. The
// next build starts after the current head.
func (h *Hub) Reset() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ring = nil
	h.epochStart = h.head + 1
	for s := range h.subs {
		h.dropLocked(s)
	}
}

// Subscribe starts a watcher after a seq, usually the seq of a snapshot.
func (h *Hub) Subscribe(ctx context.Context, after int64) (*Subscription, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if after > h.head || (h.epochStart > 0 && after < h.epochStart-1) {
		return nil, ErrReset
	}
	var backlog []engine.Event
	if after < h.head {
		ringStart := h.head + 1
		if len(h.ring) > 0 {
			ringStart = h.ring[0].Seq
		}
		if after+1 < ringStart {
			older, err := h.opt.Backlog(ctx, after, ringStart-1)
			if err != nil {
				return nil, fmt.Errorf("read events after %d: %w", after, err)
			}
			backlog = append(backlog, older...)
		}
		for _, e := range h.ring {
			if e.Seq > after {
				backlog = append(backlog, e)
			}
		}
	}
	s := &Subscription{Backlog: backlog, events: make(chan engine.Event, h.opt.Buffer), reset: make(chan struct{}), h: h}
	s.Events, s.Reset = s.events, s.reset
	h.subs[s] = struct{}{}
	return s, nil
}

// Close stops the watcher.
func (s *Subscription) Close() {
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	delete(s.h.subs, s)
}

func (h *Hub) dropLocked(s *Subscription) {
	delete(h.subs, s)
	s.once.Do(func() { close(s.reset) })
}
