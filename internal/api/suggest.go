package api

import (
	"context"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/route"
)

// SuggestTargets finds up to 3 agents a request concerns, by rules
// (DECISIONS 111). It reads the projections in one read
// transaction, records nothing, adds no target and sends nothing. Only
// agents a send can reach now are suggested.
func (s *Service) SuggestTargets(ctx context.Context, req *connect.Request[semperv1.SuggestTargetsRequest]) (*connect.Response[semperv1.SuggestTargetsResponse], error) {
	text := req.Msg.Text
	if utf8.RuneCountInString(text) > maxQuestion {
		return nil, refuse(connect.CodeInvalidArgument, "Write at most 2,000 characters.")
	}
	now := s.opt.Now()
	var out *semperv1.SuggestTargetsResponse
	err := readTx(ctx, s.opt.Reader, func(tx engine.Queryer) error {
		cat, err := route.Load(ctx, tx, now)
		if err != nil {
			return internal("suggest", err)
		}
		w, err := s.groupWorld(ctx, tx)
		if err != nil {
			return err
		}
		reach := cat.Agents[:0]
		for _, a := range cat.Agents {
			switch s.member(w, a.Key).State {
			case semperv1.MemberState_MEMBER_STATE_READY, semperv1.MemberState_MEMBER_STATE_HIDDEN:
				reach = append(reach, a)
			}
		}
		cat.Agents = reach
		r := route.Suggest(text, cat, now, time.Local)
		out = &semperv1.SuggestTargetsResponse{By: "rules", Note: r.Note}
		for _, sg := range r.Suggestions {
			out.Suggestions = append(out.Suggestions, &semperv1.SuggestedTarget{BotKey: sg.Key, GroupId: sg.GroupID, Reasons: sg.Reasons})
		}
		return nil
	})
	if err != nil {
		return nil, asConnect("suggest", err)
	}
	return connect.NewResponse(out), nil
}
