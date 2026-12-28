package api

import (
	"context"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/fact"
)

// Thread search reads (DECISIONS 214): a page of hits is enough to jump from,
// and a query is a few words, never a document.
const (
	defaultThreadHits = 30
	maxThreadHits     = 100
	maxThreadQuery    = 1000
)

// SearchThread finds words in one agent's thread: its messages and its runs'
// reports, newest first, the matched words marked. It records nothing.
func (s *Service) SearchThread(ctx context.Context, req *connect.Request[semperv1.SearchThreadRequest]) (*connect.Response[semperv1.SearchThreadResponse], error) {
	m := req.Msg
	p, botID, ok := SplitBotKey(m.BotKey)
	if !ok {
		return nil, refuse(connect.CodeInvalidArgument, "That is not an agent Semper knows.")
	}
	if utf8.RuneCountInString(m.Query) > maxThreadQuery {
		return nil, refuse(connect.CodeInvalidArgument, "Search with at most 1,000 characters.")
	}
	limit := int(m.Limit)
	switch {
	case limit < 0 || limit > maxThreadHits:
		return nil, refuse(connect.CodeInvalidArgument, "Ask for at most 100 matches.")
	case limit == 0:
		limit = defaultThreadHits
	}
	var hits []engine.ThreadHit
	var more bool
	chats := map[string]string{} // by run
	err := readTx(ctx, s.opt.Reader, func(tx engine.Queryer) error {
		var err error
		hits, more, err = engine.SearchThread(ctx, tx, p, botID, m.Query, limit)
		if err != nil {
			return internal("search thread", err)
		}
		for _, h := range hits {
			if _, ok := chats[h.RunID]; !ok {
				chats[h.RunID] = chatOfRun(ctx, tx, h.RunID)
			}
		}
		return nil
	})
	if err != nil {
		return nil, asConnect("search thread", err)
	}
	out := &semperv1.SearchThreadResponse{More: more}
	for _, h := range hits {
		hit := &semperv1.ThreadHit{RunId: h.RunID, EntryId: h.EntryID, At: ts(h.At), Role: messageRole[h.Role], Author: h.Author, ChatId: chats[h.RunID]}
		for _, part := range h.Parts {
			hit.Parts = append(hit.Parts, &semperv1.HitPart{Text: part.Text, Match: part.Match})
		}
		out.Hits = append(out.Hits, hit)
	}
	return connect.NewResponse(out), nil
}

// GetAgentTokens sums the tokens an agent's runs reported over the last 7 and
// 30 days, by when each run opened (DECISIONS 217). Runs that reported
// nothing count for neither.
func (s *Service) GetAgentTokens(ctx context.Context, req *connect.Request[semperv1.GetAgentTokensRequest]) (*connect.Response[semperv1.GetAgentTokensResponse], error) {
	p, botID, ok := SplitBotKey(req.Msg.BotKey)
	if !ok {
		return nil, refuse(connect.CodeInvalidArgument, "That is not an agent Semper knows.")
	}
	now := s.opt.Now()
	out := &semperv1.GetAgentTokensResponse{}
	err := readTx(ctx, s.opt.Reader, func(tx engine.Queryer) error {
		for _, w := range []struct {
			days   int
			tokens **semperv1.RunUsage
			runs   *int32
		}{{7, &out.Last_7Days, &out.Runs_7Days}, {30, &out.Last_30Days, &out.Runs_30Days}} {
			t, n, err := engine.AgentTokens(ctx, tx, p, botID, now.Add(-time.Duration(w.days)*24*time.Hour))
			if err != nil {
				return internal("agent tokens", err)
			}
			*w.tokens, *w.runs = tokensOrNil(t), int32(n)
		}
		return nil
	})
	if err != nil {
		return nil, asConnect("agent tokens", err)
	}
	return connect.NewResponse(out), nil
}

// tokensOrNil says nothing for no counts, so the page can omit them quietly.
func tokensOrNil(t fact.Tokens) *semperv1.RunUsage {
	if t.Zero() {
		return nil
	}
	return toUsage(t)
}
