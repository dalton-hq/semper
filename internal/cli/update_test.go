package cli

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/dalton-hq/semper/internal/install"
)

// runUpdate runs `semper update` as the program at path, with a script that
// only notes how it was called.
func runUpdate(t *testing.T, path, goos string, scriptErr error) (r *cliRun, args []string, script string, err error) {
	t.Helper()
	r = newCLIRun()
	d := r.deps(shortHome(t))
	d.GOOS = goos
	d.Executable = func() (string, error) { return path, nil }
	d.RunScript = func(_ context.Context, s string, a []string, _, _ io.Writer) error {
		script, args = s, a
		return scriptErr
	}
	err = Execute(context.Background(), []string{"update"}, d)
	return r, args, script, err
}

func TestUpdateRunsTheInstallScriptWhereSemperIs(t *testing.T) {
	withVersion(t, "0.1.0")
	for _, tt := range []struct {
		name, goos, path string
		want             []string
	}{
		{"the command", "linux", "/home/x/.local/bin/semper", []string{"--cli", "--bin-dir", "/home/x/.local/bin"}},
		{"the Mac app", "darwin", "/Users/x/Applications/Semper.app/Contents/Resources/bin/semper", []string{"--app-dir", "/Users/x/Applications"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, args, script, err := runUpdate(t, tt.path, tt.goos, nil)
			if err != nil {
				t.Fatal(err)
			}
			if script != install.Script || !slices.Equal(args, tt.want) {
				t.Errorf("ran a script of %d bytes with %q, want install.sh with %q", len(script), args, tt.want)
			}
		})
	}
}

func TestUpdateSaysWhoElseUpdatesSemper(t *testing.T) {
	withVersion(t, "0.1.0")
	for _, tt := range []struct{ name, goos, path, want string }{
		{"Homebrew", "darwin", "/opt/homebrew/Cellar/semper/0.1.0/bin/semper", "Homebrew installed this Semper. Update it with: brew upgrade semper"},
		{"a .deb", "linux", "/opt/Semper/resources/bin/semper", "https://github.com/dalton-hq/semper/releases/latest"},
		{"Windows", "windows", `C:\Semper\resources\bin\semper.exe`, "https://github.com/dalton-hq/semper/releases/latest"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, _, script, err := runUpdate(t, tt.path, tt.goos, nil)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
			if script != "" {
				t.Error("it ran the script anyway")
			}
		})
	}
}

// A build from source is the person's own: a release never takes its place unasked.
func TestUpdateLeavesABuildFromSourceAlone(t *testing.T) {
	for _, v := range []string{"", "0.1.0-3-g62e436d", "0.0.0-412-g62e436d"} {
		withVersion(t, v)
		_, _, script, err := runUpdate(t, "/home/x/semper/bin/semper", "linux", nil)
		if err == nil || !strings.Contains(err.Error(), "built from source") || script != "" {
			t.Errorf("version %q: err = %v, ran the script: %v", v, err, script != "")
		}
	}
}

// The script said what went wrong in its own sentence, so semper adds nothing.
func TestUpdatePassesTheScriptsFailureOn(t *testing.T) {
	withVersion(t, "0.1.0")
	_, _, _, err := runUpdate(t, "/home/x/.local/bin/semper", "linux", Exit(1))
	var exit Exit
	if !errors.As(err, &exit) || exit != 1 {
		t.Errorf("err = %v, want Exit(1)", err)
	}
}

// The real runner: sh reads the script from its standard input, as `curl | sh` has it.
func TestRunScript(t *testing.T) {
	var out, errOut strings.Builder
	if err := runScript(context.Background(), `echo "$1|$2"; echo no >&2; exit 3`, []string{"--bin-dir", "a b"}, &out, &errOut); err == nil {
		t.Fatal("exit 3 is no error")
	} else if exit := Exit(0); !errors.As(err, &exit) || exit != 3 {
		t.Errorf("err = %v, want Exit(3)", err)
	}
	if out.String() != "--bin-dir|a b\n" || errOut.String() != "no\n" {
		t.Errorf("out = %q, err = %q", out.String(), errOut.String())
	}
}
