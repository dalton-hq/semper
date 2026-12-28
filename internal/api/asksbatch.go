package api

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
)

// Answer a run's asks at once (DECISIONS 206): two or more open
// approve-or-deny asks of one run, listed in a review card with each one's
// details, answered with one click and the Undo window. Each answer is the
// one AnswerAsk would record for that ask exactly as shown: once, never a
// standing rule. Choices, forms, drafts and secrets stay one at a time.

const (
	minAskBatch = 2
	maxAskBatch = 20
)

// AnswerAsks answers every listed ask the same way, all or none.
func (s *Service) AnswerAsks(ctx context.Context, req *connect.Request[semperv1.AnswerAsksRequest]) (*connect.Response[semperv1.AnswerAsksResponse], error) {
	m := req.Msg
	if m.Action != semperv1.AskAction_ASK_ACTION_APPROVE && m.Action != semperv1.AskAction_ASK_ACTION_DENY {
		return nil, invalid("approve or deny them all; answer anything else one at a time")
	}
	if len(m.Asks) < minAskBatch || len(m.Asks) > maxAskBatch {
		return nil, invalid(fmt.Sprintf("answer %d to %d asks at once; one alone is answered on its own card", minAskBatch, maxAskBatch))
	}
	if len(m.ClientRequestId) > maxClientRequestID {
		return nil, invalid("client_request_id is too long")
	}
	seen := map[string]bool{}
	for _, a := range m.Asks {
		if a.EntryHash == "" {
			return nil, invalid("send each ask's entry_hash: Semper answers only the version you saw")
		}
		if seen[a.InterruptId] {
			return nil, invalid("each ask once")
		}
		seen[a.InterruptId] = true
	}
	q := steady{s.opt.Reader}
	parts := func(i int) string { return partID(m.ClientRequestId, "answer", m.Asks[i].InterruptId) }

	// The same request again: the first answers.
	if m.ClientRequestId != "" {
		out := &semperv1.AnswerAsksResponse{}
		for i, a := range m.Asks {
			r, ok, err := engine.LatestAnswer(ctx, q, a.InterruptId)
			if err != nil || !ok || r.ClientRequestID != parts(i) {
				out = nil
				break
			}
			in, _, _ := engine.InterruptByID(ctx, q, a.InterruptId)
			out.Answers = append(out.Answers, &semperv1.AnswerAskResponse{Interrupt: s.interrupt(ctx, q, in), Status: statusOfRow(r)})
		}
		if out != nil {
			return connect.NewResponse(out), nil
		}
	}

	// Every ask as shown, open, of one run, and a yes-or-no Semper answers:
	// checked for all before any is recorded.
	run := ""
	for _, a := range m.Asks {
		in, ok, err := engine.InterruptByID(ctx, q, a.InterruptId)
		switch {
		case err != nil:
			return nil, internal("ask", err)
		case !ok || in.Kind != engine.KindApproval || in.ApprovalEntryID == "":
			return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("no ask %s", a.InterruptId))
		case in.State != engine.IntOpen && in.State != engine.IntSnoozed:
			return nil, failedPrecondition("One of these asks is no longer open. Look at them again.")
		case run == "":
			run = in.RunID
		case in.RunID != run || run == "":
			return nil, failedPrecondition("These asks are not from one run. Answer them one at a time.")
		}
		msg, ok, err := engine.MessageByEntry(ctx, q, in.Provider, in.BotID, in.ApprovalEntryID)
		if err != nil || !ok {
			return nil, internal("ask message", fmt.Errorf("entry %s: %v", in.ApprovalEntryID, err))
		}
		hash, err := engine.LatestRawHash(ctx, q, in.Provider, in.BotID, in.ApprovalEntryID)
		if err != nil {
			return nil, internal("ask version", err)
		}
		ask := s.askOf(in.Provider, msg.Approval, in.ApprovalEntryID, hash, s.blocked(in.Provider, in.BotID))
		if !batchable(ask) {
			return nil, failedPrecondition("Only asks Semper can approve or deny go together. Answer this one on its own card.")
		}
		if hash != a.EntryHash {
			return nil, failedPrecondition("One of these asks changed since you saw it. Look at them again, then answer.")
		}
	}

	together := "answers:" + m.ClientRequestId
	if m.ClientRequestId == "" {
		n, err := newNonce()
		if err != nil {
			return nil, internal("nonce", err)
		}
		together = "answers:" + n
	}
	out := &semperv1.AnswerAsksResponse{}
	for i, a := range m.Asks {
		res, err := s.answer(ctx, &semperv1.AnswerAskRequest{InterruptId: a.InterruptId, EntryHash: a.EntryHash, Action: m.Action,
			ClientRequestId: parts(i), Client: m.Client}, together)
		if err != nil {
			if i == 0 {
				return nil, err
			}
			// Checked above, so only a race gets here: say which went.
			var ce *connect.Error
			msg := err.Error()
			if errors.As(err, &ce) {
				msg = ce.Message()
			}
			return nil, failedPrecondition(fmt.Sprintf("Semper answered %d of these asks, then stopped: %s", i, msg))
		}
		out.Answers = append(out.Answers, res)
	}
	return connect.NewResponse(out), nil
}

// batchable reports whether an ask can be answered with others: an open
// ask Semper can both approve and deny.
func batchable(a *semperv1.Ask) bool {
	return a != nil && slices.Contains(a.Actions, semperv1.AskAction_ASK_ACTION_APPROVE) && slices.Contains(a.Actions, semperv1.AskAction_ASK_ACTION_DENY)
}
