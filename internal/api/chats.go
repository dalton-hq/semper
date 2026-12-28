package api

import (
	"context"
	"errors"
	"fmt"
	"unicode/utf8"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

// An agent's chats (DECISIONS 334).
const (
	snapshotChats     = 30 // each agent's newest in the snapshot
	defaultChatsLimit = 50
	maxChatsLimit     = 200
)

var chatKind = map[string]semperv1.ChatKind{
	engine.ChatKindChat: semperv1.ChatKind_CHAT_KIND_CHAT, engine.ChatKindJob: semperv1.ChatKind_CHAT_KIND_JOB,
}

// toChat converts a chat with its run count and its newest run.
func toChat(ctx context.Context, q engine.Queryer, c engine.ChatRow) (*semperv1.Chat, error) {
	n, last, ok, err := engine.ChatRuns(ctx, q, c)
	if err != nil {
		return nil, internal("a chat's runs", err)
	}
	out := &semperv1.Chat{BotKey: BotKey(c.Provider, c.BotID), Id: c.ChatID, Kind: chatKind[c.Kind], Title: c.Title,
		OpenedAt: ts(c.OpenedAt), LastActivityAt: ts(c.LastActivityAt), RunCount: int32(n), Writable: c.Writable}
	if ok {
		out.LastRun = toRun(last, nil)
	}
	return out, nil
}

func toChats(ctx context.Context, q engine.Queryer, rows []engine.ChatRow) ([]*semperv1.Chat, error) {
	out := make([]*semperv1.Chat, 0, len(rows))
	for _, c := range rows {
		chat, err := toChat(ctx, q, c)
		if err != nil {
			return nil, err
		}
		out = append(out, chat)
	}
	return out, nil
}

// chatOfRun is the chat a run belongs to, "" for none or a run Semper cannot
// read: the item then opens the agent.
func chatOfRun(ctx context.Context, q engine.Queryer, runID string) string {
	if runID == "" {
		return ""
	}
	r, _, _ := engine.RunByID(ctx, q, runID)
	return r.ChatID
}

// recentChats are the snapshot's.
func recentChats(ctx context.Context, q engine.Queryer) ([]*semperv1.Chat, error) {
	rows, err := engine.RecentChats(ctx, q, snapshotChats)
	if err != nil {
		return nil, internal("chats", err)
	}
	return toChats(ctx, q, rows)
}

// ListChats pages through one agent's chats, newest activity first.
func (s *Service) ListChats(ctx context.Context, req *connect.Request[semperv1.ListChatsRequest]) (*connect.Response[semperv1.ListChatsResponse], error) {
	p, botID, ok := SplitBotKey(req.Msg.BotKey)
	find := req.Msg.Query != ""
	switch {
	case find && (req.Msg.BotKey != "" || req.Msg.BeforeChatId != ""):
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("query looks in every agent's chats: leave bot_key and before_chat_id empty"))
	case utf8.RuneCountInString(req.Msg.Query) > maxOutputQuery:
		return nil, refuse(connect.CodeInvalidArgument, "Search with at most 200 characters.")
	case !find && !ok:
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("bot_key must be provider:bot id"))
	}
	limit := int(req.Msg.Limit)
	if limit == 0 {
		limit = defaultChatsLimit
	}
	if limit < 0 || limit > maxChatsLimit {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("limit must be 1 to %d", maxChatsLimit))
	}
	out := &semperv1.ListChatsResponse{}
	err := readTx(ctx, s.opt.Reader, func(tx engine.Queryer) error {
		if find {
			rows, err := engine.FindChats(ctx, tx, req.Msg.Query, limit)
			if err != nil {
				return internal("chats", err)
			}
			out.Chats, err = toChats(ctx, tx, rows)
			return err
		}
		rows, err := engine.Chats(ctx, tx, p, botID, req.Msg.BeforeChatId, limit+1)
		if errors.Is(err, engine.ErrNotFound) {
			return connect.NewError(connect.CodeNotFound, err)
		}
		if err != nil {
			return internal("chats", err)
		}
		if len(rows) > limit {
			rows = rows[:limit]
			out.NextBeforeChatId = rows[limit-1].ChatID
		}
		if out.Chats, err = toChats(ctx, tx, rows); err != nil {
			return err
		}
		if out.Other, err = engine.HasOther(ctx, tx, p, botID); err != nil {
			return internal("runs in no chat", err)
		}
		return nil
	})
	if err != nil {
		return nil, asConnect("chats", err)
	}
	return connect.NewResponse(out), nil
}

// checkSendChat refuses a send to a chat that is not there, or that only the
// agent's own app can write in.
func checkSendChat(ctx context.Context, q engine.Queryer, p provider.ID, botID, chat string) error {
	if chat == "" {
		return nil
	}
	c, ok, err := engine.ChatByID(ctx, q, p, botID, chat)
	switch {
	case err != nil:
		return internal("chat", err)
	case !ok:
		return connect.NewError(connect.CodeNotFound, errors.New("this chat is not in Semper any more: write to the agent instead"))
	case !c.Writable:
		return refuse(connect.CodeFailedPrecondition, "Semper cannot write in this chat. Write to the agent instead: it reads you in its own chat with Semper.")
	}
	return nil
}
