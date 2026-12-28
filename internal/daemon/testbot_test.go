package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/engine/enginetest"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

func init() { engine.SetNormalizer(enginetest.Provider, enginetest.Normalizer) }

// testbot is a made-up provider with one agent, ops, for what Semper can do
// with any provider and no mock of a real one plays: drafts, connect
// requests, choices in steps, sign-ins, secrets, and a provider that refuses
// Semper itself. Its entries are enginetest's. It reaches nothing.
type testbot struct {
	mu        sync.Mutex
	entries   []map[string]any
	at        time.Time // the first entry's time; each next one is a minute later
	routines  []provider.Routine
	answers   []provider.AnswerRequest
	refuse    error // the next answer fails with it
	acted     []provider.RoutineRequest
	running   bool
	stopped   int
	reads     int  // lists of agents it was asked for
	refusing  bool // it refuses Semper: every read is a refusal
	off       bool // Semper told it that its calls are off
	onRefused func(provider.Stop)
}

const opsBot = string(enginetest.Provider) + ":ops"

func newTestbot(entries ...map[string]any) *testbot {
	return &testbot{entries: entries, at: time.Now().Add(-time.Duration(len(entries)+1) * time.Minute)}
}

func (b *testbot) ID() provider.ID               { return enginetest.Provider }
func (b *testbot) Connect(context.Context) error { return nil }

func (b *testbot) Capabilities() provider.Capabilities {
	return provider.Capabilities{ListBots: true, ReadHistory: true, Send: true, Stop: true, Routines: true, ChooseMany: true, Asks: map[string][]string{
		fact.AskChoice:     {provider.AnswerChoose, provider.AnswerSkip},
		fact.AskPermission: {provider.AnswerApprove, provider.AnswerDeny},
		fact.AskConnect:    {provider.AnswerApprove, provider.AnswerDeny},
		fact.AskEmailDraft: {provider.AnswerSendDraft, provider.AnswerDiscard},
		fact.AskSignIn:     {provider.AnswerSignIn, provider.AnswerSkip},
		fact.AskSecret:     {provider.AnswerGiveSecret, provider.AnswerSkip},
	}}
}

func (b *testbot) ListBots(context.Context) ([]provider.Bot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.off {
		return nil, provider.Stopped("Testbot refused Semper. Semper stopped its calls.")
	}
	b.reads++
	if b.refusing {
		b.off = true
		go b.onRefused(provider.Stop{Cause: provider.StopRefused, All: true, Method: "ListBots", What: "reads", Status: 403, Message: "Forbidden"})
		return nil, provider.Stopped("Testbot refused Semper. Semper stopped its calls.")
	}
	last := ""
	if n := len(b.entries); n > 0 {
		last, _ = b.entries[n-1]["id"].(string)
	}
	return []provider.Bot{{ID: "ops", Name: "ops", Running: b.running, NewestEntryID: last, Routines: slices.Clone(b.routines), Raw: json.RawMessage(`{}`)}}, nil
}

func (b *testbot) Fetch(_ context.Context, botID string, cur provider.Cursor, opt provider.FetchOptions) (provider.Page, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.off {
		return provider.Page{}, provider.Stopped("Testbot refused Semper. Semper stopped its calls.")
	}
	page := provider.Page{Next: cur}
	for i, e := range b.entries {
		seq := int64(i + 1)
		raw := enginetest.Raw(botID, seq, b.at.Add(time.Duration(i)*time.Minute), e)
		if cur.LastSeq == nil || seq > *cur.LastSeq {
			page.Entries = append(page.Entries, raw)
			page.Next = provider.Cursor{LastEntryID: raw.EntryID, LastSeq: &seq}
		} else if slices.Contains(opt.EnsureIDs, raw.EntryID) {
			page.Entries = append(page.Entries, raw)
		}
	}
	return page, nil
}

func (b *testbot) Send(_ context.Context, req provider.SendRequest) (provider.Delivery, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := enginetest.Prompt(fmt.Sprintf("sent-%d", len(b.entries)), req.Text)
	e["nonce"] = req.Nonce
	b.entries = append(b.entries, e)
	return provider.DeliveryAccepted, nil
}

func (b *testbot) SendStatus(context.Context, string, string) (provider.Delivery, error) {
	return provider.DeliveryAccepted, nil
}

// AnswerAsk takes an answer: the next read shows its ask closed.
func (b *testbot) AnswerAsk(_ context.Context, req provider.AnswerRequest) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	kept := req
	kept.Form = maps.Clone(req.Form) // Semper clears its own copy after the call
	b.answers = append(b.answers, kept)
	if err := b.refuse; err != nil {
		b.refuse = nil
		return err
	}
	for i, e := range b.entries {
		a, _ := e["ask"].(fact.Ask)
		if e["id"] != req.EntryID || !a.Open {
			continue
		}
		a.Open, a.Answer = false, "answered"
		a.Status = map[string]string{provider.AnswerApprove: "approved", provider.AnswerDeny: "denied", provider.AnswerSendDraft: "sent",
			provider.AnswerSignIn: "submitted", provider.AnswerGiveSecret: "submitted"}[req.Action]
		closed := enginetest.Ask(req.EntryID, a)
		b.entries[i] = closed
		return nil
	}
	return provider.AskGone("Testbot no longer has this ask.")
}

func (b *testbot) StopRun(context.Context, string) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	was := b.running
	b.running = false
	b.stopped++
	return was, nil
}

func (b *testbot) ActOnRoutine(_ context.Context, req provider.RoutineRequest) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.acted = append(b.acted, req)
	for i := range b.routines {
		if b.routines[i].ID == req.RoutineID && req.Action == provider.RoutinePause {
			b.routines[i].State, b.routines[i].Actions = provider.RoutinePaused, []string{provider.RoutineResume}
		}
	}
	return nil
}

func (b *testbot) OnRefused(f func(provider.Stop)) { b.onRefused = f }

func (b *testbot) SetStops(stops []provider.Stop) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.off = len(stops) > 0
}

// got is every answer it was sent, in order.
func (b *testbot) got() []provider.AnswerRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.answers)
}

func (b *testbot) rosterReads() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.reads
}

func (b *testbot) only(o *Options) {
	o.Providers = []ProviderSpec{{Provider: b, CredentialSource: "mock"}}
}

// openAsks waits until the snapshot has n open asks and returns them by kind.
func openAsks(t *testing.T, client semperv1connect.SemperServiceClient, n int) map[string]*semperv1.Interrupt {
	t.Helper()
	asks := map[string]*semperv1.Interrupt{}
	eventually(t, fmt.Sprintf("%d open asks", n), func() bool {
		snap, err := client.GetSnapshot(context.Background(), connect.NewRequest(&semperv1.GetSnapshotRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		for _, in := range snap.Msg.Interrupts {
			if in.Ask != nil {
				asks[in.Ask.Kind] = in
			}
		}
		return len(asks) == n
	})
	return asks
}

// askClosed reports whether an ask left the Inbox.
func askClosed(t *testing.T, client semperv1connect.SemperServiceClient, id string) func() bool {
	return func() bool {
		snap, err := client.GetSnapshot(context.Background(), connect.NewRequest(&semperv1.GetSnapshotRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return !slices.ContainsFunc(snap.Msg.Interrupts, func(in *semperv1.Interrupt) bool { return in.Id == id })
	}
}
