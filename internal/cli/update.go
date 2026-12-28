package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dalton-hq/semper/internal/install"
	"github.com/dalton-hq/semper/internal/versioncheck"
)

// newUpdateCmd is `semper update` (DECISIONS 377): install.sh from inside this
// program, run where this Semper is. The script downloads the newest release
// and makes the same checks as a first install. Only a person runs it: nothing
// in Semper starts it.
func newUpdateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "update",
		Short: "Update Semper to the newest release",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			d := depsFrom(cmd.Context())
			if !versioncheck.IsRelease(version) {
				return plain("This semper was built from source, so there is no release to update it to. Pull and build it again, or install a release: " + install.Line)
			}
			place := whereIs(d)
			args := place.ScriptArgs()
			switch {
			case args != nil:
				return d.RunScript(cmd.Context(), install.Script, args, cmd.OutOrStdout(), cmd.ErrOrStderr())
			case place.UpdateCommand() != "":
				return plain("Homebrew installed this Semper. Update it with: " + place.UpdateCommand())
			}
			return plain("Download the newest Semper at " + versioncheck.ReleasePage + " and install it over this one.")
		},
	}
}

// whereIs is where this semper is and how it got there.
func whereIs(d Deps) install.Place {
	path, err := d.Executable()
	if err != nil {
		return install.Place{}
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	return install.Find(path, d.GOOS, func(p string) bool {
		_, err := os.Stat(p)
		return err == nil
	})
}

// runScript gives a shell script to sh on its standard input, as `curl | sh`
// does. The script says what went wrong itself: a failure is only its exit code.
func runScript(ctx context.Context, script string, args []string, out, errOut io.Writer) error {
	cmd := exec.CommandContext(ctx, "sh", append([]string{"-s", "--"}, args...)...)
	// Ctrl+C reaches the script too, which then puts things back as they were.
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(script), out, errOut
	err := cmd.Run()
	var failed *exec.ExitError
	if errors.As(err, &failed) {
		return Exit(failed.ExitCode())
	}
	if err != nil {
		return fmt.Errorf("run the install script: %w", err)
	}
	return nil
}
