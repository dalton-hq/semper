package api

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/botconn"
	"github.com/dalton-hq/semper/internal/bots"
	"github.com/dalton-hq/semper/internal/provider"
)

// SemperProvider is the provider id of the bots Semper runs itself.
const SemperProvider provider.ID = "semper"

// SemperBots are the bots Semper runs itself (DECISIONS 339 to 344). The
// daemon implements it over internal/bots.
type SemperBots interface {
	List(ctx context.Context) ([]bots.Status, error)
	Save(ctx context.Context, b bots.Bot, base int64) (bots.Status, error)
	Archive(ctx context.Context, id string, archived bool) (bots.Status, error)
	// Memory is what a bot remembers, and SetMemory changes it for the person
	// or, with clear, forgets it for good (DECISIONS 380).
	Memory(ctx context.Context, botID string) (bots.Memory, error)
	SetMemory(ctx context.Context, botID, text string, base int64, clear bool) (bots.Memory, error)
	// Setup is where they think. Note, when not empty, says something about
	// it the person should know (the demo's made-up model).
	Setup() askmodel.Setup
	Note() string
}

// BotConnectors are the remote MCP servers the person added for them.
// *botconn.Manager is one.
type BotConnectors interface {
	List(ctx context.Context) ([]botconn.Connector, error)
	Add(ctx context.Context, name, url, token string) (botconn.Connector, error)
	SignIn(ctx context.Context, id string) (string, error)
	Set(ctx context.Context, id string, r botconn.SetRequest) (botconn.Connector, error)
	Remove(ctx context.Context, id string) error
}

func errNoSemperBots() error {
	return refuse(connect.CodeUnimplemented, "This Semper runs no bots of its own.")
}

// ListSemperBots is every bot Semper runs itself, the connectors, and the
// models to pick from. Never a key or a token.
func (s *Service) ListSemperBots(ctx context.Context, _ *connect.Request[semperv1.ListSemperBotsRequest]) (*connect.Response[semperv1.ListSemperBotsResponse], error) {
	src := s.opt.SemperBots
	if src == nil {
		return nil, errNoSemperBots()
	}
	list, err := src.List(ctx)
	if err != nil {
		return nil, internal("list semper bots", err)
	}
	setup := src.Setup()
	out := &semperv1.ListSemperBotsResponse{Model: modelOf(setup, setup.Where == askmodel.Anthropic), DefaultDailyTokens: bots.DefaultDailyTokens,
		WebAvailable: setup.Where == askmodel.Anthropic}
	out.Model.Available, out.Model.WhyNot = setup.On(), src.Note()
	for _, b := range list {
		out.Bots = append(out.Bots, toSemperBot(b))
	}
	if setup.Where == askmodel.Anthropic {
		for i, m := range askmodel.BotModels() {
			if i == 0 {
				out.DefaultModel = m.ID
			}
			out.Models = append(out.Models, &semperv1.BotModel{Id: m.ID, Name: m.Name, Line: m.Line})
		}
	}
	if s.opt.BotConnectors != nil {
		conns, err := s.opt.BotConnectors.List(ctx)
		if err != nil {
			return nil, internal("list connectors", err)
		}
		for _, c := range conns {
			out.Connectors = append(out.Connectors, toBotConnector(c))
		}
	}
	return connect.NewResponse(out), nil
}

// SaveSemperBot makes a bot or changes one.
func (s *Service) SaveSemperBot(ctx context.Context, req *connect.Request[semperv1.SaveSemperBotRequest]) (*connect.Response[semperv1.SaveSemperBotResponse], error) {
	if s.opt.SemperBots == nil {
		return nil, errNoSemperBots()
	}
	m := req.Msg.Bot
	if m == nil {
		return nil, refuse(connect.CodeInvalidArgument, "Say which bot to save.")
	}
	base := int64(0)
	if m.Id != "" {
		var err error
		if base, err = strconv.ParseInt(req.Msg.BaseVersion, 10, 64); err != nil {
			return nil, refuse(connect.CodeInvalidArgument, "Open the bot again, then make your change.")
		}
	}
	b, err := s.opt.SemperBots.Save(ctx, bots.Bot{ID: m.Id, Name: m.Name, Job: m.Job, Model: m.Model, Schedule: m.Schedule, TimeZone: m.TimeZone, Paused: m.SchedulePaused,
		Web: m.Web, SeesBots: m.SeesBots, Connectors: m.ConnectorIds, DailyTokens: m.DailyTokens}, base)
	if err != nil {
		return nil, botsFailed("save a semper bot", err)
	}
	return connect.NewResponse(&semperv1.SaveSemperBotResponse{Bot: toSemperBot(b)}), nil
}

// ArchiveSemperBot puts a bot away, or takes it back.
func (s *Service) ArchiveSemperBot(ctx context.Context, req *connect.Request[semperv1.ArchiveSemperBotRequest]) (*connect.Response[semperv1.ArchiveSemperBotResponse], error) {
	if s.opt.SemperBots == nil {
		return nil, errNoSemperBots()
	}
	b, err := s.opt.SemperBots.Archive(ctx, req.Msg.BotId, req.Msg.Archived)
	if err != nil {
		return nil, botsFailed("archive a semper bot", err)
	}
	return connect.NewResponse(&semperv1.ArchiveSemperBotResponse{Bot: toSemperBot(b)}), nil
}

// GetSemperBotMemory is what a bot remembers, and its last changes.
func (s *Service) GetSemperBotMemory(ctx context.Context, req *connect.Request[semperv1.GetSemperBotMemoryRequest]) (*connect.Response[semperv1.GetSemperBotMemoryResponse], error) {
	if s.opt.SemperBots == nil {
		return nil, errNoSemperBots()
	}
	m, err := s.opt.SemperBots.Memory(ctx, req.Msg.BotId)
	if err != nil {
		return nil, botsFailed("read what a bot remembers", err)
	}
	return connect.NewResponse(&semperv1.GetSemperBotMemoryResponse{Memory: toBotMemory(m)}), nil
}

// SetSemperBotMemory changes it as the person wrote it, or clears it.
func (s *Service) SetSemperBotMemory(ctx context.Context, req *connect.Request[semperv1.SetSemperBotMemoryRequest]) (*connect.Response[semperv1.SetSemperBotMemoryResponse], error) {
	if s.opt.SemperBots == nil {
		return nil, errNoSemperBots()
	}
	base, err := strconv.ParseInt(req.Msg.BaseVersion, 10, 64)
	if err != nil && !req.Msg.Clear {
		return nil, refuse(connect.CodeInvalidArgument, "Open what it remembers again, then make your change.")
	}
	m, err := s.opt.SemperBots.SetMemory(ctx, req.Msg.BotId, req.Msg.Text, base, req.Msg.Clear)
	if err != nil {
		return nil, botsFailed("change what a bot remembers", err)
	}
	return connect.NewResponse(&semperv1.SetSemperBotMemoryResponse{Memory: toBotMemory(m)}), nil
}

func toBotMemory(m bots.Memory) *semperv1.SemperBotMemory {
	out := &semperv1.SemperBotMemory{Text: m.Text, Version: strconv.FormatInt(m.Version, 10), MaxChars: bots.MaxMemory}
	for _, c := range m.Changes {
		out.Changes = append(out.Changes, &semperv1.SemperBotMemoryChange{At: ts(c.At), ByPerson: c.ByPerson, Added: c.Added, Removed: c.Removed, Before: c.Before, HadRead: c.HadRead})
	}
	return out
}

// AddBotConnector adds a remote MCP server for the person's bots.
func (s *Service) AddBotConnector(ctx context.Context, req *connect.Request[semperv1.AddBotConnectorRequest]) (*connect.Response[semperv1.AddBotConnectorResponse], error) {
	if s.opt.BotConnectors == nil {
		return nil, errNoSemperBots()
	}
	c, err := s.opt.BotConnectors.Add(ctx, req.Msg.Name, req.Msg.Url, req.Msg.Token)
	if err != nil {
		return nil, botsFailed("add a connector", err)
	}
	return connect.NewResponse(&semperv1.AddBotConnectorResponse{Connector: toBotConnector(c)}), nil
}

// SignInBotConnector starts a connector's sign-in in the browser.
func (s *Service) SignInBotConnector(ctx context.Context, req *connect.Request[semperv1.SignInBotConnectorRequest]) (*connect.Response[semperv1.SignInBotConnectorResponse], error) {
	if s.opt.BotConnectors == nil {
		return nil, errNoSemperBots()
	}
	page, err := s.opt.BotConnectors.SignIn(ctx, req.Msg.ConnectorId)
	if err != nil {
		return nil, botsFailed("sign in to a connector", err)
	}
	return connect.NewResponse(&semperv1.SignInBotConnectorResponse{Url: page}), nil
}

// SetBotConnector changes a connector, or checks it again.
func (s *Service) SetBotConnector(ctx context.Context, req *connect.Request[semperv1.SetBotConnectorRequest]) (*connect.Response[semperv1.SetBotConnectorResponse], error) {
	if s.opt.BotConnectors == nil {
		return nil, errNoSemperBots()
	}
	m := req.Msg
	c, err := s.opt.BotConnectors.Set(ctx, m.ConnectorId, botconn.SetRequest{Name: m.Name, AskAll: m.AskAll, Check: m.Check, Token: m.Token})
	if err != nil {
		return nil, botsFailed("change a connector", err)
	}
	return connect.NewResponse(&semperv1.SetBotConnectorResponse{Connector: toBotConnector(c)}), nil
}

// RemoveBotConnector forgets a connector and its token.
func (s *Service) RemoveBotConnector(ctx context.Context, req *connect.Request[semperv1.RemoveBotConnectorRequest]) (*connect.Response[semperv1.RemoveBotConnectorResponse], error) {
	if s.opt.BotConnectors == nil {
		return nil, errNoSemperBots()
	}
	if err := s.opt.BotConnectors.Remove(ctx, req.Msg.ConnectorId); err != nil {
		return nil, botsFailed("remove a connector", err)
	}
	return connect.NewResponse(&semperv1.RemoveBotConnectorResponse{}), nil
}

// botsFailed is a refusal in the words it came with, or an internal error.
func botsFailed(what string, err error) error {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return refuse(connect.CodeNotFound, "Semper has no such bot.")
	case errors.Is(err, botconn.ErrNotFound):
		return refuse(connect.CodeNotFound, "This connector was removed.")
	case errors.Is(err, botconn.ErrInput):
		return refuse(connect.CodeInvalidArgument, err.Error())
	case errors.Is(err, provider.ErrRefused), errors.Is(err, botconn.ErrNoAnswer), errors.Is(err, botconn.ErrNotSent):
		return refuse(connect.CodeFailedPrecondition, err.Error())
	case errors.Is(err, context.Canceled):
		return connect.NewError(connect.CodeCanceled, err)
	}
	return internal(what, err)
}

func toSemperBot(b bots.Status) *semperv1.SemperBot {
	return &semperv1.SemperBot{Id: b.ID, BotKey: BotKey(SemperProvider, b.ID), Name: b.Name, Job: b.Job, Model: b.Model, Schedule: b.Schedule, TimeZone: b.TimeZone,
		SchedulePaused: b.Paused, Web: b.Web, SeesBots: b.SeesBots, ConnectorIds: b.Connectors, DailyTokens: b.DailyTokens, Archived: b.Archived,
		Version: strconv.FormatInt(b.Version, 10), CreatedAt: ts(b.CreatedAt), NextRunAt: ts(b.NextRunAt), TokensToday: b.TokensToday}
}

var botConnectorState = map[botconn.State]semperv1.BotConnectorState{
	botconn.Ready:     semperv1.BotConnectorState_BOT_CONNECTOR_STATE_READY,
	botconn.SignedOut: semperv1.BotConnectorState_BOT_CONNECTOR_STATE_SIGNED_OUT,
	botconn.Failed:    semperv1.BotConnectorState_BOT_CONNECTOR_STATE_FAILED,
}

func toBotConnector(c botconn.Connector) *semperv1.BotConnector {
	out := &semperv1.BotConnector{Id: c.ID, Name: c.Name, Url: c.URL, Auth: c.Auth, State: botConnectorState[c.State], Why: c.Why, AskAll: c.AskAll, CheckedAt: ts(c.CheckedAt)}
	for _, t := range c.Tools {
		title := t.Title
		if title == "" {
			title = strings.ReplaceAll(t.Name, "_", " ")
		}
		out.Tools = append(out.Tools, &semperv1.BotTool{Name: t.Name, Title: title, Description: t.Description, Reads: t.Reads})
	}
	return out
}
