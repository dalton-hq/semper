package api

import (
	"context"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/ask"
	"github.com/dalton-hq/semper/internal/duty"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/provider/semperbot"
)

const maxQuestion = 2000

// AskSemper answers a question from Semper's own data. It reads
// the projections in one read transaction, records nothing, and never
// reaches a provider or an agent.
func (s *Service) AskSemper(ctx context.Context, req *connect.Request[semperv1.AskSemperRequest]) (*connect.Response[semperv1.AskSemperResponse], error) {
	m := req.Msg
	loc, lastVisit, err := askInputs(m.Text, m.TimeZone, m.LastVisit)
	if err != nil {
		return nil, err
	}
	if err := checkAbout(m.AboutBotKey); err != nil {
		return nil, err
	}
	out, err := s.rulesAnswer(ctx, m.Text, m.AboutBotKey, s.opt.Now(), loc, lastVisit)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&semperv1.AskSemperResponse{Answer: out}), nil
}

// askInputs checks a question and reads its time zone and last visit.
func askInputs(text, zone string, last *timestamppb.Timestamp) (*time.Location, time.Time, error) {
	if utf8.RuneCountInString(text) > maxQuestion {
		return nil, time.Time{}, refuse(connect.CodeInvalidArgument, "Ask in at most 2,000 characters.")
	}
	loc := time.Local
	if zone != "" {
		z, err := duty.LoadZone(zone)
		if err != nil {
			return nil, time.Time{}, refuse(connect.CodeInvalidArgument, "Semper does not know the time zone "+zone+".")
		}
		loc = z
	}
	var lastVisit time.Time
	if last != nil {
		lastVisit = last.AsTime()
	}
	return loc, lastVisit, nil
}

// checkAbout reads the agent a question is about (/ask in its thread, DECISIONS 211).
func checkAbout(key string) error {
	if key == "" {
		return nil
	}
	if _, _, ok := SplitBotKey(key); !ok || len(key) > maxClientRequestID {
		return refuse(connect.CodeInvalidArgument, "Ask about an agent by its provider:id.")
	}
	return nil
}

// rulesAnswer is the rules' answer (DECISIONS 092), from the projections in
// one read transaction. about is the agent a question in its thread is about.
func (s *Service) rulesAnswer(ctx context.Context, text, about string, now time.Time, loc *time.Location, lastVisit time.Time) (*semperv1.LocalAnswer, error) {
	var out *semperv1.LocalAnswer
	err := readTx(ctx, s.opt.Reader, func(tx engine.Queryer) error {
		v, err := ask.Load(ctx, tx, now, loc)
		if err != nil {
			return internal("ask", err)
		}
		if v.Providers, err = s.askProviders(ctx, tx); err != nil {
			return err
		}
		v.LeaveOut(s.reads, appName)
		c := ask.ContextOf(v, lastVisit)
		c.About = about
		a := ask.Answer(ask.Parse(text, c), v)
		out = toLocalAnswer(a)
		return nil
	})
	if err != nil {
		return nil, asConnect("ask", err)
	}
	return out, nil
}

// askProviders is every provider the daemon runs, with its health and when
// its poller last read it, for the coverage line.
func (s *Service) askProviders(ctx context.Context, q engine.Queryer) ([]ask.Provider, error) {
	rows, err := engine.Providers(ctx, q)
	if err != nil {
		return nil, internal("providers", err)
	}
	byID := map[provider.ID]engine.ProviderRow{}
	for _, r := range rows {
		byID[r.Provider] = r
	}
	var out []ask.Provider
	for _, info := range s.providerInfos() {
		r := byID[info.ID]
		p := ask.Provider{ID: info.ID, Name: appName(info.ID), Health: r.Health, Since: r.Since}
		if info.ID == semperbot.ID {
			p.Knows = ask.KnowsAll
		} else if pl, ok := connector.ByID(info.ID); ok {
			p.Knows = ask.KnowsReports
			switch {
			case info.ID == connector.LocalID:
				p.Name = "your own bots"
			case pl.App == "":
				p.Name = "your MCP agents"
			}
		}
		if pl, ok := s.poller(info.ID); ok {
			p.LastRead = pl.LastPoll()
		}
		out = append(out, p)
	}
	return out, nil
}

func toLocalAnswer(a ask.LocalAnswer) *semperv1.LocalAnswer {
	out := &semperv1.LocalAnswer{Kind: string(a.Kind), Title: a.Title, Coverage: a.Coverage, Understood: a.Understood,
		WindowStart: ts(a.Start), WindowEnd: ts(a.End), Empty: a.Empty}
	for _, r := range a.Rows {
		out.Rows = append(out.Rows, toAnswerRow(r))
	}
	return out
}

func toAnswerRow(r ask.Row) *semperv1.AnswerRow {
	return &semperv1.AnswerRow{BotKey: r.BotKey, Text: r.Text, RunState: runState[r.RunState], Health: botHealth[r.Health],
		Inferred: r.Inferred, RunId: r.RunID, InterruptId: r.InterruptID, Url: r.URL, At: ts(r.At), Count: int32(r.Count)}
}
