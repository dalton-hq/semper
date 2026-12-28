// Package tunnel runs Semper's own Cloudflare quick tunnel (DECISIONS 282):
// cloudflared, an outside program Semper starts in its own process group,
// carries the connector's door on 127.0.0.1 to a public https address on
// trycloudflare.com, with no account. Semper finds cloudflared on this
// computer, or downloads one pinned release checked against a SHA-256 in
// release.go; reads the address from cloudflared's own metrics endpoint on
// 127.0.0.1; writes the process's pid and metrics port in the Semper home, so
// a restart of Semper reuses a tunnel that still runs; and starts a new one
// when it dies. Cloudflare ends TLS, so it can read what passes through. No
// credential goes anywhere: Semper imports no Cloudflare code.
package tunnel

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// Look is where Find looks, and how.
type Look struct {
	GOOS string
	// Home is the Semper home: Semper downloads into <home>/bin.
	Home     string
	LookPath func(string) (string, error)
	Stat     func(string) (fs.FileInfo, error)
}

// HereLook is Look for this computer and this Semper home.
func HereLook(home string) Look {
	return Look{GOOS: runtime.GOOS, Home: home, LookPath: exec.LookPath, Stat: os.Stat}
}

// BinName is cloudflared's file name on goos.
func BinName(goos string) string {
	if goos == "windows" {
		return "cloudflared.exe"
	}
	return "cloudflared"
}

// BinDir is where Semper keeps the cloudflared it downloads.
func BinDir(home string) string { return filepath.Join(home, "bin") }

// Dirs are the folders Find looks in after PATH: where Homebrew puts
// cloudflared on Apple silicon and on Intel (and where Linux packages often
// do), then Semper's own bin folder. The desktop app starts Semper with a
// short PATH, so Homebrew's folders are named here.
func Dirs(goos, home string) []string {
	var out []string
	if goos != "windows" {
		out = append(out, "/opt/homebrew/bin", "/usr/local/bin")
	}
	return append(out, BinDir(home))
}

// Find is the path of cloudflared: on PATH, then in Dirs. "" when there is
// none. Only an absolute path to a regular file that can run counts.
func Find(l Look) string {
	name := BinName(l.GOOS)
	if l.LookPath != nil {
		if p, err := l.LookPath(name); err == nil && filepath.IsAbs(p) {
			return p
		}
	}
	if l.Stat == nil {
		return ""
	}
	for _, d := range Dirs(l.GOOS, l.Home) {
		p := filepath.Join(d, name)
		fi, err := l.Stat(p)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if l.GOOS != "windows" && fi.Mode().Perm()&0o111 == 0 {
			continue
		}
		return p
	}
	return ""
}
