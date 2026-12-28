package bots

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/semperbot/normalize"
)

// jobChat is the one chat the runs of a bot's job are in: by its schedule, or
// started by hand (DECISIONS 334, 370).
const jobChat = "schedule"

// Tick picks up open runs nobody works on, and starts the scheduled ones
// that are due (DECISIONS 344). It goes by the
// clock on the wall, so a time the computer slept through is seen when it wakes.
func (rt *Runtime) Tick(ctx context.Context) error {
	if err := rt.pickUp(ctx); err != nil {
		return err
	}
	list, err := botsOf(ctx, rt.st.r)
	if err != nil {
		return err
	}
	now := rt.o.Now()
	for _, b := range list {
		if b.Schedule == "" || b.Paused || b.Archived {
			continue
		}
		s, loc := b.cron()
		if s == nil {
			continue
		}
		due := s.Prev(now.Add(time.Second), loc)
		if due.IsZero() || due.After(now) || !due.After(b.LastDueAt) {
			continue
		}
		if err := rt.fire(ctx, b, due, byHand{}); err != nil {
			rt.o.Logger.Warn("semper bots: a scheduled run did not start", "bot", b.ID, "err", err)
		}
	}
	return nil
}

// byHand is how the person started a run: with Run now, or with words sent to
// the bot (DoJob). Empty, its schedule did.
type byHand struct {
	click bool
	said  string // the words
	nonce string // of the send that brought them
}

// fire starts one run of a bot's job. due is its scheduled time. While the
// last run still works or waits, none starts, and the chat or the refusal
// says why.
func (rt *Runtime) fire(ctx context.Context, b Bot, due time.Time, hand byHand) error {
	now := rt.o.Now()
	set, noModel := rt.begin(ctx, b)
	if hand.click && noModel != nil {
		return noModel
	}
	var id string
	err := rt.change(ctx, func(t *txn) error {
		if dup, err := hasNonce(t.ctx, t.tx, hand.nonce); err != nil || dup {
			return err
		}
		b, err := botOf(t.ctx, t.tx, b.ID)
		if err != nil {
			return err
		}
		if b.Archived {
			if hand.click {
				return errArchived
			}
			return nil
		}
		if !hand.click {
			if !due.After(b.LastDueAt) {
				return nil
			}
			b.LastDueAt = due
			if err := t.saveBot(b); err != nil {
				return err
			}
			if now.Sub(due) > CatchUp {
				return nil // yesterday's brief is noise
			}
		}
		last, ok, err := latest(t.ctx, t.tx, b.ID, jobChat)
		if err != nil {
			return err
		}
		if ok && last.State != idle {
			why := "the last one still works"
			if last.State == waiting {
				why = "the last one waits for you"
			}
			if hand.click {
				return provider.Refused("It did not start: " + why + ".")
			}
			_, err := t.add(last, normalize.Entry{Kind: normalize.KindNote, Text: fmt.Sprintf("The run due %s did not start: %s.", clock(due, rt.zone(b)), why)})
			return err
		}
		report, at, err := lastReport(t, b.ID)
		if err != nil {
			return err
		}
		s := rt.session(t, b, set, jobChat, ScheduleName, true)
		text, from := "Its schedule started this run.", normalize.FromSchedule
		switch {
		case hand.said != "":
			text, from = hand.said, normalize.FromPerson
		case hand.click:
			text = "You started this run."
		case now.Sub(due) > lateAfter:
			text = fmt.Sprintf("Its schedule started this run, due %s. It is late: this computer was asleep, or Semper was not running.", clock(due, rt.zone(b)))
		}
		s.Said = []word{{Kind: wordStart, Text: startOfRun(due, now, rt.zone(b), hand.click, report, at)}}
		if ok {
			// What the last run could not hand to the model is not lost with it.
			rest := slices.DeleteFunc(rt.left(last, maxRecapPart), func(w word) bool { return w.Kind == wordStart })
			for i := range rest {
				if noModel == nil { // else it waits as it is for the model that comes
					rest[i] = rest[i].handedTo(set)
				}
			}
			if slices.ContainsFunc(rest, func(w word) bool { return w.Kind == "" }) {
				i := slices.IndexFunc(rest, func(w word) bool { return w.Kind == "" })
				rest = slices.Insert(rest, i, word{Kind: wordStart, Text: "The person wrote this before the run began, and you have not answered it yet:"})
			}
			s.Said = append(s.Said, rest...)
		}
		s.State = working
		if noModel != nil {
			s.State = idle
		}
		if err := t.newSession(s); err != nil {
			return err
		}
		if _, err := t.add(s, normalize.Entry{Kind: normalize.KindMessage, From: from, Text: text, Nonce: hand.nonce}); err != nil {
			return err
		}
		if noModel != nil {
			return rt.failNow(t, &s, noModel.Error())
		}
		id = s.ID
		return nil
	})
	if err == nil && id != "" {
		rt.kick(id)
	}
	return err
}

func (rt *Runtime) zone(b Bot) *time.Location {
	if _, loc := b.cron(); loc != nil {
		return loc
	}
	return rt.o.Zone
}

// lastReport is the last thing a scheduled run ended with.
func lastReport(t *txn, botID string) (string, time.Time, error) {
	list, err := rowsOf(t.ctx, t.tx, scanEntry, `SELECT rev, body FROM semper_bot_entries WHERE bot_id = ? AND json_extract(body, '$.chat.id') = ?
		AND json_extract(body, '$.kind') = 'message' AND json_extract(body, '$.end') = 'done' ORDER BY rev DESC LIMIT 1`, botID, jobChat)
	if err != nil || len(list) == 0 {
		return "", time.Time{}, err
	}
	return list[0].Entry.Text, time.UnixMilli(list[0].Entry.AtMS), nil
}

// ActOnRoutine starts, pauses or resumes a bot's schedule.
func (rt *Runtime) ActOnRoutine(ctx context.Context, req provider.RoutineRequest) error {
	b, err := botOf(ctx, rt.st.r, req.BotID)
	if err != nil {
		return err
	}
	if b.Archived || b.Schedule == "" || req.RoutineID != ScheduleID {
		return provider.Refused("This bot has no schedule.")
	}
	if req.Action == provider.RoutineRunNow {
		return rt.fire(ctx, b, rt.o.Now(), byHand{click: true})
	}
	pause := req.Action == provider.RoutinePause
	if !pause && req.Action != provider.RoutineResume {
		return provider.Refused("Semper can only run, pause or resume this.")
	}
	return rt.change(ctx, func(t *txn) error {
		b, err := botOf(t.ctx, t.tx, req.BotID)
		if err != nil {
			return err
		}
		if b.Paused == pause {
			return nil
		}
		b.Paused = pause
		b.Version++
		b.UpdatedAt = t.now
		b.LastDueAt = t.now // what came due while it was paused stays skipped
		return t.saveBot(b)
	})
}
