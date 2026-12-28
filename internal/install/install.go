// Package install holds install.sh, the one-command install (DECISIONS 375),
// and knows how this Semper got on this computer, so the app, `semper doctor`
// and `semper update` name the way to update that fits (DECISIONS 377). The
// release holds the same file (.github/workflows/release.yml).
package install

import (
	_ "embed"
	"path/filepath"
	"strings"
)

// Script is install.sh, whole.
//
//go:embed install.sh
var Script string

// Line installs Semper, or updates it.
const Line = "curl -fsSL https://github.com/dalton-hq/semper/releases/latest/download/install.sh | sh"

// How is how a Semper got on a computer.
type How int

const (
	// Other is a way with no one line to update it: the Windows installer,
	// the .deb, the AppImage, or one Semper does not know.
	Other How = iota
	// App is Semper.app on a Mac, from the DMG or install.sh.
	App
	// Command is the semper command in a folder, from install.sh or an archive.
	Command
	// Cask is Semper.app from Homebrew.
	Cask
	// Formula is the semper command from Homebrew.
	Formula
)

// Place is where a Semper is and how it got there.
type Place struct {
	How How
	// Folder is what holds Semper.app or the semper command, when install.sh updates it.
	Folder string
}

// inApp is where the semper program is in Semper.app.
const inApp = "/Semper.app/Contents/Resources/bin/semper"

// casks are where Homebrew notes that it installed Semper.app.
var casks = []string{"/opt/homebrew/Caskroom/semper-app", "/usr/local/Caskroom/semper-app"}

// Find tells how the semper program at path, with its links followed, got
// there. exists reports whether a path is there.
func Find(path, goos string, exists func(string) bool) Place {
	switch {
	case path == "" || goos == "windows":
		return Place{}
	case strings.HasSuffix(path, inApp):
		for _, c := range casks {
			if exists(c) {
				return Place{How: Cask}
			}
		}
		return Place{How: App, Folder: strings.TrimSuffix(path, inApp)}
	case strings.Contains(path, "/Cellar/semper/"):
		return Place{How: Formula}
	case strings.HasSuffix(path, "/resources/bin/semper"): // electron-builder's Linux packages
		return Place{}
	}
	return Place{How: Command, Folder: filepath.Dir(path)}
}

// UpdateCommand is the one line that updates this Semper, or empty when there is none.
func (p Place) UpdateCommand() string {
	switch p.How {
	case App: // whoever dragged it out of the DMG may have no semper on their PATH
		return Line
	case Command:
		return "semper update"
	case Cask:
		return "brew upgrade --cask semper-app"
	case Formula:
		return "brew upgrade semper"
	}
	return ""
}

// ScriptArgs are install.sh's options to update this Semper where it is. Nil
// when the script is not the way.
func (p Place) ScriptArgs() []string {
	switch p.How {
	case App:
		return []string{"--app-dir", p.Folder}
	case Command:
		return []string{"--cli", "--bin-dir", p.Folder}
	}
	return nil
}
