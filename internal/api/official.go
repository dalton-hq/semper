package api

import (
	"context"
	"errors"
	"strings"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/grokofficial"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
)

// OfficialProvider is Grok Bot's official mode as a provider (DECISIONS 175).
const OfficialProvider provider.ID = grokofficial.ID

// Official is Grok Bot's official mode as the daemon runs it: Semper's MCP
// server, its key in the keychain, and each agent's way back. Errors are
// shown to the person, so they say what happened in plain words.
type Official interface {
	// Setup says what Settings shows. checkTailscale asks `tailscale status
	// --json`, which only reads.
	Setup(ctx context.Context, checkTailscale bool) (OfficialSetup, error)
	// TurnOn makes a key when there is none, or a new one when asked, keeps
	// it and starts the MCP server. key is set only when this call made one.
	TurnOn(ctx context.Context, newKey bool) (setup OfficialSetup, key string, err error)
	// TurnOff stops the MCP server and forgets the key.
	TurnOff(ctx context.Context) (OfficialSetup, error)
	// SetAgent sets up one agent's share link and webhook routine.
	SetAgent(ctx context.Context, change OfficialAgentChange) (OfficialSetup, error)
}

// OfficialSetup is what Settings shows about official mode. Never a key.
type OfficialSetup struct {
	Available     bool
	WhyNot        string
	On            bool
	Port          int
	ListenError   string
	HasKey        bool
	ConnectorURL  string
	Tailscale     *OfficialTailscale
	Agents        []OfficialAgent
	Demo          bool
	ServeCommand  string
	SkillMarkdown string
}

// OfficialTailscale is what `tailscale status --json` said.
type OfficialTailscale struct {
	Installed, LoggedIn bool
	DNSName, Problem    string
}

// OfficialAgent is one agent in official mode. Never its webhook key.
type OfficialAgent struct {
	Key, AppBotID, WebhookURL string
	HasWebhook                bool
	AgentLine, RoutineMessage string
}

// OfficialAgentChange is one SetOfficialAgent call, checked. WebhookKey is
// write only.
type OfficialAgentChange struct {
	Key           string
	ShareLink     string // an id from grokofficial.ShareLinkID, "" keeps, ClearShareLink clears
	WebhookURL    string
	WebhookKey    string
	RemoveWebhook bool
}

// ClearShareLink in OfficialAgentChange.ShareLink forgets an agent's share link.
const ClearShareLink = "-"

// AutoReviewRule is the rule the person adds in Grok Bot, in their words.
const AutoReviewRule = "Allow automatically when calling the Semper connector's tools."

func (s *Service) official() (Official, error) {
	if s.opt.Official == nil {
		return nil, refuse(connect.CodeUnavailable, "This Semper cannot run official mode for Grok Bot while it runs.")
	}
	return s.opt.Official, nil
}

// GetOfficialSetup says what Settings shows about official mode.
func (s *Service) GetOfficialSetup(ctx context.Context, req *connect.Request[semperv1.GetOfficialSetupRequest]) (*connect.Response[semperv1.GetOfficialSetupResponse], error) {
	o, err := s.official()
	if err != nil {
		return nil, err
	}
	st, err := o.Setup(ctx, req.Msg.CheckTailscale)
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	return connect.NewResponse(&semperv1.GetOfficialSetupResponse{Setup: toOfficialSetup(st)}), nil
}

// SetUpOfficial turns official mode on. The key is in the answer once.
func (s *Service) SetUpOfficial(ctx context.Context, req *connect.Request[semperv1.SetUpOfficialRequest]) (*connect.Response[semperv1.SetUpOfficialResponse], error) {
	o, err := s.official()
	if err != nil {
		return nil, err
	}
	st, key, err := o.TurnOn(ctx, req.Msg.NewKey)
	if err != nil {
		s.opt.Logger.Warn("could not turn official mode on", "err", err)
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	return connect.NewResponse(&semperv1.SetUpOfficialResponse{Setup: toOfficialSetup(st), Key: key}), nil
}

// TurnOffOfficial stops the MCP server and forgets the key.
func (s *Service) TurnOffOfficial(ctx context.Context, _ *connect.Request[semperv1.TurnOffOfficialRequest]) (*connect.Response[semperv1.TurnOffOfficialResponse], error) {
	o, err := s.official()
	if err != nil {
		return nil, err
	}
	st, err := o.TurnOff(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	return connect.NewResponse(&semperv1.TurnOffOfficialResponse{Setup: toOfficialSetup(st)}), nil
}

// SetOfficialAgent sets up one agent. Where its webhook may live is checked
// before anything is kept (grokofficial.DefaultPolicy); the key is write
// only: no answer, log or error carries it.
func (s *Service) SetOfficialAgent(ctx context.Context, req *connect.Request[semperv1.SetOfficialAgentRequest]) (*connect.Response[semperv1.SetOfficialAgentResponse], error) {
	o, err := s.official()
	if err != nil {
		return nil, err
	}
	m := req.Msg
	invalid := func(err error) error { return connect.NewError(connect.CodeInvalidArgument, err) }
	key, err := normalize.AgentKey(m.Key)
	if err != nil {
		return nil, invalid(err)
	}
	c := OfficialAgentChange{Key: key, RemoveWebhook: m.RemoveWebhook}
	switch link := strings.TrimSpace(m.ShareLink); link {
	case "", ClearShareLink:
		c.ShareLink = link
	default:
		if c.ShareLink, err = grokofficial.ShareLinkID(link); err != nil {
			return nil, invalid(err)
		}
	}
	url, hookKey := strings.TrimSpace(m.WebhookUrl), strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(m.WebhookKey), "Bearer "))
	switch {
	case m.RemoveWebhook && (url != "" || hookKey != ""):
		return nil, invalid(errors.New("remove the webhook, or paste a new one, not both"))
	case url == "" && hookKey != "":
		return nil, invalid(errors.New("paste the routine's webhook address with its key"))
	case url != "":
		if c.WebhookURL, err = grokofficial.DefaultPolicy.WebhookURL(url); err != nil {
			return nil, invalid(err)
		}
		if err := checkKey(hookKey, "paste the routine's key too, from its Webhook settings"); err != nil {
			return nil, invalid(err)
		}
		c.WebhookKey = hookKey
	}
	st, err := o.SetAgent(ctx, c)
	if err != nil {
		msg := err.Error()
		if hookKey != "" {
			msg = strings.ReplaceAll(msg, hookKey, "[redacted]")
		}
		s.opt.Logger.Warn("could not set up an official agent", "agent", key, "err", msg)
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New(msg))
	}
	return connect.NewResponse(&semperv1.SetOfficialAgentResponse{Setup: toOfficialSetup(st)}), nil
}

func toOfficialSetup(st OfficialSetup) *semperv1.OfficialSetup {
	out := &semperv1.OfficialSetup{
		Available: st.Available, WhyNot: st.WhyNot, On: st.On, Port: int32(st.Port), ListenError: st.ListenError, HasKey: st.HasKey,
		HeaderName: "Authorization", HeaderPrefix: "Bearer ", ServeCommand: st.ServeCommand, ConnectorUrl: st.ConnectorURL,
		Skill: st.SkillMarkdown, AutoReviewRule: AutoReviewRule, Demo: st.Demo, Agents: []*semperv1.OfficialAgent{},
	}
	if t := st.Tailscale; t != nil {
		out.Tailscale = &semperv1.OfficialTailscale{Installed: t.Installed, LoggedIn: t.LoggedIn, DnsName: t.DNSName, Problem: t.Problem}
	}
	for _, a := range st.Agents {
		out.Agents = append(out.Agents, &semperv1.OfficialAgent{Key: a.Key, BotKey: BotKey(OfficialProvider, a.Key), AppBotId: a.AppBotID,
			HasWebhook: a.HasWebhook, WebhookUrl: a.WebhookURL, AgentLine: a.AgentLine, RoutineMessage: a.RoutineMessage})
	}
	return out
}
