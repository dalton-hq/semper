package api

import (
	"context"
	"fmt"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
)

const (
	defaultBatches = 20
	maxBatches     = 100
	batchFullWords = "Semper sends to at most 10 agents at once."
)

// toSendStatus is one send as the UI follows it, with the run it landed in
// once known (DECISIONS 034).
func toSendStatus(r engine.SendRow) *semperv1.SendStatus {
	return &semperv1.SendStatus{
		Nonce: r.Nonce, ClientRequestId: r.ClientRequestID, BotKey: BotKey(r.Provider, r.BotID),
		State: sendState[r.State], Error: refusalWords(r.Provider, r.Error), RunId: r.RunID, BatchId: r.BatchID, GroupId: r.GroupID,
	}
}

func toBatch(b engine.Batch) *semperv1.Batch {
	out := &semperv1.Batch{Id: b.ID, GroupId: b.GroupID, Text: b.Text, At: ts(b.At)}
	for _, s := range b.Sends {
		out.Sends = append(out.Sends, toSendStatus(s))
	}
	return out
}

// ListBatches returns messages sent to several agents at once: one batch, a
// saved group's newest, or the newest of all. A read: it records nothing.
func (s *Service) ListBatches(ctx context.Context, req *connect.Request[semperv1.ListBatchesRequest]) (*connect.Response[semperv1.ListBatchesResponse], error) {
	m := req.Msg
	limit := int(m.Limit)
	if limit == 0 {
		limit = defaultBatches
	}
	if limit < 0 || limit > maxBatches {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("limit must be 1 to %d", maxBatches))
	}
	q := steady{s.opt.Reader}
	out := &semperv1.ListBatchesResponse{}
	if m.BatchId != "" {
		b, ok, err := engine.BatchByID(ctx, q, m.BatchId)
		if err != nil {
			return nil, internal("batch", err)
		}
		if ok && (m.GroupId == "" || b.GroupID == m.GroupId) {
			out.Batches = append(out.Batches, toBatch(b))
		}
		return connect.NewResponse(out), nil
	}
	bs, err := engine.RecentBatches(ctx, q, m.GroupId, limit)
	if err != nil {
		return nil, internal("batches", err)
	}
	for _, b := range bs {
		out.Batches = append(out.Batches, toBatch(b))
	}
	return connect.NewResponse(out), nil
}
