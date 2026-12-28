package api

import (
	"context"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
)

// Where a command came from (DECISIONS 207). The app says which it is, the
// desktop app or a browser tab, since both reach the same port; a call on
// the control socket is the terminal, whatever it says, because only a
// process of the same user reaches it and the CLI is the only one that does.

type clientKey struct{}

// FromTerminal marks ctx as a call on the control socket: every command it
// carries came from the CLI.
func FromTerminal(ctx context.Context) context.Context {
	return context.WithValue(ctx, clientKey{}, engine.ClientCLI)
}

var clientWords = map[semperv1.Client]string{
	semperv1.Client_CLIENT_DESKTOP:  engine.ClientDesktop,
	semperv1.Client_CLIENT_BROWSER:  engine.ClientBrowser,
	semperv1.Client_CLIENT_CLI:      engine.ClientCLI,
	semperv1.Client_CLIENT_PHONE:    engine.ClientPhone,
	semperv1.Client_CLIENT_COMPUTER: engine.ClientComputer,
}

var clientOfWords = map[string]semperv1.Client{
	engine.ClientDesktop:  semperv1.Client_CLIENT_DESKTOP,
	engine.ClientBrowser:  semperv1.Client_CLIENT_BROWSER,
	engine.ClientCLI:      semperv1.Client_CLIENT_CLI,
	engine.ClientPhone:    semperv1.Client_CLIENT_PHONE,
	engine.ClientComputer: semperv1.Client_CLIENT_COMPUTER,
}

// clientOf is where a command came from: the terminal for a call on the
// socket, else what the request says; "" when it says nothing known. On
// the device door, stamp then sets it from the device's key.
func clientOf(ctx context.Context, said semperv1.Client) string {
	if c, ok := ctx.Value(clientKey{}).(string); ok {
		return c
	}
	return clientWords[said]
}
