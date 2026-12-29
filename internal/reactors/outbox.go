package reactors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/secrets"
)

// OutboxOptions configures the outbox reactor.
type OutboxOptions struct {
	Provider provider.Provider
	// Pending reads the rows not finished yet (engine.PendingOutbox).
	Pending func(ctx context.Context) ([]engine.OutboxRow, error)
	// Save stores a delivery step through the writer (engine.Writer.UpdateOutbox).
	Save func(ctx context.Context, r engine.OutboxRow, result string) error
	// Sleep waits between status checks. Default: a timer that ctx can cut short.
	Sleep func(ctx context.Context, d time.Duration) error
	// Checks are the waits before each status check. Default 2 s, 5 s, 15 s.
	Checks []time.Duration
	// MaxTries is how many times one nonce may be sent. Default 3.
	MaxTries int
	Logger   *slog.Logger
	// OnAnswered runs after a provider took an answer, so the agent is re-read
	// at once and the answer shows up (poller.Recheck).
	OnAnswered func(botID string)
	// OnRoutine runs after a routine action or a Stop ended, so the roster is
	// read again at once and the change shows (poller.RefreshRoster).
	OnRoutine func(botID string)

	// Typed holds what a person typed into a sign-in or a secret, from the
	// API to the one call, under the row's nonce. nil: such
	// answers are refused, and nothing is sent.
	Typed *secrets.Handoff

	// Files reads a file a send carries from the attachments folder, by id
	// (DECISIONS 133). nil: a send with files is refused, and nothing is sent.
	Files func(id string) ([]byte, error)

	// Name is the provider in the lines the outbox writes. Default: its id.
	Name string
	// AuthLost says the provider stopped accepting Semper's credentials, and
	// ReAuth what to do about it. Defaults: "<Name> sign-in expired",
	// "Sign in again".
	AuthLost, ReAuth string
}

// Outbox delivers queued sends (ARCHITECTURE 10). It sends with the stored
// nonce, and when the outcome is unknown it asks for the status before doing
// anything else. It resends only when the provider says the prompt never
// arrived, with the same nonce, at most MaxTries times. Never twice blind.
type Outbox struct {
	opt  OutboxOptions
	wake chan struct{}

	mu       sync.Mutex
	inflight map[string]<-chan struct{}
	all      sync.WaitGroup
}

// NewOutbox returns the reactor. Call Run to start it.
func NewOutbox(o OutboxOptions) *Outbox {
	if o.Sleep == nil {
		o.Sleep = sleep
	}
	if o.Checks == nil {
		o.Checks = []time.Duration{2 * time.Second, 5 * time.Second, 15 * time.Second}
	}
	if o.MaxTries == 0 {
		o.MaxTries = 3
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.OnAnswered == nil {
		o.OnAnswered = func(string) {}
	}
	if o.OnRoutine == nil {
		o.OnRoutine = func(string) {}
	}
	if o.Name == "" {
		o.Name = string(o.Provider.ID())
	}
	if o.AuthLost == "" {
		o.AuthLost = o.Name + " sign-in expired"
	}
	if o.ReAuth == "" {
		o.ReAuth = "Sign in again"
	}
	return &Outbox{opt: o, wake: make(chan struct{}, 1), inflight: map[string]<-chan struct{}{}}
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Wake makes Run look for new rows now.
func (o *Outbox) Wake() {
	select {
	case o.wake <- struct{}{}:
	default:
	}
}

// Run delivers until ctx ends. Each row gets its own goroutine, so a send
// waiting on status checks does not hold up the others.
func (o *Outbox) Run(ctx context.Context) {
	defer o.all.Wait()
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		if _, err := o.start(ctx); err != nil && ctx.Err() == nil {
			o.opt.Logger.Warn("could not read the outbox", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-o.wake:
		case <-tick.C:
		}
	}
}

// Pass delivers every pending row once and waits for all of them (tests).
func (o *Outbox) Pass(ctx context.Context) error {
	wg, err := o.start(ctx)
	wg.Wait()
	return err
}

func (o *Outbox) start(ctx context.Context) (*sync.WaitGroup, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	// Retire workers only before reading the queue. A worker that finishes
	// during the read may still appear as queued in this snapshot.
	for nonce, done := range o.inflight {
		select {
		case <-done:
			delete(o.inflight, nonce)
		default:
		}
	}

	var wg sync.WaitGroup
	rows, err := o.opt.Pending(ctx)
	if err != nil {
		return &wg, err
	}
	for _, r := range rows {
		if o.inflight[r.Nonce] != nil {
			continue
		}
		done := make(chan struct{})
		o.inflight[r.Nonce] = done
		wg.Add(1)
		o.all.Add(1)
		go func(r engine.OutboxRow) {
			defer o.all.Done()
			defer wg.Done()
			defer close(done)
			o.deliver(ctx, r)
		}(r)
	}
	return &wg, nil
}

// delivery is one row on its way.
type delivery struct {
	o     *Outbox
	r     engine.OutboxRow
	req   provider.SendRequest
	files []fact.Attachment // the send's files, read into req on the first send
}

func (o *Outbox) deliver(ctx context.Context, r engine.OutboxRow) {
	d := &delivery{o: o, r: r}
	switch r.Kind {
	case engine.OutboxAnswer:
		d.answer(ctx)
		return
	case engine.OutboxAction:
		d.act(ctx)
		return
	}
	var body engine.SendBody
	if r.Kind != engine.CommandSend || json.Unmarshal(r.Body, &body) != nil {
		d.finish(ctx, engine.SendRejected, "Semper cannot deliver this command. It was not sent.")
		return
	}
	d.req = provider.SendRequest{BotID: r.BotID, Text: body.Text, Nonce: r.Nonce, ReplyToID: body.ReplyToID, ChatID: body.ChatID}
	d.files = body.Attachments
	if r.State == engine.OutboxQueued && !d.send(ctx) {
		return
	}
	d.check(ctx) // a delivery cut short by a restart is checked before anything else
}

// send calls the provider once. It reports whether the outcome is unknown and
// must be checked.
func (d *delivery) send(ctx context.Context) bool {
	if !d.readFiles(ctx) {
		return false
	}
	d.r.State = engine.OutboxDelivering
	d.r.Attempts++
	if !d.save(ctx, "") {
		return false
	}
	res, err := d.o.opt.Provider.Send(ctx, d.req)
	return d.settle(ctx, res, err)
}

// readFiles reads the send's files once, just before they go. A file that is
// gone (swept, or the folder emptied) ends the send as refused: nothing was
// sent, and the person attaches it again.
func (d *delivery) readFiles(ctx context.Context) bool {
	if len(d.files) == 0 || len(d.req.Attachments) == len(d.files) {
		return true
	}
	if d.o.opt.Files == nil {
		d.finish(ctx, engine.SendRejected, "This Semper cannot send files yet, so the message was not sent.")
		return false
	}
	out := make([]provider.Attachment, 0, len(d.files))
	for _, f := range d.files {
		data, err := d.o.opt.Files(f.ID)
		if err != nil {
			name := f.Name
			if name == "" {
				name = "a file it carried"
			}
			d.o.opt.Logger.Warn("a file for a send is gone", "nonce", d.r.Nonce, "file", f.ID, "err", err)
			d.finish(ctx, engine.SendRejected, "Semper no longer has "+name+" on this computer, so the message was not sent. Attach it again.")
			return false
		}
		out = append(out, provider.Attachment{Attachment: f, Data: data})
	}
	d.req.Attachments = out
	return true
}

// settle records a known outcome. It reports whether the outcome is unknown.
func (d *delivery) settle(ctx context.Context, res provider.Delivery, err error) bool {
	switch {
	case res == provider.DeliveryAccepted || res == provider.DeliveryPending:
		d.finish(ctx, engine.SendAccepted, "")
		return false
	case res == provider.DeliveryHeld:
		if d.finish(ctx, engine.SendHeld, "") { // nothing went out: never checked or sent again
			d.held(ctx)
		}
		return false
	case res == provider.DeliveryRejected:
		d.finish(ctx, engine.SendRejected, message(err, d.o.opt.Name+" refused the prompt."))
		return false
	case errors.Is(err, provider.ErrAuthExpired):
		// Refused before the provider read the prompt.
		d.finish(ctx, engine.SendRejected, d.o.opt.AuthLost+", so the prompt was not sent. "+d.o.opt.ReAuth+", then send it again.")
		return false
	case ctx.Err() != nil:
		return false // stopping: the row stays as it is and is checked on the next start
	}
	d.r.State = engine.OutboxChecking
	d.r.LastError = message(err, "")
	return d.save(ctx, "")
}

// check asks for the status after each wait, resending only when the prompt
// never arrived.
func (d *delivery) check(ctx context.Context) {
	for _, wait := range d.o.opt.Checks {
		if d.o.opt.Sleep(ctx, wait) != nil {
			return
		}
		res, err := d.o.opt.Provider.SendStatus(ctx, d.r.BotID, d.r.Nonce)
		switch res {
		case provider.DeliveryAccepted, provider.DeliveryPending, provider.DeliveryRejected:
			d.settle(ctx, res, err)
			return
		case provider.DeliveryNotFound:
			if d.r.Attempts >= d.o.opt.MaxTries {
				d.finish(ctx, engine.SendRejected, fmt.Sprintf("%s did not take the prompt after %d tries. Try again later.", d.o.opt.Name, d.r.Attempts))
				return
			}
			if !d.send(ctx) {
				return
			}
		}
		if ctx.Err() != nil {
			return
		}
	}
	d.finish(ctx, engine.SendUnknown, "Semper could not confirm the send. Look at the thread before sending it again.")
}

// finish records the outcome. It reports whether it was saved.
func (d *delivery) finish(ctx context.Context, result, errText string) bool {
	d.r.State = engine.OutboxDone
	if result != engine.SendAccepted && result != engine.SendHeld {
		d.r.State = engine.OutboxFailed
	}
	d.r.LastError = errText
	return d.save(ctx, result)
}

// held tells a provider that wakes its agents that words now wait for one,
// after they were recorded (provider.HeldWaker).
func (d *delivery) held(ctx context.Context) {
	if w, ok := d.o.opt.Provider.(provider.HeldWaker); ok {
		w.Held(ctx, d.r.BotID)
	}
}

func (d *delivery) save(ctx context.Context, result string) bool {
	if err := d.o.opt.Save(ctx, d.r, result); err != nil {
		if ctx.Err() == nil {
			d.o.opt.Logger.Warn("could not save a delivery step", "nonce", d.r.Nonce, "err", err)
		}
		return false
	}
	return true
}

func message(err error, fallback string) string {
	if err == nil {
		return fallback
	}
	return err.Error()
}

// answer delivers one answer. Unlike a send there is no status to ask for, so
// an unclear outcome is never retried: it ends as unknown and the person
// checks in the provider's app. A refusal changed nothing and says why.
func (d *delivery) answer(ctx context.Context) {
	// Typed values for this row go nowhere else: whatever happens below,
	// none stays behind.
	defer func() {
		if d.o.opt.Typed != nil {
			d.o.opt.Typed.Drop(d.r.Nonce)
		}
	}()
	var b engine.AnswerBody
	if json.Unmarshal(d.r.Body, &b) != nil {
		d.finish(ctx, engine.SendRejected, "Semper cannot read this answer. It was not sent.")
		return
	}
	answerer, ok := d.o.opt.Provider.(provider.Answerer)
	if !ok {
		d.finish(ctx, engine.SendRejected, "Semper cannot answer asks for this provider yet. Answer it in its app.")
		return
	}
	if provider.Typed(b.Action) {
		d.typed(ctx, answerer, b)
		return
	}
	if d.r.State != engine.OutboxQueued { // cut short by a restart: it may have landed
		d.finish(ctx, engine.SendUnknown, "Semper stopped while sending this answer. Check in "+d.o.opt.Name+" before answering again.")
		return
	}
	d.r.State = engine.OutboxDelivering
	d.r.Attempts++
	if !d.save(ctx, "") {
		return
	}
	err := answerer.AnswerAsk(ctx, provider.AnswerRequest{BotID: d.r.BotID, EntryID: b.EntryID, AskKind: b.AskKind, Action: b.Action,
		Values: b.Values, Steps: b.Steps, Text: b.Text, RunID: b.RunID, RequestID: b.RequestID, Generation: b.Generation, Draft: b.Draft, Platform: b.Platform,
		ShownSignature: b.ShownSignature, Nonce: d.r.Nonce})
	if errors.Is(err, provider.ErrHeld) {
		// Kept in Semper for the agent to pick up (DECISIONS 175): taken, not sent.
		d.r.Note, err = engine.NoteHeld, nil
	}
	var lost *provider.WordsNotSent
	switch {
	case err == nil, errors.As(err, &lost):
		if s, ok := d.o.opt.Provider.(provider.Settler); ok {
			d.r.Settles = s.SettlesOnAccept(b.AskKind, b.Action) // no read shows it (DECISIONS 081)
		}
		if lost != nil { // the no landed; only the words after it are in doubt (DECISIONS 167)
			d.r.Note = lost.Note
		}
		saved := d.finish(ctx, engine.SendAccepted, "")
		d.o.opt.OnAnswered(d.r.BotID)
		if saved && d.r.Note == engine.NoteHeld {
			d.held(ctx)
		}
	case errors.Is(err, provider.ErrAskGone):
		// The provider no longer has the ask: nothing changed, and nothing
		// can answer it now, so it leaves Needs you (DECISIONS 286).
		d.r.Gone = true
		d.finish(ctx, engine.SendRejected, err.Error())
	case errors.Is(err, provider.ErrRefused), errors.Is(err, provider.ErrNotImplemented):
		d.finish(ctx, engine.SendRejected, err.Error())
	case errors.Is(err, provider.ErrAuthExpired):
		d.finish(ctx, engine.SendRejected, d.o.opt.AuthLost+", so the answer was not sent. "+d.o.opt.ReAuth+", then answer again.")
	case ctx.Err() != nil:
		// Stopping: the row stays delivering and ends as unknown on the next start.
	default:
		d.finish(ctx, engine.SendUnknown, "Semper could not confirm the answer. Check in "+d.o.opt.Name+" before answering again.")
	}
}

// typed delivers a sign-in or a secret. The values come from
// the hand-off, taken once, and go into the one call; the row never holds
// them. With no values (Semper restarted, or they waited too long) nothing
// is sent. An unclear outcome is never sent again: the values are gone, and
// the person checks in the provider's app. Every line the provider sent back
// is scrubbed of what was typed.
func (d *delivery) typed(ctx context.Context, answerer provider.Answerer, b engine.AnswerBody) {
	var values map[string]string
	ok := false
	if d.o.opt.Typed != nil {
		values, ok = d.o.opt.Typed.Take(d.r.Nonce)
	}
	defer clear(values)
	name := d.o.opt.Name
	unknown := "Semper does not know if " + name + " got it. Check in " + name + "."
	if d.r.State != engine.OutboxQueued { // cut short by a restart: it may have landed
		d.finish(ctx, engine.SendUnknown, unknown)
		return
	}
	if !ok {
		d.finish(ctx, engine.SendRejected, "Semper keeps no copy of what you typed, and it was gone before it could go to "+name+". Nothing was sent. Type it again.")
		return
	}
	d.r.State = engine.OutboxDelivering
	d.r.Attempts++
	if !d.save(ctx, "") {
		return
	}
	err := answerer.AnswerAsk(ctx, provider.AnswerRequest{BotID: d.r.BotID, EntryID: b.EntryID, AskKind: b.AskKind, Action: b.Action,
		RequestID: b.RequestID, Form: values, SaveInProvider: b.SaveInProvider})
	typed := make([]string, 0, len(values))
	for _, v := range values {
		typed = append(typed, v)
	}
	scrub := func(err error, fallback string) string { return secrets.ScrubTyped(err.Error(), fallback, typed...) }
	switch {
	case err == nil:
		d.finish(ctx, engine.SendAccepted, "") // the ask closes when a read shows it
		d.o.opt.OnAnswered(d.r.BotID)
	case errors.Is(err, provider.ErrRefused), errors.Is(err, provider.ErrNotImplemented):
		d.finish(ctx, engine.SendRejected, scrub(err, name+" refused it. Nothing changed."))
	case errors.Is(err, provider.ErrAuthExpired):
		d.finish(ctx, engine.SendRejected, d.o.opt.AuthLost+", so nothing was sent. "+d.o.opt.ReAuth+", then type it again.")
	case ctx.Err() != nil:
		// Stopping: the row stays delivering and ends as unknown on the next start.
	default:
		d.finish(ctx, engine.SendUnknown, unknown)
	}
}

// errNoVerb means the provider has no such verb.
var errNoVerb = fmt.Errorf("%w: this provider cannot do this", provider.ErrNotImplemented)

// act delivers one verb: Stop, or Run now, Pause or Resume on a routine.
// Like an answer, there is no status to ask for, and Run now has no idempotency key, so an unclear outcome is
// never retried: it ends as unknown and the person checks in the provider's
// app.
func (d *delivery) act(ctx context.Context) {
	var b engine.ActionBody
	if json.Unmarshal(d.r.Body, &b) != nil {
		d.finish(ctx, engine.SendRejected, "Semper cannot read this action. It was not sent.")
		return
	}
	if d.r.State != engine.OutboxQueued { // cut short by a restart: it may have landed
		d.finish(ctx, engine.SendUnknown, "Semper stopped while sending this. Check in "+d.o.opt.Name+" before trying again.")
		return
	}
	d.r.State = engine.OutboxDelivering
	d.r.Attempts++
	if !d.save(ctx, "") {
		return
	}
	p, bot := d.o.opt.Provider, d.r.BotID
	err := errNoVerb
	switch b.Verb {
	case engine.CommandStop:
		if s, ok := p.(provider.Stopper); ok {
			var ran bool
			if ran, err = s.StopRun(ctx, bot); err == nil && !ran {
				d.r.Note = "Nothing was running."
			}
		}
	case engine.CommandRoutine:
		if a, ok := p.(provider.RoutineActor); ok {
			err = a.ActOnRoutine(ctx, provider.RoutineRequest{BotID: bot, RoutineID: b.RoutineID, Action: b.Action})
		}
	}
	switch {
	case err == nil:
		d.finish(ctx, engine.SendAccepted, "")
		d.o.opt.OnAnswered(bot)
	case errors.Is(err, provider.ErrRefused), errors.Is(err, provider.ErrNotImplemented):
		d.finish(ctx, engine.SendRejected, err.Error())
	case errors.Is(err, provider.ErrAuthExpired):
		d.finish(ctx, engine.SendRejected, d.o.opt.AuthLost+", so it was not sent. "+d.o.opt.ReAuth+", then try again.")
	case ctx.Err() != nil:
		return // stopping: the row stays delivering and ends as unknown on the next start
	default:
		d.finish(ctx, engine.SendUnknown, "Semper could not confirm that "+d.o.opt.Name+" took it. Check in "+d.o.opt.Name+" before trying again.")
	}
	if b.Verb == engine.CommandRoutine || b.Verb == engine.CommandStop {
		d.o.opt.OnRoutine(bot) // read the roster again, so the routine's new state, or the agent stopped, shows
	}
}
