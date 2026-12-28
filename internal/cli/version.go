package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

// Set at link time by `make build`:
//
//	-X github.com/dalton-hq/semper/internal/cli.version=v0.1.0
//	-X github.com/dalton-hq/semper/internal/cli.commit=abc1234
//	-X github.com/dalton-hq/semper/internal/cli.channel=release
//
// channel is "release" for the daemon inside the installed app (make
// desktop-app), and empty for every other build: a dev build.
var (
	version string
	commit  string
	channel string
)

// Version returns the version string shown by `semper version`.
func Version() string {
	v := version
	if v == "" {
		v = "dev"
	}
	var notes []string
	if commit != "" {
		notes = append(notes, commit)
	}
	if channel == "release" {
		notes = append(notes, "release build")
	}
	if len(notes) > 0 {
		v += " (" + strings.Join(notes, ", ") + ")"
	}
	return v
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "semper %s\n", Version())
			return err
		},
	}
}
