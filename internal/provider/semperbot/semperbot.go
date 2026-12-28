// Package semperbot is the provider adapter of Semper's own bots (DECISIONS
// 339, 343). It is to internal/bots what every adapter is to its provider's
// service: it lists the bots, reads their new entries, and passes on what the
// person writes, answers and clicks. It never writes to the store.
package semperbot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/dalton-hq/semper/internal/bots"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// ID is the provider's id.
const ID provider.ID = "semper"

// maxRead is the most entries one read returns: they are on this computer.
const maxRead = 1000

// Adapter is Semper's own bots as a provider.
type Adapter struct{ rt *bots.Runtime }

var (
	_ provider.Provider     = (*Adapter)(nil)
	_ provider.Answerer     = (*Adapter)(nil)
	_ provider.Stopper      = (*Adapter)(nil)
	_ provider.RoutineActor = (*Adapter)(nil)
	_ provider.Follower     = (*Adapter)(nil)
)

// New returns the adapter over a runtime.
func New(rt *bots.Runtime) *Adapter { return &Adapter{rt: rt} }

func (a *Adapter) ID() provider.ID { return ID }

// Capabilities says which files the bots take by the model they think with
// now, which the person can change at any time.
func (a *Adapter) Capabilities() provider.Capabilities {
	return provider.Capabilities{ListBots: true, ReadHistory: true, Send: true, Approvals: true, LiveStatus: true, Routines: true, Usage: true,
		AskReplies: true, Replies: true, Stop: true,
		Asks: map[string][]string{
			fact.AskChoice:     {provider.AnswerChoose, provider.AnswerCustom, provider.AnswerSkip},
			fact.AskPermission: {provider.AnswerApprove, provider.AnswerDeny, provider.AnswerChange},
		},
		Attach: a.rt.Takes()}
}

// Connect checks nothing: the bots run in this process.
func (a *Adapter) Connect(context.Context) error { return nil }

// ListBots is every bot that is not archived. An archived one's chats stay.
func (a *Adapter) ListBots(ctx context.Context) ([]provider.Bot, error) {
	list, err := a.rt.List(ctx)
	if err != nil {
		return nil, unavailable(err)
	}
	out := make([]provider.Bot, 0, len(list))
	for _, s := range list {
		if !s.Archived {
			out = append(out, bot(s))
		}
	}
	return out, nil
}

func bot(s bots.Status) provider.Bot {
	raw, _ := json.Marshal(map[string]any{"id": s.ID, "version": s.Version, "newest": s.NewestEntry})
	b := provider.Bot{ID: s.ID, Name: s.Name, Title: "Semper bot", Description: s.Job, Running: s.Working, AwaitingUser: s.Waiting, Activity: s.Doing,
		NewestEntryID: s.NewestEntry, LastActivityAt: s.LastAt, Raw: raw}
	if s.Schedule == "" {
		return b
	}
	r := provider.Routine{ID: bots.ScheduleID, Name: bots.ScheduleName, Schedule: s.Schedule, TimeZone: s.TimeZone, State: provider.RoutineActive,
		Actions: []string{provider.RoutineRunNow, provider.RoutinePause}}
	if s.Paused {
		r.State, r.Actions = provider.RoutinePaused, []string{provider.RoutineRunNow, provider.RoutineResume}
	}
	if at := s.NextRunAt; !at.IsZero() {
		r.NextRunAt = &at
	}
	for _, run := range s.Runs {
		r.Runs = append(r.Runs, provider.RoutineRun{ID: run.SessionID, At: run.At, State: provider.RunStarted, SessionID: run.SessionID})
	}
	b.Routines = []provider.Routine{r}
	return b
}

// Fetch reads what is new since the cursor: an entry's rev only grows, and
// an entry that changed has a new one, so nothing is missed.
func (a *Adapter) Fetch(ctx context.Context, botID string, cur provider.Cursor, opt provider.FetchOptions) (provider.Page, error) {
	after := int64(0)
	if cur.LastSeq != nil {
		after = *cur.LastSeq
	}
	list, err := a.rt.Entries(ctx, botID, after, maxRead, opt.EnsureIDs)
	if err != nil {
		return provider.Page{}, unavailable(err)
	}
	page := provider.Page{Next: cur}
	for _, e := range list {
		seq := e.Rev
		page.Entries = append(page.Entries, provider.RawEntry{Provider: ID, BotID: botID, EntryID: e.ID, Seq: &seq, JSON: e.Body})
		if seq > after {
			page.Next = provider.Cursor{LastEntryID: e.ID, LastSeq: &seq}
		}
	}
	return page, nil
}

// Send gives the bot the person's words and files. The nonce is kept with
// them, so the same send is taken once. The files are in Semper's folder
// already, where the runtime reads them by their ids each time the model needs them.
func (a *Adapter) Send(ctx context.Context, req provider.SendRequest) (provider.Delivery, error) {
	files := make([]fact.Attachment, len(req.Attachments))
	for i, f := range req.Attachments {
		files[i] = f.Attachment
	}
	err := a.rt.Say(ctx, req.BotID, req.ChatID, req.Text, req.ReplyToID, req.Nonce, files...)
	switch {
	case err == nil:
		return provider.DeliveryAccepted, nil
	case errors.Is(err, provider.ErrRefused):
		return provider.DeliveryRejected, err
	}
	return provider.DeliveryUnknown, err
}

func (a *Adapter) SendStatus(ctx context.Context, _, nonce string) (provider.Delivery, error) {
	ok, err := a.rt.Has(ctx, nonce)
	switch {
	case err != nil:
		return provider.DeliveryUnknown, unavailable(err)
	case ok:
		return provider.DeliveryAccepted, nil
	}
	return provider.DeliveryNotFound, nil
}

// AnswerAsk settles a question or an approval, once.
func (a *Adapter) AnswerAsk(ctx context.Context, req provider.AnswerRequest) error {
	return a.rt.Answer(ctx, req)
}

// StopRun ends what the bot does now.
func (a *Adapter) StopRun(ctx context.Context, botID string) (bool, error) {
	return a.rt.Stop(ctx, botID)
}

// ActOnRoutine runs, pauses or resumes the bot's schedule.
func (a *Adapter) ActOnRoutine(ctx context.Context, req provider.RoutineRequest) error {
	return a.rt.ActOnRoutine(ctx, req)
}

// Follow says which bot has something new, at most every quarter second a bot.
func (a *Adapter) Follow(ctx context.Context, changed func(botID string)) {
	const gap = 250 * time.Millisecond
	news := make(chan string, 256)
	a.rt.OnChange(func(id string) {
		select {
		case news <- id:
		case <-ctx.Done():
		default: // the poller reads every bot on its own cadence too
		}
	})
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-news:
			seen := map[string]bool{id: true}
			timer := time.NewTimer(gap)
			for more := true; more; {
				select {
				case id := <-news:
					seen[id] = true
				case <-timer.C:
					more = false
				case <-ctx.Done():
					timer.Stop()
					return
				}
			}
			for id := range seen {
				changed(id)
			}
		}
	}
}

func unavailable(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, provider.ErrRefused) {
		return err
	}
	return fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
}
