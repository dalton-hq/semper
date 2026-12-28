package codexapp

import (
	"go/version"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// Bin is the command Codex installs.
const Bin = "codex"

// Look is what finding Codex goes by.
type Look struct {
	GOOS     string
	UserHome string
	Getenv   func(string) string
	LookPath func(string) (string, error)
}

// Here looks on this computer.
func Here(userHome string, getenv func(string) string) Look {
	return Look{GOOS: runtime.GOOS, UserHome: userHome, Getenv: getenv, LookPath: exec.LookPath}
}

// Find is where Codex is, or "": on PATH, then where its installers and the
// package managers put it. The desktop app starts Semper with a short PATH.
func Find(l Look) string {
	if l.LookPath != nil {
		if p, err := l.LookPath(Bin); err == nil && filepath.IsAbs(p) {
			return p
		}
	}
	names := []string{Bin}
	if l.GOOS == "windows" {
		names = []string{Bin + ".exe", Bin + ".cmd"}
	}
	for _, dir := range l.dirs() {
		for _, name := range names {
			p := filepath.Join(dir, name)
			if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && (l.GOOS == "windows" || fi.Mode()&0o111 != 0) {
				return p
			}
		}
	}
	return ""
}

// node is the version in nvm's folder of a Node, v24.1.0, as Compare reads it.
func node(bin string) string {
	return "go" + strings.TrimPrefix(filepath.Base(filepath.Dir(bin)), "v")
}

func (l Look) env(k string) string {
	if l.Getenv == nil {
		return ""
	}
	return l.Getenv(k)
}

// dirs are the folders programs of the person's own are in, most likely first.
func (l Look) dirs() []string {
	if l.GOOS == "windows" {
		var out []string
		if d := l.env("APPDATA"); d != "" {
			out = append(out, filepath.Join(d, "npm"))
		}
		if d := l.env("LOCALAPPDATA"); d != "" {
			out = append(out, filepath.Join(d, "pnpm"), filepath.Join(d, "Volta", "bin"))
		}
		return out
	}
	var out []string
	if l.UserHome != "" {
		for _, d := range []string{".local/bin", ".npm-global/bin", ".bun/bin", ".volta/bin", "Library/pnpm", ".local/share/pnpm"} {
			out = append(out, filepath.Join(l.UserHome, d))
		}
		// nvm keeps the commands of each Node on their own: the newest first.
		if nvm, _ := filepath.Glob(filepath.Join(l.UserHome, ".nvm/versions/node/*/bin")); len(nvm) > 0 {
			slices.SortFunc(nvm, func(a, b string) int { return version.Compare(node(b), node(a)) })
			out = append(out, nvm...)
		}
	}
	return append(out, "/opt/homebrew/bin", "/usr/local/bin")
}

// environment is what Codex gets of Semper's environment: what it needs to
// start, find its own sign-in and reach OpenAI. Never a key, a token or a
// variable of Semper's: with OPENAI_API_KEY it could bill a key the person
// never meant for this.
func (l Look) environment(bin string) []string {
	keep := []string{"HOME", "USER", "LOGNAME", "LANG", "LC_ALL", "LC_CTYPE", "TMPDIR", "TZ", "CODEX_HOME", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS",
		"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "all_proxy", "no_proxy",
		"SSL_CERT_FILE", "SSL_CERT_DIR", "CODEX_CA_CERTIFICATE", "NODE_EXTRA_CA_CERTS"}
	if l.GOOS == "windows" {
		keep = append(keep, "SystemRoot", "SystemDrive", "ComSpec", "PATHEXT", "TEMP", "TMP", "USERPROFILE", "HOMEDRIVE", "HOMEPATH", "USERNAME", "APPDATA", "LOCALAPPDATA", "ProgramData", "ProgramFiles")
	}
	var out []string
	for _, k := range keep {
		if v := l.env(k); v != "" {
			out = append(out, k+"="+v)
		}
	}
	// From npm, codex is a small script that needs Node: often next to it, or
	// in one of these.
	path := []string{filepath.Dir(bin)}
	if real, err := filepath.EvalSymlinks(bin); err == nil {
		path = append(path, filepath.Dir(real))
	}
	path = append(path, filepath.SplitList(l.env("PATH"))...)
	path = append(path, l.dirs()...)
	if l.GOOS != "windows" {
		path = append(path, "/usr/bin", "/bin", "/usr/sbin", "/sbin")
	}
	var dirs []string
	for _, d := range path {
		if filepath.IsAbs(d) && !slices.Contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	return append(out, "PATH="+strings.Join(dirs, string(os.PathListSeparator)))
}
