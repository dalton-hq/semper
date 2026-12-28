package api

import (
	"context"
	"regexp"
	"strings"
	"unicode"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/codexapp"
	"github.com/dalton-hq/semper/internal/engine"
)

// AskModels is where Ask Semper's model is set up (DECISIONS 159). The CLI
// keeps the choice in config.toml and an Anthropic key in the OS keychain.
type AskModels interface {
	// Current is the setup now, and whether an Anthropic key is in the keychain.
	Current() (askmodel.Setup, bool)
	// Open returns the model to ask, its key read from the keychain.
	Open(ctx context.Context) (askmodel.Model, error)
	// Set checks a setup with its host and keeps it, with the key for
	// Anthropic: an empty key keeps the one set. Off forgets the key.
	Set(ctx context.Context, s askmodel.Setup, key string) error
	// Find lists the model servers that answer on this computer, the one at
	// extra included when it is not empty.
	Find(ctx context.Context, extra string) ([]askmodel.LocalServer, error)
	// Installed are the programs on this computer that Semper can think with, on
	// the person's own sign-in there, each found or not.
	Installed(ctx context.Context) ([]askmodel.Installed, error)
	// Unavailable, when not empty, says why the setup cannot be changed here
	// (the demo, or its fake model).
	Unavailable() string
}

var askWord = regexp.MustCompile(`(?i)^\s*/ask\b`)

// GetAskModel says where Ask Semper's model runs. Never a key.
func (s *Service) GetAskModel(ctx context.Context, _ *connect.Request[semperv1.GetAskModelRequest]) (*connect.Response[semperv1.GetAskModelResponse], error) {
	return connect.NewResponse(&semperv1.GetAskModelResponse{Model: s.askModel()}), nil
}

func (s *Service) askModel() *semperv1.AskModel {
	src := s.opt.AskModels
	if src == nil {
		return &semperv1.AskModel{WhyNot: "This Semper cannot set up a model.", Sends: askmodel.Setup{}.Sends()}
	}
	if why := src.Unavailable(); why != "" {
		setup, _ := src.Current()
		out := modelOf(setup, false)
		out.WhyNot = why
		return out
	}
	setup, keySet := src.Current()
	out := modelOf(setup, keySet)
	out.Available = true
	return out
}

func modelOf(setup askmodel.Setup, keySet bool) *semperv1.AskModel {
	out := &semperv1.AskModel{Where: setup.Where, Model: setup.Model, Host: setup.Host(), BaseUrl: setup.BaseURL, KeySet: keySet, Sends: setup.Sends()}
	if setup.On() {
		out.ModelName = askmodel.Name(setup.Model, setup.Where)
	}
	return out
}

// SetAskModel sets up the model, changes it, or turns it off. The key is
// checked with Anthropic, kept in the keychain, and never comes back.
func (s *Service) SetAskModel(ctx context.Context, req *connect.Request[semperv1.SetAskModelRequest]) (*connect.Response[semperv1.SetAskModelResponse], error) {
	src := s.opt.AskModels
	if src == nil {
		return nil, refuse(connect.CodeFailedPrecondition, "This Semper cannot set up a model.")
	}
	if why := src.Unavailable(); why != "" {
		return nil, refuse(connect.CodeFailedPrecondition, why)
	}
	m := req.Msg
	setup, err := askmodel.Setup{Where: m.Where, Model: m.Model, BaseURL: m.BaseUrl}.Check()
	if err != nil {
		return nil, refuse(connect.CodeInvalidArgument, sentenceOf(err.Error()))
	}
	key := strings.TrimSpace(m.ApiKey)
	if setup.Where != askmodel.Anthropic {
		key = ""
	}
	if len(key) > 500 || strings.IndexFunc(key, unicode.IsSpace) >= 0 {
		return nil, refuse(connect.CodeInvalidArgument, "That is not an Anthropic API key. Copy it again from the Claude Console.")
	}
	if _, keySet := src.Current(); setup.Where == askmodel.Anthropic && key == "" && !keySet {
		return nil, refuse(connect.CodeInvalidArgument, "Paste your Anthropic API key.")
	}
	if err := src.Set(ctx, setup, key); err != nil {
		return nil, setFailed(err, setup)
	}
	return connect.NewResponse(&semperv1.SetAskModelResponse{Model: s.askModel()}), nil
}

// FindLocalModels lists what Ollama, LM Studio and one more server on this
// computer can run (DECISIONS 363). Nothing where no model can be set up.
func (s *Service) FindLocalModels(ctx context.Context, req *connect.Request[semperv1.FindLocalModelsRequest]) (*connect.Response[semperv1.FindLocalModelsResponse], error) {
	out := &semperv1.FindLocalModelsResponse{}
	src := s.opt.AskModels
	if src == nil || src.Unavailable() != "" {
		return connect.NewResponse(out), nil
	}
	found, err := src.Find(ctx, req.Msg.BaseUrl)
	if err != nil {
		return nil, refuse(connect.CodeInvalidArgument, sentenceOf(err.Error()))
	}
	for _, f := range found {
		srv := &semperv1.LocalModelServer{Name: f.Name, BaseUrl: f.BaseURL}
		for _, m := range f.Models {
			srv.Models = append(srv.Models, &semperv1.LocalModel{Name: m.Name, SizeBytes: m.Size, NoTools: m.NoTools, RoomTokens: m.Room})
		}
		out.Servers = append(out.Servers, srv)
	}
	return connect.NewResponse(out), nil
}

// FindInstalledAgents looks for the programs on this computer that Semper can
// think with (DECISIONS 395). Nothing where no model can be set up.
func (s *Service) FindInstalledAgents(ctx context.Context, _ *connect.Request[semperv1.FindInstalledAgentsRequest]) (*connect.Response[semperv1.FindInstalledAgentsResponse], error) {
	out := &semperv1.FindInstalledAgentsResponse{}
	src := s.opt.AskModels
	if src == nil || src.Unavailable() != "" {
		return connect.NewResponse(out), nil
	}
	found, err := src.Installed(ctx)
	if err != nil {
		return nil, internal("find installed agents", err)
	}
	for _, f := range found {
		a := &semperv1.InstalledAgent{Where: f.Where, Name: f.Name, State: installedStates[f.State], Line: f.Line}
		for _, m := range f.Models {
			a.Models = append(a.Models, &semperv1.InstalledModel{Id: m.ID, Name: m.Name, First: m.First})
		}
		out.Agents = append(out.Agents, a)
	}
	return connect.NewResponse(out), nil
}

var installedStates = map[codexapp.State]semperv1.InstalledAgentState{
	codexapp.Ready:     semperv1.InstalledAgentState_INSTALLED_AGENT_STATE_READY,
	codexapp.Missing:   semperv1.InstalledAgentState_INSTALLED_AGENT_STATE_MISSING,
	codexapp.SignedOut: semperv1.InstalledAgentState_INSTALLED_AGENT_STATE_SIGNED_OUT,
	codexapp.Old:       semperv1.InstalledAgentState_INSTALLED_AGENT_STATE_OLD,
	codexapp.Other:     semperv1.InstalledAgentState_INSTALLED_AGENT_STATE_OTHER,
	codexapp.Failed:    semperv1.InstalledAgentState_INSTALLED_AGENT_STATE_FAILED,
}

// setFailed says why a setup was refused, in one sentence and never with the key.
func setFailed(err error, setup askmodel.Setup) error {
	model := askmodel.Name(setup.Model, setup.Where)
	if setup.Where == askmodel.Codex {
		what, todo := askmodel.CodexTrouble(err, setup.Model)
		if what == "" {
			return internal("ask model", err)
		}
		if todo == "" {
			todo = "Try again"
		} else {
			todo += ", then try again"
		}
		return refuse(connect.CodeFailedPrecondition, what+". "+todo+".")
	}
	switch kind := askmodel.KindOf(err); {
	case setup.Where == askmodel.Local && kind == askmodel.FailRequest:
		return refuse(connect.CodeFailedPrecondition, "The model server at "+setup.Host()+" does not have "+setup.Model+". Pick a model it lists.")
	case kind == askmodel.FailNoTools:
		return refuse(connect.CodeFailedPrecondition, setup.Model+" cannot use tools, and Semper needs that to read and to ask you. Pick another model.")
	case kind == askmodel.FailElsewhere:
		return refuse(connect.CodeFailedPrecondition, setup.Model+" runs on another company's computers, not on this one. Pick a model that runs here.")
	case setup.Where == askmodel.Local:
		return refuse(connect.CodeFailedPrecondition, "Semper cannot reach a model server at "+setup.Host()+". Start Ollama or LM Studio, then try again.")
	case kind == askmodel.FailAuth:
		return refuse(connect.CodeFailedPrecondition, "Anthropic refused this key. Copy it again from the Claude Console.")
	case kind == askmodel.FailCredit:
		return refuse(connect.CodeFailedPrecondition, "This key works, but its account is out of credit, or reached its spend limit. Fix that in the Claude Console, under Billing.")
	case kind == askmodel.FailRequest || kind == askmodel.FailModel:
		return refuse(connect.CodeFailedPrecondition, "This key cannot use "+model+". Check its workspace in the Claude Console.")
	case kind == askmodel.FailRate || kind == askmodel.FailBusy:
		return refuse(connect.CodeUnavailable, "Anthropic is busy right now. Try again in a minute.")
	case kind == askmodel.FailDown || kind == askmodel.FailTimedOut:
		return refuse(connect.CodeUnavailable, "Semper could not reach api.anthropic.com. Check the connection and try again.")
	}
	return internal("ask model", err)
}

// sentenceOf starts s with a capital and ends it with a period.
func sentenceOf(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	s = string(r)
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}

// AskSemperStream answers in words with the model the person set up, from
// Semper's own data (DECISIONS 159). It records nothing and sends nothing to
// any agent; the model's tools only read. With no model, or when the model
// cannot answer, it ends with the rules' answer and says why.
func (s *Service) AskSemperStream(ctx context.Context, req *connect.Request[semperv1.AskSemperStreamRequest], stream *connect.ServerStream[semperv1.AskSemperStreamResponse]) error {
	m := req.Msg
	loc, lastVisit, err := askInputs(m.Text, m.TimeZone, m.LastVisit)
	if err != nil {
		return err
	}
	if err := checkAbout(m.AboutBotKey); err != nil {
		return err
	}
	now := s.opt.Now()
	answer := func(a *semperv1.ModelAnswer) error {
		return stream.Send(&semperv1.AskSemperStreamResponse{Event: &semperv1.AskSemperStreamResponse_Answer{Answer: a}})
	}
	rules := func(fallback string) error {
		local, err := s.rulesAnswer(ctx, m.Text, m.AboutBotKey, now, loc, lastVisit)
		if err != nil {
			return err
		}
		return answer(&semperv1.ModelAnswer{Local: local, Fallback: fallback})
	}
	src := s.opt.AskModels
	if src == nil {
		return rules("")
	}
	setup, _ := src.Current()
	if !setup.On() {
		return rules("")
	}
	question := strings.TrimSpace(askWord.ReplaceAllString(m.Text, ""))
	if question == "" {
		return refuse(connect.CodeInvalidArgument, "Ask a question.")
	}
	if m.AboutBotKey != "" {
		// Asked in an agent's thread: the model hears which agent (DECISIONS 211).
		question = s.aboutAgent(ctx, m.AboutBotKey) + question
	}
	model, err := src.Open(ctx)
	var res askmodel.Answer
	if err == nil {
		res, err = askmodel.Ask(ctx, askmodel.Options{
			Model: model,
			Read: func(ctx context.Context, fn func(engine.Queryer) error) error {
				return readTx(ctx, s.opt.Reader, fn)
			},
			Now: now, Loc: loc, LastVisit: lastVisit, Logger: s.opt.Logger,
			Progress: func(line string) {
				_ = stream.Send(&semperv1.AskSemperStreamResponse{Event: &semperv1.AskSemperStreamResponse_Progress{Progress: line + "…"}})
			},
			Draft: func(restart bool, text string) {
				_ = stream.Send(&semperv1.AskSemperStreamResponse{Event: &semperv1.AskSemperStreamResponse_Draft{Draft: &semperv1.AskDraft{Restart: restart, Text: text}}})
			},
		}, question)
	}
	if err != nil {
		if ctx.Err() != nil && askmodel.KindOf(err) != askmodel.FailTimedOut {
			return ctx.Err() // the person went away
		}
		s.opt.Logger.Warn("ask: the model did not answer", "where", setup.Where, "model", setup.Model, "kind", askmodel.KindOf(err), "err", err)
		_, limit := askmodel.TimeLimit(setup.Where)
		return rules(askmodel.Fallback(err, setup, limit))
	}
	name := askmodel.Name(setup.Model, setup.Where)
	if res.Model != "" && res.Model != setup.Model {
		name = askmodel.Name(res.Model, setup.Where)
	}
	out := &semperv1.ModelAnswer{Text: res.Text, Byline: askmodel.Byline(name, res.Tokens, res.Calls > 0), Model: res.Model,
		Tokens: res.Tokens, ToolCalls: int32(res.Calls)}
	for _, r := range res.Sources {
		out.Sources = append(out.Sources, toAnswerRow(r))
	}
	return answer(out)
}

// aboutAgent is what a question asked in an agent's thread starts with for the
// model: the agent's name and key, so its tools look there first.
func (s *Service) aboutAgent(ctx context.Context, key string) string {
	name := key
	if p, id, ok := SplitBotKey(key); ok {
		if b, found, err := engine.BotByID(ctx, steady{s.opt.Reader}, p, id); err == nil && found && b.Name != "" {
			name = b.Name + " (" + key + ")"
		}
	}
	return "About the agent " + name + ": "
}
