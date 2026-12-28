package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dalton-hq/semper/internal/config"
)

func run(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err = Execute(context.Background(), args, Deps{Stdout: &out, Stderr: &errOut})
	return out.String(), errOut.String(), err
}

func TestVersionCommand(t *testing.T) {
	tests := []struct {
		name    string
		version string
		commit  string
		channel string
		want    string
	}{
		{name: "dev build", version: "", commit: "", want: "semper dev\n"},
		{name: "release", version: "v0.1.0", commit: "", want: "semper v0.1.0\n"},
		{name: "release with commit", version: "v0.1.0", commit: "abc1234", want: "semper v0.1.0 (abc1234)\n"},
		{name: "the installed app's daemon", version: "v0.1.0", commit: "abc1234", channel: "release", want: "semper v0.1.0 (abc1234, release build)\n"},
		{name: "release build without a commit", version: "v0.1.0", channel: "release", want: "semper v0.1.0 (release build)\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			restore := setBuildInfo(tt.version, tt.commit, tt.channel)
			defer restore()

			out, errOut, err := run(t, "version")
			if err != nil {
				t.Fatalf("version: %v", err)
			}
			if out != tt.want {
				t.Errorf("stdout = %q, want %q", out, tt.want)
			}
			if errOut != "" {
				t.Errorf("stderr = %q, want empty", errOut)
			}
		})
	}
}

// TestSecurityThereIsNoProbeCommand: Semper never runs a live test of a
// platform's undocumented call, and its CLI offers no way to.
func TestSecurityThereIsNoProbeCommand(t *testing.T) {
	for _, c := range newRoot(Deps{}.fill()).Commands() {
		if c.Name() == "probe" || c.HasAlias("probe") {
			t.Errorf("semper has a %q command", c.Name())
		}
	}
	if _, _, err := run(t, "probe", "SomeCall", "--agent", "a1"); err == nil || !strings.Contains(err.Error(), `unknown command "probe"`) {
		t.Errorf("semper probe: %v, want an unknown command", err)
	}
	out, _, err := run(t, "--help")
	if err != nil {
		t.Fatalf("--help: %v", err)
	}
	if strings.Contains(strings.ToLower(out), "probe") {
		t.Errorf("--help mentions a probe:\n%s", out)
	}
}

// setBuildInfo swaps the link-time build values for a test.
func setBuildInfo(v, c, ch string) (restore func()) {
	oldV, oldC, oldCh := version, commit, channel
	version, commit, channel = v, c, ch
	return func() { version, commit, channel = oldV, oldC, oldCh }
}

// former is the newest former name that differs from the current one: before
// the sweep that retires a name, that is the one before it.
func former(t *testing.T) config.Names {
	t.Helper()
	for _, f := range config.Former {
		if f.Home != config.Current.Home {
			return f
		}
	}
	t.Fatal("no former name")
	return config.Names{}
}

func TestStartMovesTheFormerHomeAndSaysSo(t *testing.T) {
	f := former(t)
	user := t.TempDir()
	if err := os.MkdirAll(filepath.Join(user, f.Home), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(user, f.Home, f.DB), []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	var errOut bytes.Buffer
	nobody := func(string) bool { return false }
	if err := Execute(context.Background(), []string{"version"}, Deps{Stderr: &errOut, UserHome: user, SocketAnswers: nobody}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(user, config.Current.Home, config.Current.DB)); err != nil || string(b) != "db" {
		t.Fatalf("the database did not move: %q, %v", b, err)
	}
	for _, want := range []string{
		"Moved ~/" + f.Home + " to ~/" + config.Current.Home + ": " + f.Product + " is now " + config.Name + ".",
		"Moved " + f.DB + " to " + config.Current.DB + " in ~/" + config.Current.Home + ".",
	} {
		if !strings.Contains(errOut.String(), want) {
			t.Errorf("stderr = %q, want %q", errOut.String(), want)
		}
	}
}

func TestStartStopsWhileAFormerDaemonRuns(t *testing.T) {
	f := former(t)
	user := t.TempDir()
	if err := os.MkdirAll(filepath.Join(user, f.Home), 0o700); err != nil {
		t.Fatal(err)
	}
	running := func(string) bool { return true }
	err := Execute(context.Background(), []string{"version"}, Deps{UserHome: user, SocketAnswers: running})
	if err == nil || !strings.Contains(err.Error(), f.Product+" still runs on ~/"+f.Home+". Quit it") {
		t.Fatalf("err = %v, want a plain refusal", err)
	}
	if _, err := os.Stat(filepath.Join(user, config.Current.Home)); !os.IsNotExist(err) {
		t.Errorf("the new home was made anyway: %v", err)
	}
}
