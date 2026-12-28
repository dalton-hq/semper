package api

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	"github.com/dalton-hq/semper/internal/provider/endpoint"
	"github.com/dalton-hq/semper/internal/provider/hermes"
)

// ConnectRequest is one ConnectProvider call, checked: a Hermes base URL on
// this computer or an https one on another machine, no base URL for Claude, a
// routine's id for Claude Code routines. APIKey is write only.
type ConnectRequest struct {
	Provider      provider.ID
	BaseURL       string // hermes: the checked, normalized URL (DECISIONS 109); claude-routines: the routine's id
	APIKey        string
	Name          string // claude-routines: the routine's name in Semper
	EnvironmentID string // claude: where Semper starts its conversations, when chosen
	WorkspaceID   string // claude: the workspace Console links open in, checked; empty is the Default workspace
}

// Connector connects a provider that signs in with a key while Semper runs.
// Connect checks the key where it can, keeps it in the OS keychain, starts
// polling and returns what the daemon now runs. Its errors are shown to the
// person, so they say what happened in plain words; the service also takes
// the key out of them.
type Connector interface {
	Connect(ctx context.Context, req ConnectRequest) (ProviderInfo, error)
	// Disconnect forgets a provider's key; for claude-routines with a botID,
	// only that routine.
	Disconnect(ctx context.Context, p provider.ID, botID string) error
}

// keyed are the providers ConnectProvider takes, with what to paste. An
// empty paste takes no key: Claude Desktop's local tasks are files on this
// computer, read only (DECISIONS 087).
var keyed = map[provider.ID]struct{ name, paste string }{
	"hermes":          {"Hermes", "paste the API key: API_SERVER_KEY in ~/.hermes/.env"},
	"claude":          {"Claude", "paste a Claude API key from the Claude Console (platform.claude.com)"},
	"claude-routines": {"the routine", "paste the routine's token: claude.ai/code/routines shows it once, when you generate it"},
	"claude-desktop":  {"Claude Desktop", ""},
}

const (
	maxAPIKey      = 4096
	maxRoutineName = 80
)

var environmentID = regexp.MustCompile(`^env_[A-Za-z0-9]{1,64}$`)

// ConnectProvider connects a provider (docs/HERMES_API.md, docs/CLAUDE_API.md).
// Where the key goes is checked before anything is sent: this computer, or
// https to another machine, for Hermes (DECISIONS 059, 109), api.anthropic.com
// for Claude (DECISIONS 065). The key is write only: no answer, log or error
// carries it.
func (s *Service) ConnectProvider(ctx context.Context, req *connect.Request[semperv1.ConnectProviderRequest]) (*connect.Response[semperv1.ConnectProviderResponse], error) {
	m := req.Msg
	p := provider.ID(m.Provider)
	words, ok := keyed[p]
	if !ok {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("%q cannot be connected this way: use hermes, claude, claude-routines or claude-desktop", m.Provider))
	}
	if s.opt.Connector == nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("this Semper cannot connect providers while it runs. Use the semper command, then start Semper again"))
	}
	cr := ConnectRequest{Provider: p, APIKey: m.ApiKey}
	base := strings.TrimSpace(m.BaseUrl)
	switch p {
	case "hermes":
		if base == "" {
			base = hermes.DefaultURL
		}
		ep, err := endpoint.Parse(base)
		if err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New(hermes.RefusedAddress(err)))
		}
		cr.BaseURL = ep.String()
	case "claude":
		if base != "" && strings.TrimRight(base, "/") != claudeapi.BaseURL {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("only https://api.anthropic.com can receive a Claude key. Leave the address empty"))
		}
		cr.EnvironmentID = strings.TrimSpace(m.EnvironmentId)
		if cr.EnvironmentID != "" && !environmentID.MatchString(cr.EnvironmentID) {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("an environment id starts with env_, such as env_01abc. Leave it empty to let Semper choose"))
		}
		ws, err := claudeapi.ParseWorkspace(m.WorkspaceId)
		if err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, err)
		}
		cr.WorkspaceID = ws
	case "claude-routines":
		id, err := claudeapi.ParseRoutine(base)
		if err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("paste the routine's fire URL from claude.ai/code/routines: https://api.anthropic.com/v1/claude_code/routines/trig_.../fire"))
		}
		cr.BaseURL = id
		cr.Name = strings.Join(strings.Fields(m.Name), " ")
		if utf8.RuneCountInString(cr.Name) > maxRoutineName {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("a routine's name is at most %d characters", maxRoutineName))
		}
	case "claude-desktop":
		if base != "" || m.ApiKey != "" {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("local tasks of Claude Desktop take no key or address. Semper reads Claude's folder: ~/.claude, or dir under [claude_desktop] in config.toml"))
		}
	}
	if words.paste != "" {
		if err := checkKey(m.ApiKey, words.paste); err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, err)
		}
	}
	info, err := s.opt.Connector.Connect(ctx, cr)
	if err != nil {
		var ce *connect.Error
		code := connect.CodeFailedPrecondition
		if errors.As(err, &ce) {
			code = ce.Code()
		}
		msg := err.Error()
		if m.ApiKey != "" {
			msg = strings.ReplaceAll(msg, m.ApiKey, "[redacted]")
		}
		s.opt.Logger.Warn("could not connect a provider", "provider", p, "err", msg)
		return nil, connect.NewError(code, errors.New(msg))
	}
	st, err := s.status(ctx, info.ID)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&semperv1.ConnectProviderResponse{Status: st}), nil
}

// DisconnectProvider stops a provider and forgets its key, or removes one
// Claude Code routine. Its agents and history stay.
func (s *Service) DisconnectProvider(ctx context.Context, req *connect.Request[semperv1.DisconnectProviderRequest]) (*connect.Response[semperv1.DisconnectProviderResponse], error) {
	p := provider.ID(req.Msg.Provider)
	if _, ok := keyed[p]; !ok {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("%q cannot be disconnected this way", req.Msg.Provider))
	}
	bot := strings.TrimSpace(req.Msg.BotId)
	if bot != "" && p != "claude-routines" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("only a Claude Code routine can be removed on its own"))
	}
	if s.opt.Connector == nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("this Semper cannot disconnect providers while it runs. Use the semper command"))
	}
	if err := s.opt.Connector.Disconnect(ctx, p, bot); err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	return connect.NewResponse(&semperv1.DisconnectProviderResponse{}), nil
}

// checkKey refuses keys that cannot be a bearer token, without saying what
// the key was.
func checkKey(key, paste string) error {
	switch {
	case key == "":
		return errors.New(paste)
	case len(key) > maxAPIKey:
		return fmt.Errorf("that key is longer than %d characters", maxAPIKey)
	case strings.IndexFunc(key, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0:
		return errors.New("that key has spaces or line breaks in it. Copy only the key")
	}
	return nil
}

// status is one provider's status, as GetProviderStatus would say it.
func (s *Service) status(ctx context.Context, p provider.ID) (*semperv1.ProviderStatus, error) {
	provs, err := s.providers(ctx, steady{s.opt.Reader})
	if err != nil {
		return nil, err
	}
	for _, st := range provs {
		if st.Provider == string(p) {
			return st, nil
		}
	}
	return toProvider(engine.ProviderRow{Provider: p}, s.info(p)), nil
}
