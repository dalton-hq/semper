// Package cli holds the semper subcommands (ARCHITECTURE section 3).
package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dalton-hq/semper/internal/config"
)

// Execute runs the semper command line with args (without the program name).
func Execute(ctx context.Context, args []string, deps Deps) error {
	deps = deps.fill()
	if err := moveFormer(deps); err != nil {
		return err
	}
	root := newRoot(deps)
	root.SetArgs(args)
	return root.ExecuteContext(context.WithValue(ctx, ctxKey{}, deps))
}

// moveFormer carries the home and database from before a rename forward and
// says what moved (DECISIONS 070). While a daemon from before the rename still
// runs on them, it stops: a new home made now would keep the old data out.
func moveFormer(deps Deps) error {
	moved, err := config.MoveFormer(deps.Getenv, deps.UserHome, deps.SocketAnswers)
	var fr *config.FormerRunning
	if errors.As(err, &fr) {
		return plain(fmt.Sprintf("%s still runs on %s. Quit it (the %s app, or %s serve), then try again: your data moves then.",
			fr.Product, tilde(fr.Home, deps.UserHome), fr.Product, strings.ToLower(fr.Product)))
	}
	for _, m := range moved {
		if filepath.Dir(m.From) == filepath.Dir(m.To) && filepath.Base(m.To) == config.Current.DB {
			fmt.Fprintf(deps.Stderr, "Moved %s to %s in %s.\n", filepath.Base(m.From), filepath.Base(m.To), tilde(filepath.Dir(m.To), deps.UserHome))
			continue
		}
		fmt.Fprintf(deps.Stderr, "Moved %s to %s: %s is now %s.\n", tilde(m.From, deps.UserHome), tilde(m.To, deps.UserHome), formerProduct(m.From), config.Name)
	}
	if err != nil {
		fmt.Fprintf(deps.Stderr, "%s could not move its old data: %v\n", config.Name, err)
	}
	return nil
}

// formerProduct is the product a former home belonged to.
func formerProduct(home string) string {
	for _, f := range config.Former {
		if filepath.Base(home) == f.Home {
			return f.Product
		}
	}
	return "it"
}

// tilde shows a path in the user's home as ~/...
func tilde(path, userHome string) string {
	if userHome != "" {
		if rel, err := filepath.Rel(userHome, path); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			return "~/" + rel
		}
	}
	return path
}

func newRoot(deps Deps) *cobra.Command {
	root := &cobra.Command{
		Use:           "semper",
		Short:         "Semper watches your bots and tells you what needs you.",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetIn(deps.Stdin)
	root.SetOut(deps.Stdout)
	root.SetErr(deps.Stderr)
	root.CompletionOptions.DisableDefaultCmd = true

	root.AddCommand(newBotCmd(), newConnectCmd(), newVersionCmd(), newReplayCmd(),
		newServeCmd(), newOpenCmd(), newDoctorCmd(), newHermesCmd(), newDutyCmd(), newHookCmd(), newGroupCmd(), newAskCmd(), newClaudeCmd(), newStopCmd(),
		newPairCmd(), newDevicesCmd(), newUpdateCmd())
	return root
}
