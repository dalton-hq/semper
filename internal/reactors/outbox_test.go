package reactors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

// scriptedProvider answers Send and SendStatus from scripts, in order.
type scriptedProvider struct {
	provider.Provider // nil: only Send and SendStatus are called

	mu       sync.Mutex
	sends    []answer
	statuses []answer
	sent     []provider.SendRequest
	checked  int
}

type answer struct {
	d   provider.Delivery
	err error
}

func (p *scriptedProvider) Send(_ context.Context, req provider.SendRequest) (provider.Delivery, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = append(p.sent, req)
	if len(p.sends) == 0 {
		return provider.DeliveryUnknown, errors.New("no scripted send")
	}
	a := p.sends[0]
	p.sends = p.sends[1:]
	return a.d, a.err
}

func (p *scriptedProvider) SendStatus(context.Context, string, string) (provider.Delivery, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.checked++
	if len(p.statuses) == 0 {
		return provider.DeliveryUnknown, nil
	}
	a := p.statuses[0]
	p.statuses = p.statuses[1:]
	return a.d, a.err
}

// memOutbox records every save.
type memOutbox struct {
	mu      sync.Mutex
	rows    map[string]engine.OutboxRow
	states  []string // every saved state, in order
	results []string
}

func (m *memOutbox) pending(context.Context) ([]engine.OutboxRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []engine.OutboxRow
	for _, r := range m.rows {
		if r.State == engine.OutboxQueued || r.State == engine.OutboxDelivering || r.State == engine.OutboxChecking {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *memOutbox) save(_ context.Context, r engine.OutboxRow, result string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if result != "" {
		r.Result = result
		m.results = append(m.results, result)
	}
	m.rows[r.Nonce] = r
	m.states = append(m.states, r.State)
	return nil
}

func (m *memOutbox) row(nonce string) engine.OutboxRow {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rows[nonce]
}

func queued(nonce string) engine.OutboxRow {
	body, _ := json.Marshal(engine.SendBody{Text: "hello"})
	return engine.OutboxRow{Nonce: nonce, Provider: "hermes", BotID: "b1", Kind: engine.CommandSend, Body: body, State: engine.OutboxQueued}
}

// deliver runs one delivery pass with instant sleeps and returns the waits.
func deliver(t *testing.T, p *scriptedProvider, rows ...engine.OutboxRow) (*memOutbox, []time.Duration) {
	t.Helper()
	m := &memOutbox{rows: map[string]engine.OutboxRow{}}
	for _, r := range rows {
		m.rows[r.Nonce] = r
	}
	var mu sync.Mutex
	var waits []time.Duration
	o := NewOutbox(OutboxOptions{Provider: p, Pending: m.pending, Save: m.save, Name: "Hermes",
		Sleep: func(_ context.Context, d time.Duration) error {
			mu.Lock()
			waits = append(waits, d)
			mu.Unlock()
			return nil
		}})
	if err := o.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	return m, waits
}

func TestAnAcceptedSendIsDone(t *testing.T) {
	p := &scriptedProvider{sends: []answer{{provider.DeliveryAccepted, nil}}}
	m, _ := deliver(t, p, queued("n1"))
	r := m.row("n1")
	if r.State != engine.OutboxDone || r.Result != engine.SendAccepted || r.Attempts != 1 {
		t.Errorf("row = %+v, want done and accepted after 1 attempt", r)
	}
	if fmt.Sprint(m.states) != "[delivering done]" {
		t.Errorf("states = %v, want delivering is saved before the call", m.states)
	}
	if len(p.sent) != 1 || p.sent[0].Nonce != "n1" || p.sent[0].Text != "hello" || p.sent[0].BotID != "b1" {
		t.Errorf("sent = %+v", p.sent)
	}
}

// A second scan can still see a queued row while its worker is saving the
// first step. Let that worker finish before the scan returns its stale copy.
func TestASendThatFinishesDuringAScanIsNotSentAgain(t *testing.T) {
	p := &scriptedProvider{sends: []answer{{provider.DeliveryAccepted, nil}, {provider.DeliveryAccepted, nil}}}
	m := &memOutbox{rows: map[string]engine.OutboxRow{"n1": queued("n1")}}
	release := make(chan struct{})
	var first *sync.WaitGroup
	o := NewOutbox(OutboxOptions{
		Provider: p, Name: "Hermes",
		Pending: func(ctx context.Context) ([]engine.OutboxRow, error) {
			rows, err := m.pending(ctx)
			if first != nil {
				close(release)
				first.Wait()
			}
			return rows, err
		},
		Save: func(ctx context.Context, r engine.OutboxRow, result string) error {
			<-release
			return m.save(ctx, r, result)
		},
		Checks: []time.Duration{},
	})
	var err error
	first, err = o.start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// A new message wakes the outbox while n1 is still queued on disk.
	if err := m.save(t.Context(), queued("n2"), ""); err != nil {
		t.Fatal(err)
	}
	if err := o.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(p.sent) != 2 || p.sent[0].Nonce != "n1" || p.sent[1].Nonce != "n2" {
		t.Fatalf("sends = %+v, want n1 and n2 once each", p.sent)
	}
}

// A failed first save leaves the command queued. Its worker is finished,
// so the next fresh scan can safely try it again.
func TestAFreshScanRetriesARowThatCouldNotBeSaved(t *testing.T) {
	p := &scriptedProvider{sends: []answer{{provider.DeliveryAccepted, nil}}}
	m := &memOutbox{rows: map[string]engine.OutboxRow{"n1": queued("n1")}}
	fail := true
	o := NewOutbox(OutboxOptions{
		Provider: p, Name: "Hermes", Pending: m.pending,
		Save: func(ctx context.Context, r engine.OutboxRow, result string) error {
			if fail {
				fail = false
				return errors.New("cannot save")
			}
			return m.save(ctx, r, result)
		},
	})
	if err := o.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(p.sent) != 0 || m.row("n1").State != engine.OutboxQueued {
		t.Fatal("the row should still be queued after the save failed")
	}
	if err := o.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(p.sent) != 1 || m.row("n1").Result != engine.SendAccepted {
		t.Fatal("the next scan should deliver the queued row once")
	}
}

func TestARejectedSendKeepsTheReason(t *testing.T) {
	p := &scriptedProvider{sends: []answer{{provider.DeliveryRejected, errors.New("Hermes refused the prompt: too long")}}}
	m, _ := deliver(t, p, queued("n1"))
	if r := m.row("n1"); r.State != engine.OutboxFailed || r.Result != engine.SendRejected || !strings.Contains(r.LastError, "too long") {
		t.Errorf("row = %+v", r)
	}
	if p.checked != 0 {
		t.Error("checked the status of a rejected send")
	}
}

func TestAnUnknownSendIsCheckedNeverResentBlind(t *testing.T) {
	p := &scriptedProvider{
		sends:    []answer{{provider.DeliveryUnknown, errors.New("timeout")}},
		statuses: []answer{{provider.DeliveryUnknown, nil}, {provider.DeliveryAccepted, nil}},
	}
	m, waits := deliver(t, p, queued("n1"))
	if r := m.row("n1"); r.State != engine.OutboxDone || r.Result != engine.SendAccepted {
		t.Errorf("row = %+v, want accepted", r)
	}
	if len(p.sent) != 1 {
		t.Errorf("sent %d times, want 1", len(p.sent))
	}
	if fmt.Sprint(waits) != "[2s 5s]" {
		t.Errorf("waits = %v, want 2 s then 5 s", waits)
	}
}

func TestNotFoundIsResentWithTheSameNonceAtMost3Times(t *testing.T) {
	p := &scriptedProvider{
		sends:    []answer{{provider.DeliveryUnknown, nil}, {provider.DeliveryUnknown, nil}, {provider.DeliveryAccepted, nil}},
		statuses: []answer{{provider.DeliveryNotFound, nil}, {provider.DeliveryNotFound, nil}},
	}
	m, _ := deliver(t, p, queued("n1"))
	if r := m.row("n1"); r.Result != engine.SendAccepted || r.Attempts != 3 {
		t.Errorf("row = %+v, want accepted on the third try", r)
	}
	for _, s := range p.sent {
		if s.Nonce != "n1" {
			t.Errorf("resent with nonce %s", s.Nonce)
		}
	}

	p = &scriptedProvider{
		sends:    []answer{{provider.DeliveryUnknown, nil}, {provider.DeliveryUnknown, nil}, {provider.DeliveryUnknown, nil}},
		statuses: []answer{{provider.DeliveryNotFound, nil}, {provider.DeliveryNotFound, nil}, {provider.DeliveryNotFound, nil}},
	}
	m, _ = deliver(t, p, queued("n2"))
	if r := m.row("n2"); r.State != engine.OutboxFailed || r.Result != engine.SendRejected || len(p.sent) != 3 {
		t.Errorf("row = %+v after %d sends, want rejected after 3", r, len(p.sent))
	}
}

func TestASendNobodyCanConfirmEndsUnknown(t *testing.T) {
	p := &scriptedProvider{sends: []answer{{provider.DeliveryUnknown, errors.New("connection reset")}}}
	m, waits := deliver(t, p, queued("n1"))
	r := m.row("n1")
	if r.State != engine.OutboxFailed || r.Result != engine.SendUnknown || !strings.Contains(r.LastError, "Look at the thread") {
		t.Errorf("row = %+v, want unknown with what to do", r)
	}
	if fmt.Sprint(waits) != "[2s 5s 15s]" || len(p.sent) != 1 {
		t.Errorf("waits = %v, sends = %d; want 3 checks and 1 send", waits, len(p.sent))
	}
}

func TestAnExpiredSignInIsNotDelivered(t *testing.T) {
	p := &scriptedProvider{sends: []answer{{provider.DeliveryUnknown, fmt.Errorf("sendPrompt: %w", provider.ErrAuthExpired)}}}
	m, _ := deliver(t, p, queued("n1"))
	if r := m.row("n1"); r.Result != engine.SendRejected || !strings.Contains(r.LastError, "sign-in expired") || p.checked != 0 {
		t.Errorf("row = %+v, checks = %d", r, p.checked)
	}
}

func TestAfterARestartADeliveryIsCheckedFirst(t *testing.T) {
	r := queued("n1")
	r.State, r.Attempts = engine.OutboxDelivering, 1
	p := &scriptedProvider{statuses: []answer{{provider.DeliveryAccepted, nil}}}
	m, _ := deliver(t, p, r)
	if len(p.sent) != 0 || p.checked != 1 || m.row("n1").Result != engine.SendAccepted {
		t.Errorf("sent %d, checked %d, row %+v; want a check and no send", len(p.sent), p.checked, m.row("n1"))
	}
}

// answeringProvider answers asks from a script.
type answeringProvider struct {
	scriptedProvider
	answers []error
	got     []provider.AnswerRequest
}

func (p *answeringProvider) AnswerAsk(_ context.Context, req provider.AnswerRequest) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	req.Form = maps.Clone(req.Form) // as the call saw it: the outbox wipes the values afterwards
	p.got = append(p.got, req)
	if len(p.answers) == 0 {
		return errors.New("no scripted answer")
	}
	err := p.answers[0]
	p.answers = p.answers[1:]
	return err
}

func queuedAnswer(nonce string) engine.OutboxRow {
	body, _ := json.Marshal(engine.AnswerBody{InterruptID: "int_1", EntryID: "t1s1", AskKind: "choice", Action: "choose", Values: []string{"merge"}})
	return engine.OutboxRow{Nonce: nonce, Provider: "hermes", BotID: "b1", Kind: engine.OutboxAnswer, Body: body, State: engine.OutboxQueued}
}

func deliverAnswer(t *testing.T, p provider.Provider, rows ...engine.OutboxRow) (*memOutbox, []string) {
	t.Helper()
	m := &memOutbox{rows: map[string]engine.OutboxRow{}}
	for _, r := range rows {
		m.rows[r.Nonce] = r
	}
	var answered []string
	var mu sync.Mutex
	o := NewOutbox(OutboxOptions{Provider: p, Pending: m.pending, Save: m.save, Name: "Hermes",
		Sleep:      func(context.Context, time.Duration) error { return nil },
		OnAnswered: func(botID string) { mu.Lock(); answered = append(answered, botID); mu.Unlock() }})
	if err := o.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	return m, answered
}

func TestAnAnswerIsDeliveredOnceAndTheAgentIsReRead(t *testing.T) {
	p := &answeringProvider{answers: []error{nil}}
	m, answered := deliverAnswer(t, p, queuedAnswer("a1"))
	if r := m.row("a1"); r.State != engine.OutboxDone || r.Result != engine.SendAccepted {
		t.Errorf("row = %+v, want done and accepted", r)
	}
	if len(p.got) != 1 || p.got[0].Values[0] != "merge" || p.got[0].EntryID != "t1s1" || p.got[0].Action != "choose" {
		t.Errorf("answers = %+v", p.got)
	}
	if fmt.Sprint(answered) != "[b1]" {
		t.Errorf("re-read = %v, want [b1]", answered)
	}
}

func TestARefusedAnswerKeepsTheReason(t *testing.T) {
	p := &answeringProvider{answers: []error{fmt.Errorf("%w: this choice is already closed", provider.ErrRefused)}}
	m, answered := deliverAnswer(t, p, queuedAnswer("a1"))
	if r := m.row("a1"); r.Result != engine.SendRejected || !strings.Contains(r.LastError, "already closed") || len(answered) != 0 {
		t.Errorf("row = %+v, re-read %v", r, answered)
	}
}

// TestAnAnswerTheProviderNoLongerHasIsGone: the provider answered that it no
// longer has the ask (DECISIONS 286). Nothing changed, so the answer is
// refused, with the provider's words as written, and the row says gone, so
// the ask leaves Needs you. It is not sent again, and the agent is not read
// for it. A plain refusal is not gone.
func TestAnAnswerTheProviderNoLongerHasIsGone(t *testing.T) {
	words := "Hermes no longer has this request: it was answered or expired there, so your answer changed nothing. Open it in Hermes to see how it ended."
	p := &answeringProvider{answers: []error{provider.AskGone(words), nil}}
	m, answered := deliverAnswer(t, p, queuedAnswer("a1"))
	if r := m.row("a1"); r.Result != engine.SendRejected || !r.Gone || r.LastError != words || len(p.got) != 1 || len(answered) != 0 {
		t.Errorf("row = %+v after %d calls, re-read %v; want rejected and gone with the words, once", r, len(p.got), answered)
	}
	p = &answeringProvider{answers: []error{fmt.Errorf("%w: this choice is already closed", provider.ErrRefused)}}
	m, _ = deliverAnswer(t, p, queuedAnswer("a2"))
	if r := m.row("a2"); r.Result != engine.SendRejected || r.Gone {
		t.Errorf("a plain refusal: row = %+v, want rejected, not gone", r)
	}
}

func TestAnUnclearAnswerIsNeverRetried(t *testing.T) {
	p := &answeringProvider{answers: []error{errors.New("connection reset"), nil}}
	m, _ := deliverAnswer(t, p, queuedAnswer("a1"))
	if r := m.row("a1"); r.Result != engine.SendUnknown || len(p.got) != 1 || !strings.Contains(r.LastError, "Check in Hermes") {
		t.Errorf("row = %+v after %d calls, want unknown after 1", r, len(p.got))
	}

	// After a restart, an answer cut short is not sent again either.
	r := queuedAnswer("a2")
	r.State, r.Attempts = engine.OutboxDelivering, 1
	p = &answeringProvider{answers: []error{nil}}
	m, _ = deliverAnswer(t, p, r)
	if got := m.row("a2"); got.Result != engine.SendUnknown || len(p.got) != 0 {
		t.Errorf("restart: row %+v, %d calls; want unknown and no call", got, len(p.got))
	}
}

func TestAProviderThatCannotAnswerRefusesAtOnce(t *testing.T) {
	m, _ := deliverAnswer(t, &scriptedProvider{}, queuedAnswer("a1"))
	if r := m.row("a1"); r.Result != engine.SendRejected {
		t.Errorf("row = %+v, want rejected", r)
	}
}

// TestMessagesNameTheProvider: with a second provider, every line the outbox
// writes names the provider that refused or could not confirm, and says how
// to get its key accepted again.
func TestMessagesNameTheProvider(t *testing.T) {
	m := &memOutbox{rows: map[string]engine.OutboxRow{}}
	send := queued("n1")
	send.Provider = "hermes"
	ans := queuedAnswer("a1")
	ans.Provider = "hermes"
	m.rows["n1"], m.rows["a1"] = send, ans
	p := &answeringProvider{
		scriptedProvider: scriptedProvider{sends: []answer{{provider.DeliveryUnknown, fmt.Errorf("run: %w", provider.ErrAuthExpired)}}},
		answers:          []error{errors.New("connection reset")},
	}
	o := NewOutbox(OutboxOptions{Provider: p, Pending: m.pending, Save: m.save, Name: "Hermes",
		AuthLost: "Hermes refused Semper's key", ReAuth: "Connect Hermes again in Settings",
		Sleep: func(context.Context, time.Duration) error { return nil }})
	if err := o.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r := m.row("n1"); !strings.Contains(r.LastError, "Hermes refused Semper's key") || !strings.Contains(r.LastError, "Connect Hermes again in Settings") || strings.Contains(r.LastError, "Grok Bot") {
		t.Errorf("send error = %q", r.LastError)
	}
	if r := m.row("a1"); !strings.Contains(r.LastError, "Check in Hermes") || strings.Contains(r.LastError, "Grok Bot") {
		t.Errorf("answer error = %q", r.LastError)
	}
}

// settlingProvider answers and says which answers close on acceptance.
type settlingProvider struct{ answeringProvider }

func (p *settlingProvider) SettlesOnAccept(kind, action string) bool { return kind == "connect" }

func TestADraftGoesOutAsQueuedAndAGrantSettles(t *testing.T) {
	draft := json.RawMessage(`{"to":["a@example.com"],"body":"Hi\r\n"}`)
	body, _ := json.Marshal(engine.AnswerBody{InterruptID: "int_1", EntryID: "t1s1", AskKind: "email_draft", Action: "send_draft", Draft: draft, Platform: "email"})
	sendDraft := engine.OutboxRow{Nonce: "d1", Provider: "hermes", BotID: "b1", Kind: engine.OutboxAnswer, Body: body, State: engine.OutboxQueued}
	body, _ = json.Marshal(engine.AnswerBody{InterruptID: "int_2", EntryID: "t2s1", AskKind: "connect", Action: "approve", RequestID: "req-1"})
	grant := engine.OutboxRow{Nonce: "g1", Provider: "hermes", BotID: "b1", Kind: engine.OutboxAnswer, Body: body, State: engine.OutboxQueued}
	p := &settlingProvider{answeringProvider{answers: []error{nil, nil}}}
	m, _ := deliverAnswer(t, p, sendDraft, grant)
	var gotDraft provider.AnswerRequest
	for _, r := range p.got {
		if r.AskKind == "email_draft" {
			gotDraft = r
		}
	}
	if string(gotDraft.Draft) != string(draft) || gotDraft.Platform != "email" {
		t.Errorf("draft delivered as %s on %q, want it unchanged", gotDraft.Draft, gotDraft.Platform)
	}
	if m.row("d1").Settles || !m.row("g1").Settles {
		t.Errorf("settles: draft %v grant %v, want only the grant", m.row("d1").Settles, m.row("g1").Settles)
	}
}

// TestAChangeWhoseWordsWereLostIsStillAnAnswer: a change's no landed, so the
// answer is taken and the ask settles; the note says what became of the
// words. The answer carries its nonce, the words' message id (DECISIONS 167).
func TestAChangeWhoseWordsWereLostIsStillAnAnswer(t *testing.T) {
	body, _ := json.Marshal(engine.AnswerBody{InterruptID: "int_1", EntryID: "t1s1", AskKind: "connect", Action: provider.AnswerChange, Text: "Use Teams"})
	row := engine.OutboxRow{Nonce: "c1", Provider: "hermes", BotID: "b1", Kind: engine.OutboxAnswer, Body: body, State: engine.OutboxQueued}
	p := &settlingProvider{answeringProvider{answers: []error{&provider.WordsNotSent{Note: "Your words did not go. Send them from the thread."}}}}
	m, answered := deliverAnswer(t, p, row)
	r := m.row("c1")
	if r.Result != engine.SendAccepted || !r.Settles || r.Note != "Your words did not go. Send them from the thread." || fmt.Sprint(answered) != "[b1]" {
		t.Errorf("row = %+v, re-read %v; want taken, settled, with the note", r, answered)
	}
	if len(p.got) != 1 || p.got[0].Nonce != "c1" || p.got[0].Text != "Use Teams" {
		t.Errorf("answers = %+v, want the nonce and the words", p.got)
	}
}

// actingProvider plays the verbs.
type actingProvider struct {
	scriptedProvider
	ran   bool
	err   error
	calls []string
}

// call records one call; rows are delivered side by side.
func (p *actingProvider) call(c string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, c)
	return p.err
}

func (p *actingProvider) StopRun(_ context.Context, botID string) (bool, error) {
	return p.ran, p.call("stop:" + botID)
}

func (p *actingProvider) ActOnRoutine(_ context.Context, req provider.RoutineRequest) error {
	return p.call("routine:" + req.RoutineID + ":" + req.Action)
}

func queuedAction(nonce string, b engine.ActionBody) engine.OutboxRow {
	body, _ := json.Marshal(b)
	return engine.OutboxRow{Nonce: nonce, Provider: "hermes", BotID: "b1", Kind: engine.OutboxAction, Body: body, State: engine.OutboxQueued}
}

func TestVerbsAreDeliveredOnce(t *testing.T) {
	rows := []engine.OutboxRow{
		queuedAction("s1", engine.ActionBody{Verb: engine.CommandStop, RunID: "run_1"}),
		queuedAction("r1", engine.ActionBody{Verb: engine.CommandRoutine, RoutineID: "auto-1", Action: provider.RoutineRunNow}),
		queuedAction("t1", engine.ActionBody{Verb: engine.CommandRoutine, RoutineID: "auto-1", Action: provider.RoutinePause}),
	}
	p := &actingProvider{ran: false}
	m, answered := deliverAnswer(t, p, rows...)
	for _, r := range rows {
		if got := m.row(r.Nonce); got.Result != engine.SendAccepted {
			t.Errorf("%s: %+v, want accepted", r.Nonce, got)
		}
	}
	if m.row("s1").Note != "Nothing was running." {
		t.Errorf("stop note = %q", m.row("s1").Note)
	}
	if !slices.Contains(p.calls, "routine:auto-1:run_now") || !slices.Contains(p.calls, "routine:auto-1:pause") {
		t.Errorf("routine calls %v", p.calls)
	}
	if len(p.calls) != 3 || len(answered) != 3 {
		t.Errorf("calls %v, re-read %v", p.calls, answered)
	}
}

func TestAVerbIsNeverRetriedAndAMissingOneIsRefused(t *testing.T) {
	p := &actingProvider{err: errors.New("connection reset")}
	m, _ := deliverAnswer(t, p, queuedAction("s1", engine.ActionBody{Verb: engine.CommandStop}))
	if r := m.row("s1"); r.Result != engine.SendUnknown || len(p.calls) != 1 || !strings.Contains(r.LastError, "Check in Hermes") {
		t.Errorf("row %+v after %v", r, p.calls)
	}
	p = &actingProvider{err: fmt.Errorf("%w: this routine is off", provider.ErrRefused)}
	m, _ = deliverAnswer(t, p, queuedAction("r1", engine.ActionBody{Verb: engine.CommandRoutine, RoutineID: "auto-1", Action: provider.RoutineRunNow}))
	if r := m.row("r1"); r.Result != engine.SendRejected || !strings.Contains(r.LastError, "this routine is off") {
		t.Errorf("refused: %+v", r)
	}
	m, _ = deliverAnswer(t, &scriptedProvider{}, queuedAction("s2", engine.ActionBody{Verb: engine.CommandStop}))
	if r := m.row("s2"); r.Result != engine.SendRejected {
		t.Errorf("a provider without Stop: %+v, want rejected", r)
	}
	cut := queuedAction("s3", engine.ActionBody{Verb: engine.CommandStop})
	cut.State, cut.Attempts = engine.OutboxDelivering, 1
	p = &actingProvider{ran: true}
	m, _ = deliverAnswer(t, p, cut)
	if r := m.row("s3"); r.Result != engine.SendUnknown || len(p.calls) != 0 {
		t.Errorf("after a restart: %+v and %v, want unknown and no call", r, p.calls)
	}
}

type routineProvider struct {
	scriptedProvider
	results []error
	got     []provider.RoutineRequest
}

func (p *routineProvider) ActOnRoutine(_ context.Context, req provider.RoutineRequest) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.got = append(p.got, req)
	if len(p.results) == 0 {
		return errors.New("no scripted result")
	}
	err := p.results[0]
	p.results = p.results[1:]
	return err
}

// queuedRoutine is a routine action in the outbox: a verb of kind action
// (DECISIONS 089).
func queuedRoutine(nonce, action string) engine.OutboxRow {
	body, _ := json.Marshal(engine.ActionBody{Verb: engine.CommandRoutine, RoutineID: "depl_01nightly", Action: action})
	return engine.OutboxRow{Nonce: nonce, Provider: "claude", BotID: "agent_1", Kind: engine.OutboxAction, Body: body, State: engine.OutboxQueued}
}

func deliverRoutine(t *testing.T, p provider.Provider, rows ...engine.OutboxRow) (*memOutbox, []string) {
	t.Helper()
	m := &memOutbox{rows: map[string]engine.OutboxRow{}}
	for _, r := range rows {
		m.rows[r.Nonce] = r
	}
	var reread []string
	var mu sync.Mutex
	o := NewOutbox(OutboxOptions{Provider: p, Pending: m.pending, Save: m.save, Name: "Claude",
		Sleep:     func(context.Context, time.Duration) error { return nil },
		OnRoutine: func(botID string) { mu.Lock(); reread = append(reread, botID); mu.Unlock() }})
	if err := o.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	return m, reread
}

// TestARoutineActionIsDeliveredOnceAndTheRosterIsReRead: Run now goes to the
// provider once with the routine and the action, and the roster is read again
// so the change shows.
func TestARoutineActionIsDeliveredOnceAndTheRosterIsReRead(t *testing.T) {
	p := &routineProvider{results: []error{nil}}
	m, reread := deliverRoutine(t, p, queuedRoutine("r1", provider.RoutineRunNow))
	if r := m.row("r1"); r.State != engine.OutboxDone || r.Result != engine.SendAccepted {
		t.Errorf("row = %+v", r)
	}
	if len(p.got) != 1 || p.got[0] != (provider.RoutineRequest{BotID: "agent_1", RoutineID: "depl_01nightly", Action: provider.RoutineRunNow}) {
		t.Errorf("calls = %+v", p.got)
	}
	if fmt.Sprint(reread) != "[agent_1]" {
		t.Errorf("re-read = %v", reread)
	}
}

// TestAStopReadsTheRosterAgain: after Stop the roster is read at once, so the
// agent's light stops saying it works within seconds (DECISIONS 102).
func TestAStopReadsTheRosterAgain(t *testing.T) {
	p := &actingProvider{ran: true}
	_, reread := deliverRoutine(t, p, queuedAction("s1", engine.ActionBody{Verb: engine.CommandStop}))
	if fmt.Sprint(reread) != "[b1]" {
		t.Errorf("re-read = %v, want the roster once, for the stop", reread)
	}
}

// TestAnUnclearRoutineActionIsNeverRetried: a Run now whose answer is lost
// may have started a run, so it ends unknown and is never sent again, not
// even after a restart.
func TestAnUnclearRoutineActionIsNeverRetried(t *testing.T) {
	p := &routineProvider{results: []error{errors.New("connection reset"), nil}}
	m, _ := deliverRoutine(t, p, queuedRoutine("r1", provider.RoutineRunNow))
	if r := m.row("r1"); r.Result != engine.SendUnknown || len(p.got) != 1 || !strings.Contains(r.LastError, "Check in Claude before trying again") {
		t.Errorf("row = %+v after %d calls", r, len(p.got))
	}
	r := queuedRoutine("r2", provider.RoutinePause)
	r.State, r.Attempts = engine.OutboxDelivering, 1
	p = &routineProvider{results: []error{nil}}
	m, _ = deliverRoutine(t, p, r)
	if got := m.row("r2"); got.Result != engine.SendUnknown || len(p.got) != 0 {
		t.Errorf("restart: row %+v, %d calls", got, len(p.got))
	}
}

// TestARefusedRoutineActionKeepsTheReason, and a provider without routines
// refuses without a call.
func TestARefusedRoutineActionKeepsTheReason(t *testing.T) {
	p := &routineProvider{results: []error{fmt.Errorf("%w: Claude no longer has this deployment", provider.ErrRefused)}}
	m, reread := deliverRoutine(t, p, queuedRoutine("r1", provider.RoutinePause))
	if r := m.row("r1"); r.Result != engine.SendRejected || !strings.Contains(r.LastError, "no longer has this deployment") || len(reread) != 1 {
		t.Errorf("row = %+v, re-read %v", r, reread)
	}
	m, _ = deliverRoutine(t, &scriptedProvider{}, queuedRoutine("r2", provider.RoutineRunNow))
	if r := m.row("r2"); r.Result != engine.SendRejected || !strings.Contains(r.LastError, "this provider cannot do this") {
		t.Errorf("row = %+v", r)
	}
}

// Official mode (DECISIONS 175): with no webhook routine, Semper holds a
// message or an answer for the agent to pick up. Nothing went out, so it is
// never checked or sent again; an answer held closes its ask with a note.
func TestAHeldSendIsDoneAndNeverChecked(t *testing.T) {
	p := &scriptedProvider{sends: []answer{{provider.DeliveryHeld, nil}}}
	m, waits := deliver(t, p, queued("n1"))
	if r := m.row("n1"); r.State != engine.OutboxDone || r.Result != engine.SendHeld || r.LastError != "" {
		t.Errorf("row = %+v, want done and held", r)
	}
	if p.checked != 0 || len(waits) != 0 || len(p.sent) != 1 {
		t.Errorf("checked %d times, waited %v, sent %d; want one call and no check", p.checked, waits, len(p.sent))
	}
}

type alwaysSettles struct{ answeringProvider }

func (*alwaysSettles) SettlesOnAccept(string, string) bool { return true }

func TestAHeldAnswerSettlesWithANote(t *testing.T) {
	p := &alwaysSettles{answeringProvider{answers: []error{provider.ErrHeld}}}
	m, answered := deliverAnswer(t, p, queuedAnswer("a1"))
	r := m.row("a1")
	if r.State != engine.OutboxDone || r.Result != engine.SendAccepted || !r.Settles || r.Note != engine.NoteHeld {
		t.Errorf("row = %+v, want accepted, settled, with the held note", r)
	}
	if len(answered) != 1 {
		t.Errorf("re-read = %v", answered)
	}
}

// wakingProvider holds every word and wakes its agent (OpenAI dots,
// DECISIONS 201). Held notes what the outbox had recorded by then.
type wakingProvider struct {
	answeringProvider
	m    *memOutbox
	held []string // bot, then the row's result when Held was called
}

func (p *wakingProvider) Held(_ context.Context, botID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	results := ""
	p.m.mu.Lock()
	for _, r := range p.m.rows {
		results += r.Result + r.Note
	}
	p.m.mu.Unlock()
	p.held = append(p.held, botID+":"+results)
}

func TestAWakingProviderHearsOfHeldWordsOnlyAfterTheyAreKept(t *testing.T) {
	cases := []struct {
		name string
		p    func() *wakingProvider
		row  engine.OutboxRow
		want []string
	}{
		{"a held send", func() *wakingProvider {
			return &wakingProvider{answeringProvider: answeringProvider{scriptedProvider: scriptedProvider{sends: []answer{{provider.DeliveryHeld, nil}}}}}
		}, queued("n1"), []string{"b1:" + engine.SendHeld}},
		{"a held answer", func() *wakingProvider {
			return &wakingProvider{answeringProvider: answeringProvider{answers: []error{provider.ErrHeld}}}
		}, queuedAnswer("a1"), []string{"b1:" + engine.SendAccepted + engine.NoteHeld}},
		{"a send that went out wakes nobody", func() *wakingProvider {
			return &wakingProvider{answeringProvider: answeringProvider{scriptedProvider: scriptedProvider{sends: []answer{{provider.DeliveryAccepted, nil}}}}}
		}, queued("n2"), nil},
		{"an answer that went out wakes nobody", func() *wakingProvider {
			return &wakingProvider{answeringProvider: answeringProvider{answers: []error{nil}}}
		}, queuedAnswer("a2"), nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := c.p()
			p.m = &memOutbox{rows: map[string]engine.OutboxRow{c.row.Nonce: c.row}}
			o := NewOutbox(OutboxOptions{Provider: p, Pending: p.m.pending, Save: p.m.save, Name: "Hermes",
				Sleep: func(context.Context, time.Duration) error { return nil }, OnAnswered: func(string) {}})
			if err := o.Pass(context.Background()); err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(p.held) != fmt.Sprint(c.want) {
				t.Fatalf("held = %v, want %v", p.held, c.want)
			}
		})
	}
}
