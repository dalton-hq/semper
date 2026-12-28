package api

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
)

// Hand-offs (DECISIONS 210): where words handed from one agent to another
// came from. The app sends them with the message; the daemon keeps them with
// the send, shows them on the message it lands as, and lists them on the run
// they came from. They never go to a provider.

const (
	maxHandoffs   = 5 // one per citation (DECISIONS 155)
	maxHandoffID  = 200
	maxHandoffURL = 2048
)

var handoffKind = map[semperv1.HandoffKind]string{
	semperv1.HandoffKind_HANDOFF_KIND_MESSAGE: engine.HandoffMessage,
	semperv1.HandoffKind_HANDOFF_KIND_RUN:     engine.HandoffRun,
	semperv1.HandoffKind_HANDOFF_KIND_OUTPUT:  engine.HandoffOutput,
	semperv1.HandoffKind_HANDOFF_KIND_ASK:     engine.HandoffAsk,
}

var handoffKindProto = func() map[string]semperv1.HandoffKind {
	out := map[string]semperv1.HandoffKind{}
	for k, v := range handoffKind {
		out[v] = k
	}
	return out
}()

// checkHandoffs reads where a send's quotes came from: each from an agent
// Semper knows, other than the one the message goes to, with a kind, short
// ids and, for an output, a web link. Nothing here is fetched or followed.
func checkHandoffs(ctx context.Context, q engine.Queryer, to string, list []*semperv1.Handoff) ([]engine.Handoff, error) {
	if len(list) == 0 {
		return nil, nil
	}
	if len(list) > maxHandoffs {
		return nil, refuse(connect.CodeInvalidArgument, fmt.Sprintf("A message hands over at most %d quotes.", maxHandoffs))
	}
	out := make([]engine.Handoff, 0, len(list))
	for _, h := range list {
		p, botID, ok := SplitBotKey(h.GetBotKey())
		if !ok {
			return nil, refuse(connect.CodeInvalidArgument, "A hand-off names the agent its words came from as provider:id.")
		}
		if h.GetBotKey() == to {
			return nil, refuse(connect.CodeInvalidArgument, "A hand-off comes from another agent. To quote this agent, cite its words.")
		}
		kind, ok := handoffKind[h.GetKind()]
		if !ok {
			return nil, refuse(connect.CodeInvalidArgument, "A hand-off says what kind of place its words came from.")
		}
		if len(h.GetRunId()) > maxHandoffID || len(h.GetEntryId()) > maxHandoffID || len(h.GetInterruptId()) > maxHandoffID || len(h.GetUrl()) > maxHandoffURL {
			return nil, refuse(connect.CodeInvalidArgument, "A hand-off's ids or link are too long.")
		}
		if h.GetUrl() != "" && !webLink(h.GetUrl()) {
			return nil, refuse(connect.CodeInvalidArgument, "An output's link must start with http or https.")
		}
		if _, known, err := engine.BotByID(ctx, q, p, botID); err != nil {
			return nil, internal("hand-off agent", err)
		} else if !known {
			return nil, refuse(connect.CodeInvalidArgument, "Semper does not know the agent "+h.GetBotKey()+" the words came from.")
		}
		e := engine.Handoff{Provider: p, BotID: botID, RunID: h.GetRunId(), EntryID: h.GetEntryId(), Kind: kind, URL: h.GetUrl(),
			InterruptID: h.GetInterruptId()}
		if h.GetAt() != nil {
			e.At = h.GetAt().AsTime()
		}
		out = append(out, e)
	}
	return out, nil
}

func webLink(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https")) && u.Host != ""
}

func toHandoff(h engine.Handoff) *semperv1.Handoff {
	return &semperv1.Handoff{BotKey: BotKey(h.Provider, h.BotID), RunId: h.RunID, EntryId: h.EntryID, Kind: handoffKindProto[h.Kind],
		At: ts(h.At), Url: h.URL, InterruptId: h.InterruptID}
}

func toHandoffs(list []engine.Handoff) []*semperv1.Handoff {
	if len(list) == 0 {
		return nil
	}
	out := make([]*semperv1.Handoff, len(list))
	for i, h := range list {
		out[i] = toHandoff(h)
	}
	return out
}

// toHandedOff is what a run shows of the sends that handed its words over:
// one row per quote of the run, with where it went.
func toHandedOff(sends []engine.SendRow, runID string) []*semperv1.HandedOff {
	var out []*semperv1.HandedOff
	for _, s := range sends {
		for _, h := range s.Handoffs {
			if h.RunID != runID {
				continue
			}
			out = append(out, &semperv1.HandedOff{From: toHandoff(h), ToBotKey: BotKey(s.Provider, s.BotID), Nonce: s.Nonce,
				State: sendState[s.State], At: ts(s.At), ToRunId: s.RunID})
		}
	}
	return out
}
