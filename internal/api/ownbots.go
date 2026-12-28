package api

import (
	"context"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/localbot"
)

// OwnBots is how the person's own bots on this computer reach Semper
// (DECISIONS 353): the command in front of a script, or given to an agent.
type OwnBots struct {
	Command  string // the full path of the semper command, the same after an update
	Home     string // what SEMPER_HOME has to be; empty for the usual home
	Windows  bool
	UserHome string
}

// GetOwnBotSetup says which command connects a bot. There is nothing to turn
// on, and nothing here is secret: the command works for this user only.
func (s *Service) GetOwnBotSetup(context.Context, *connect.Request[semperv1.GetOwnBotSetupRequest]) (*connect.Response[semperv1.GetOwnBotSetupResponse], error) {
	o := s.opt.OwnBots
	if o.Command == "" {
		return nil, refuse(connect.CodeUnimplemented, "This Semper does not say where its command is.")
	}
	return connect.NewResponse(&semperv1.GetOwnBotSetupResponse{Command: o.Command, Home: o.Home, Windows: o.Windows, UserHome: o.UserHome,
		Prompt: localbot.Prompt(o.Command, o.Home)}), nil
}
