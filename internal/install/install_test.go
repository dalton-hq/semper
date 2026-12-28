package install

import (
	"slices"
	"strings"
	"testing"
)

func TestHowThisSemperGotHere(t *testing.T) {
	there := func(paths ...string) func(string) bool {
		return func(p string) bool { return slices.Contains(paths, p) }
	}
	tests := []struct {
		name, goos, program string
		exists              func(string) bool
		how                 How
		folder              string
		command             string
	}{
		{"the Mac app, from the DMG or the install command", "darwin", "/Applications/Semper.app/Contents/Resources/bin/semper", there(),
			App, "/Applications", "curl -fsSL https://github.com/dalton-hq/semper/releases/latest/download/install.sh | sh"},
		{"the Mac app in the person's own folder", "darwin", "/Users/x/Applications/Semper.app/Contents/Resources/bin/semper", there(),
			App, "/Users/x/Applications", "curl -fsSL https://github.com/dalton-hq/semper/releases/latest/download/install.sh | sh"},
		{"the Mac app from Homebrew", "darwin", "/Applications/Semper.app/Contents/Resources/bin/semper", there("/opt/homebrew/Caskroom/semper-app"),
			Cask, "", "brew upgrade --cask semper-app"},
		{"the command from Homebrew on a Mac", "darwin", "/opt/homebrew/Cellar/semper/0.1.0/bin/semper", there(),
			Formula, "", "brew upgrade semper"},
		{"the command from Homebrew on Linux", "linux", "/home/linuxbrew/.linuxbrew/Cellar/semper/0.1.0/bin/semper", there(),
			Formula, "", "brew upgrade semper"},
		{"the command on Linux", "linux", "/home/x/.local/bin/semper", there(),
			Command, "/home/x/.local/bin", "semper update"},
		{"the command alone on a Mac", "darwin", "/Users/x/.local/bin/semper", there("/opt/homebrew/Caskroom/semper-app"),
			Command, "/Users/x/.local/bin", "semper update"},
		{"the Linux app from the .deb", "linux", "/opt/Semper/resources/bin/semper", there(), Other, "", ""},
		{"the Linux app from the AppImage", "linux", "/tmp/.mount_SemperAb12/resources/bin/semper", there(), Other, "", ""},
		{"Windows", "windows", `C:\Users\x\AppData\Local\Programs\Semper\resources\bin\semper.exe`, there(), Other, "", ""},
		{"nobody knows", "linux", "", there(), Other, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Find(tt.program, tt.goos, tt.exists)
			if got.How != tt.how || got.Folder != tt.folder {
				t.Errorf("Find = %+v, want how %d in %q", got, tt.how, tt.folder)
			}
			if c := got.UpdateCommand(); c != tt.command {
				t.Errorf("UpdateCommand = %q, want %q", c, tt.command)
			}
		})
	}
}

func TestTheScriptUpdatesThePlaceItIsIn(t *testing.T) {
	for _, tt := range []struct {
		place Place
		want  []string
	}{
		{Place{How: App, Folder: "/Applications"}, []string{"--app-dir", "/Applications"}},
		{Place{How: Command, Folder: "/srv/my tools"}, []string{"--cli", "--bin-dir", "/srv/my tools"}},
		{Place{How: Formula}, nil},
		{Place{How: Other}, nil},
	} {
		if got := tt.place.ScriptArgs(); !slices.Equal(got, tt.want) {
			t.Errorf("ScriptArgs(%+v) = %q, want %q", tt.place, got, tt.want)
		}
	}
}

// The script inside semper is the one the website serves (pages.yml), whole.
func TestTheScriptIsInside(t *testing.T) {
	if !strings.HasPrefix(Script, "#!/bin/sh\n") || !strings.HasSuffix(Script, "\n{ main \"$@\"; }\n") {
		t.Errorf("Script is not install.sh whole: %.40q ... %.40q", Script, Script[max(0, len(Script)-40):])
	}
	if !strings.Contains(Script, Line) {
		t.Errorf("install.sh does not say how to run it: %q", Line)
	}
	for _, p := range append(Place{How: App}.ScriptArgs(), Place{How: Command}.ScriptArgs()...) {
		if strings.HasPrefix(p, "--") && !strings.Contains(Script, "\n  "+p) {
			t.Errorf("install.sh has no option %s", p)
		}
	}
}
