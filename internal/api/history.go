package api

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

// Approval history (DECISIONS 207): what the person did, read from the
// input log. Every answer, dismissal, Not now, stop, send and routine action
// is a command input already, with its time, its agent, where it came from
// and what was shown; its delivery's end is an outbox input. Read only.

const (
	historyPage    = 50
	historyMaxPage = 200
	// historyScan is the most commands one call reads looking for matches;
	// a search past it carries on from where it stopped.
	historyScan = 2000
	// historyShown is the longest "shown" text one entry carries.
	historyShown = 300
)

var historyKindOf = map[string]semperv1.HistoryKind{
	engine.CommandAnswer:  semperv1.HistoryKind_HISTORY_KIND_ANSWER,
	engine.CommandDismiss: semperv1.HistoryKind_HISTORY_KIND_DISMISS,
	engine.CommandSnooze:  semperv1.HistoryKind_HISTORY_KIND_SNOOZE,
	engine.CommandStop:    semperv1.HistoryKind_HISTORY_KIND_STOP,
	engine.CommandSend:    semperv1.HistoryKind_HISTORY_KIND_SEND,
	engine.CommandRoutine: semperv1.HistoryKind_HISTORY_KIND_ROUTINE,
}

var commandOfHistory = map[semperv1.HistoryKind]string{}

func init() {
	for k, v := range historyKindOf {
		commandOfHistory[v] = k
	}
}

// ListHistory lists what the person did, newest first.
func (s *Service) ListHistory(ctx context.Context, req *connect.Request[semperv1.ListHistoryRequest]) (*connect.Response[semperv1.ListHistoryResponse], error) {
	m := req.Msg
	limit := int(m.Limit)
	switch {
	case limit == 0:
		limit = historyPage
	case limit < 0 || limit > historyMaxPage:
		return nil, invalid(fmt.Sprintf("ask for 1 to %d entries", historyMaxPage))
	}
	f := engine.CommandFilter{BeforeSeq: m.BeforeSeq, Limit: historyMaxPage}
	for _, k := range m.Kinds {
		c, ok := commandOfHistory[k]
		if !ok {
			return nil, invalid("not a kind of history entry")
		}
		f.Kinds = append(f.Kinds, c)
	}
	if len(f.Kinds) == 0 {
		f.Kinds = engine.HistoryKinds
	}
	if m.BotKey != "" {
		p, botID, ok := SplitBotKey(m.BotKey)
		if !ok {
			return nil, invalid("bot_key must be provider:bot id")
		}
		f.Provider, f.BotID = p, botID
	}
	words := strings.Fields(strings.ToLower(m.Query))

	q := steady{s.opt.Reader}
	h := historian{s: s, q: q, names: map[string]string{}}
	out := &semperv1.ListHistoryResponse{}
	scanned := 0
	for {
		rows, err := engine.Commands(ctx, q, f)
		if err != nil {
			return nil, internal("history", err)
		}
		for _, r := range rows {
			scanned++
			f.BeforeSeq = r.Seq
			e := h.entry(ctx, r)
			if !matches(e, r.Command, words) {
				continue
			}
			out.Entries = append(out.Entries, e)
			if len(out.Entries) == limit {
				out.NextBeforeSeq = r.Seq
				return connect.NewResponse(out), nil
			}
		}
		if len(rows) < f.Limit {
			return connect.NewResponse(out), nil // the start of the log
		}
		if scanned >= historyScan {
			out.NextBeforeSeq = f.BeforeSeq // a long search: carry on from here
			return connect.NewResponse(out), nil
		}
	}
}

// historian turns command inputs into history entries, naming each agent once.
type historian struct {
	s     *Service
	q     engine.Queryer
	names map[string]string
}

func (h historian) name(ctx context.Context, p provider.ID, botID string) string {
	key := BotKey(p, botID)
	if n, ok := h.names[key]; ok {
		return n
	}
	n := ""
	if b, ok, err := engine.BotByID(ctx, h.q, p, botID); err == nil && ok {
		n = b.Name
	}
	h.names[key] = n
	return n
}

func (h historian) entry(ctx context.Context, r engine.CommandRow) *semperv1.HistoryEntry {
	c := r.Command
	e := &semperv1.HistoryEntry{Seq: r.Seq, At: ts(r.At), Kind: historyKindOf[c.Kind], BotKey: BotKey(r.Provider, r.BotID),
		AgentName: h.name(ctx, r.Provider, r.BotID), What: historyWhat(c), Shown: c.Shown, Client: clientOfWords[c.Client],
		TogetherId: c.TogetherID}
	switch c.Kind {
	case engine.CommandAnswer, engine.CommandDismiss, engine.CommandSnooze:
		e.InterruptId, e.EntryId = c.InterruptID, c.EntryID
		if in, ok, err := engine.InterruptByID(ctx, h.q, c.InterruptID); err == nil && ok {
			e.RunId = in.RunID
			if e.EntryId == "" {
				e.EntryId = in.ApprovalEntryID
			}
			if e.Shown == "" {
				e.Shown = in.Title // recorded before Semper kept what was shown
			}
		}
	case engine.CommandStop:
		e.RunId = c.OnRun
	case engine.CommandSend:
		e.Shown = c.Text
	case engine.CommandRoutine:
		if e.Shown == "" {
			e.Shown = c.RoutineName
		}
	}
	e.Shown = cutRunes(e.Shown, historyShown)
	if c.Kind != engine.CommandDismiss && c.Kind != engine.CommandSnooze {
		e.State = semperv1.ActionState_ACTION_STATE_QUEUED
		if o := r.Outcome; o != nil {
			e.State = map[string]semperv1.ActionState{engine.SendAccepted: semperv1.ActionState_ACTION_STATE_DELIVERED,
				engine.SendRejected: semperv1.ActionState_ACTION_STATE_REJECTED, engine.SendUnknown: semperv1.ActionState_ACTION_STATE_UNKNOWN}[o.Result]
			e.Note = o.Note
			if e.Note == "" {
				e.Note = refusalWords(r.Provider, o.Error)
			}
		}
	}
	return e
}

// historyWhat is what the person clicked, as the button said.
func historyWhat(c engine.CommandInput) string {
	switch c.Kind {
	case engine.CommandSend:
		if w := keepGoingWhat[c.KeepGoingKind]; w != "" {
			return w // Semper sent it, not the person (DECISIONS 288)
		}
		return "Send"
	case engine.CommandStop:
		return "Stop"
	case engine.CommandSnooze:
		return "Not now"
	case engine.CommandDismiss:
		if c.MarkDutyMet {
			return "Mark as done"
		}
		return "Dismiss"
	case engine.CommandRoutine:
		return map[string]string{provider.RoutineRunNow: "Run now", provider.RoutinePause: "Pause", provider.RoutineResume: "Resume"}[c.Action]
	}
	switch c.Action {
	case provider.AnswerApprove:
		if c.AskKind == "connect" {
			return "Allow this time"
		}
		return "Approve once"
	case provider.AnswerDeny:
		return "Deny"
	case provider.AnswerSkip:
		return "Skip"
	case provider.AnswerChoose:
		return "Choose: " + strings.Join(c.Values, ", ")
	case provider.AnswerCustom:
		return "Answer: " + c.Text
	case provider.AnswerChange:
		return "Ask for changes: " + c.Text
	case provider.AnswerSendDraft:
		return "Send it"
	case provider.AnswerDiscard:
		return "Discard"
	case provider.AnswerSignIn:
		return "Sign in" // never what was typed
	case provider.AnswerGiveSecret:
		return "Send the secret"
	}
	return "Answer"
}

// matches reports whether every word is in the entry's words.
func matches(e *semperv1.HistoryEntry, c engine.CommandInput, words []string) bool {
	if len(words) == 0 {
		return true
	}
	hay := strings.ToLower(strings.Join([]string{e.What, e.Shown, e.AgentName, e.BotKey, e.Note, c.Text}, "\x00"))
	for _, w := range words {
		if !strings.Contains(hay, w) {
			return false
		}
	}
	return true
}

func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}
