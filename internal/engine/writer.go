package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// replayBatch is how many inputs a replay reads at a time (ARCHITECTURE 6.5).
const replayBatch = 500

// WriterOptions configures a Writer.
type WriterOptions struct {
	Store   Store
	Now     func() time.Time // read once per job; the only clock the engine has
	Publish func([]Event)    // after commit only: the hub
	Notify  func([]Event)    // after commit only: the reactors
	OnReset func()           // after a replay: watchers must refetch
	Logger  *slog.Logger
}

// Writer is the one goroutine that writes to the store (ARCHITECTURE 6.2).
// Everything else submits work and waits for the commit.
type Writer struct {
	opt        WriterOptions
	jobs       chan job
	stopped    chan struct{} // closed once Run ended
	end        sync.Once
	lastRoster map[provider.ID]string // only the writer goroutine touches it
}

// ErrStopped is what a job gets once the writer stopped: Semper is closing.
var ErrStopped = errors.New("the writer stopped: Semper is closing")

type job struct {
	fn       func(tx Tx, at time.Time, out *[]Event) error
	onCommit func() // runs on the writer goroutine after a successful commit
	reset    bool
	done     chan error
}

// NewWriter returns a writer. Call Run to start it.
func NewWriter(o WriterOptions) *Writer {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Publish == nil {
		o.Publish = func([]Event) {}
	}
	if o.Notify == nil {
		o.Notify = func([]Event) {}
	}
	if o.OnReset == nil {
		o.OnReset = func() {}
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Writer{opt: o, jobs: make(chan job), stopped: make(chan struct{}), lastRoster: map[provider.ID]string{}}
}

// Run processes jobs until ctx ends. Then every job is refused.
func (w *Writer) Run(ctx context.Context) {
	defer w.end.Do(func() { close(w.stopped) })
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-w.jobs:
			j.done <- w.do(ctx, j)
		}
	}
}

func (w *Writer) do(ctx context.Context, j job) error {
	tx, err := w.opt.Store.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	at := w.opt.Now().UTC()
	var out []Event
	if err := j.fn(tx, at, &out); err != nil {
		tx.Rollback()
		return err
	}
	if err := tx.Err(); err != nil {
		tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	if j.onCommit != nil {
		j.onCommit()
	}
	if j.reset {
		w.opt.OnReset()
		return nil
	}
	if len(out) > 0 {
		w.opt.Publish(out)
		w.opt.Notify(out)
	}
	return nil
}

// submit gives the writer a job and waits for its commit. A caller whose
// context ends before the writer takes the job gets the context's error and
// nothing ran. Once the writer took it, submit waits for its end, whatever
// the caller's context says: the job writes the answers its caller returns,
// and the caller must learn whether it was committed. The writer ends every
// job it took, since a job runs on the writer's own context.
func (w *Writer) submit(ctx context.Context, j job) error {
	j.done = make(chan error, 1)
	select {
	case w.jobs <- j:
		return <-j.done
	case <-w.stopped:
		return ErrStopped
	case <-ctx.Done():
		return ctx.Err()
	}
}

// record stores one input, reduces it and stores and applies its events.
func record(tx Tx, in Input, out *[]Event) error {
	if err := tx.AppendInput(&in); err != nil {
		return fmt.Errorf("append input: %w", err)
	}
	return reduceInto(tx, in, out)
}

func reduceInto(tx Tx, in Input, out *[]Event) error {
	for _, e := range Reduce(tx, in) {
		if err := tx.AppendEvent(&e); err != nil {
			return fmt.Errorf("append event %s: %w", e.Type, err)
		}
		if err := tx.Apply(e); err != nil {
			return fmt.Errorf("apply event %s: %w", e.Type, err)
		}
		*out = append(*out, e)
	}
	return tx.Err()
}

// RecordPage records a fetched page in one transaction: every entry version
// not seen before becomes a raw input, and the cursor moves (ARCHITECTURE 7).
// With page.Once an entry Semper has in another version is not one either.
func (w *Writer) RecordPage(ctx context.Context, p provider.ID, botID string, page provider.Page) error {
	return w.submit(ctx, job{fn: func(tx Tx, at time.Time, out *[]Event) error {
		if page.GapWalk {
			if err := record(tx, Input{At: at, Kind: InputProvider, Provider: p, BotID: botID, Health: &HealthInput{Health: "gap"}}, out); err != nil {
				return err
			}
		}
		for _, e := range page.Entries {
			canonical, hash := canonicalize(e.JSON)
			entryID := e.EntryID
			if entryID == "" {
				entryID = "noid:" + hash
			}
			if tx.HasRaw(p, botID, entryID, hash) {
				continue
			}
			if page.Once {
				if _, has := tx.Message(p, botID, entryID); has {
					continue
				}
			}
			in := Input{At: at, Kind: InputRaw, Provider: p, BotID: botID,
				Entry: &RawInput{EntryID: entryID, ContentHash: hash, JSON: canonical}}
			if err := record(tx, in, out); err != nil {
				return err
			}
		}
		if !page.Next.Empty() {
			if err := tx.SetCursor(p, botID, page.Next); err != nil {
				return fmt.Errorf("set cursor: %w", err)
			}
		}
		return nil
	}})
}

// PickUp hands an agent that reports to Semper the messages Semper holds for
// it (DECISIONS 175): those the taker may have, such as those for its chat and
// for no chat in particular (DECISIONS 334). In one transaction it reads them,
// asks build for the raw entry that says the agent has them, and records it, so
// two pickups that race cannot both hand the same message over. It returns what
// was handed over, oldest first; nothing is recorded when nothing waits, build
// says no, or ctx ended: who is gone gets nothing (DECISIONS 357).
func (w *Writer) PickUp(ctx context.Context, p provider.ID, botID string, t Taker, build func(held []MessageRow) (provider.RawEntry, bool)) ([]MessageRow, error) {
	var handed []MessageRow
	err := w.submit(ctx, job{fn: func(tx Tx, at time.Time, out *[]Event) error {
		handed = nil
		if err := ctx.Err(); err != nil {
			return err
		}
		held := HeldFor(tx, p, botID, t)
		if err := tx.Err(); err != nil {
			return err
		}
		if len(held) == 0 {
			return nil
		}
		e, ok := build(held)
		if !ok {
			return nil
		}
		canonical, hash := canonicalize(e.JSON)
		if e.EntryID == "" || tx.HasRaw(p, botID, e.EntryID, hash) {
			return fmt.Errorf("pickup entry %q: %w", e.EntryID, errBadPickup)
		}
		in := Input{At: at, Kind: InputRaw, Provider: p, BotID: botID, Entry: &RawInput{EntryID: e.EntryID, ContentHash: hash, JSON: canonical}}
		if err := record(tx, in, out); err != nil {
			return err
		}
		handed = held
		return nil
	}})
	if err != nil {
		return nil, err
	}
	return handed, nil
}

var errBadPickup = errors.New("a pickup needs a new entry id")

// RecordRoster records the roster when something a person can see changed.
// Counters and previews change on every read and are not worth an input.
func (w *Writer) RecordRoster(ctx context.Context, p provider.ID, bots []provider.Bot) error {
	fp := rosterFingerprint(bots)
	return w.submit(ctx, job{
		fn: func(tx Tx, at time.Time, out *[]Event) error {
			if w.lastRoster[p] == fp {
				return nil
			}
			return record(tx, Input{At: at, Kind: InputRoster, Provider: p, Roster: bots}, out)
		},
		onCommit: func() { w.lastRoster[p] = fp },
	})
}

// RecordHealth records a provider health change.
func (w *Writer) RecordHealth(ctx context.Context, p provider.ID, health, reason string) error {
	return w.submit(ctx, job{fn: func(tx Tx, at time.Time, out *[]Event) error {
		return record(tx, Input{At: at, Kind: InputProvider, Provider: p, Health: &HealthInput{Health: health, Reason: reason}}, out)
	}})
}

// RecordDuty records a command that defines or deletes a duty. Duties are
// projections of these inputs, so a replay rebuilds them (ARCHITECTURE 8.4).
func (w *Writer) RecordDuty(ctx context.Context, p provider.ID, botID string, c CommandInput) error {
	return w.submit(ctx, job{fn: func(tx Tx, at time.Time, out *[]Event) error {
		return record(tx, Input{At: at, Kind: InputCommand, Provider: p, BotID: botID, Command: &c}, out)
	}})
}

// RecordClock records a timer that came due.
func (w *Writer) RecordClock(ctx context.Context, p provider.ID, c ClockInput) error {
	return w.submit(ctx, job{fn: func(tx Tx, at time.Time, out *[]Event) error {
		return record(tx, Input{At: at, Kind: InputClock, Provider: p, Clock: &c}, out)
	}})
}

// Replay deletes events and projections and rebuilds them from the inputs
// with the same code path as live work (ARCHITECTURE 6.5). The outbox and
// cursors are untouched, and nothing is delivered.
func (w *Writer) Replay(ctx context.Context) error {
	return w.ReplayTelling(ctx, func(int) {})
}

// ReplayTelling is Replay that says how many inputs it has gone through,
// after each batch: a long history takes a minute, and someone is waiting
// (DECISIONS 323). It tells from the writer's goroutine, inside the
// transaction.
func (w *Writer) ReplayTelling(ctx context.Context, tell func(done int)) error {
	return w.submit(ctx, job{reset: true, fn: func(tx Tx, _ time.Time, out *[]Event) error {
		if err := tx.ResetDerived(); err != nil {
			return fmt.Errorf("reset: %w", err)
		}
		after, done := int64(0), 0
		for {
			ins, err := tx.InputsAfter(after, replayBatch)
			if err != nil {
				return fmt.Errorf("read inputs: %w", err)
			}
			for _, in := range ins {
				if err := reduceInto(tx, in, out); err != nil {
					return fmt.Errorf("replay input %d: %w", in.Seq, err)
				}
				after = in.Seq
			}
			done += len(ins)
			tell(done)
			if len(ins) < replayBatch {
				return nil
			}
		}
	}})
}

// canonicalize compacts an entry's JSON and hashes it (raw_entries.content_hash).
func canonicalize(raw json.RawMessage) (json.RawMessage, string) {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		b.Reset()
		b.Write(raw)
	}
	sum := sha256.Sum256(b.Bytes())
	return b.Bytes(), hex.EncodeToString(sum[:])
}

// rosterFingerprint hashes what the reducer compares (see sameBot).
func rosterFingerprint(bots []provider.Bot) string {
	type visible struct {
		ID, Name, Title, Description, AvatarShape, AvatarColor string
		IsGroup, Hidden, Running                               bool
		MemberIDs                                              []string
		Routines                                               []provider.Routine
	}
	vs := make([]visible, len(bots))
	for i, b := range bots {
		vs[i] = visible{b.ID, b.Name, b.Title, b.Description, b.AvatarShape, b.AvatarColor, b.IsGroup, b.Hidden, b.Running, b.MemberIDs, b.Routines}
	}
	j, _ := json.Marshal(vs)
	sum := sha256.Sum256(j)
	return hex.EncodeToString(sum[:])
}
