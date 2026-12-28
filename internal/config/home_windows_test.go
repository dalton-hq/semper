//go:build windows

package config

import (
	"os"
	"testing"
)

// On Windows the home is .semper in the user's folder (%USERPROFILE%), as on
// macOS and Linux. The tag-only CI job runs this on a Windows runner.
func TestTheHomeIsInTheUserFolderOnWindows(t *testing.T) {
	none := func(string) string { return "" }
	if got, want := ResolveHome(none, `C:\Users\me`), `C:\Users\me\.semper`; got != want {
		t.Errorf("ResolveHome = %q, want %q", got, want)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if home != os.Getenv("USERPROFILE") {
		t.Errorf("os.UserHomeDir = %q, want %%USERPROFILE%% (%q)", home, os.Getenv("USERPROFILE"))
	}
}
