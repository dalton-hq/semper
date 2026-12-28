package usage

import (
	"strconv"
	"strings"

	"github.com/dalton-hq/semper/internal/config"
)

// Where is where this Semper keeps its things, when that is not the default
// the declarations name (DECISIONS 272): another SEMPER_HOME, which has its
// own keychain service (DECISIONS 234), Claude's folder set in config.toml or
// CLAUDE_CONFIG_DIR, another hooks port. Settings, Usage names what this
// Semper uses. The declarations keep the defaults, so the meter's keys stay
// the same; only what the page shows moves. The zero value keeps every
// default.
type Where struct {
	Home      string // this Semper's home as shown, "~/.semper-lab"; "" is the default
	Keychain  string // its keychain service; "" is config.KeychainService
	ClaudeDir string // Claude's folder as shown; "" is ~/.claude
	HooksPort int    // the hooks door's port; 0 is config.DefaultHooksPort, -1 a free port (the demo)
	// Data is the folder of the database and the attachments beside it when
	// it is not the home: the mock demo's throwaway folder. "" is the home.
	Data string
}

// The defaults as the declarations write them.
var (
	defaultHome      = "~/" + config.Current.Home
	defaultClaudeDir = "~/.claude"
	defaultHooksAddr = "127.0.0.1:" + strconv.Itoa(config.DefaultHooksPort)
)

// Path is p as this Semper has it: under the default home or Claude's
// default folder, it moves to this Semper's. Anything else is kept.
func (w Where) Path(p string) string {
	for _, kept := range []string{"/semper.db", "/attachments"} {
		if w.Data == "" {
			break
		}
		if moved, ok := under(p, defaultHome+kept, w.Data+kept); ok {
			return moved
		}
	}
	if moved, ok := under(p, defaultHome, w.Home); ok {
		return moved
	}
	if moved, ok := under(p, defaultClaudeDir, w.ClaudeDir); ok {
		return moved
	}
	return p
}

// Service is a keychain service as this Semper uses it: Semper's own moves
// with the home; another app's is kept.
func (w Where) Service(s string) string {
	if s == config.KeychainService && w.Keychain != "" {
		return w.Keychain
	}
	return s
}

// Address is an inbound address as this Semper listens: the hooks door on
// its port, and the socket in its home.
func (w Where) Address(a string) string {
	if w.HooksPort != 0 && (a == defaultHooksAddr || strings.HasPrefix(a, defaultHooksAddr+"/")) {
		port := strconv.Itoa(w.HooksPort)
		if w.HooksPort < 0 {
			port = "<a free port>"
		}
		return "127.0.0.1:" + port + strings.TrimPrefix(a, defaultHooksAddr)
	}
	return w.Path(a)
}

// under moves p from the folder from to the folder to, when p is from or
// inside it and to is set.
func under(p, from, to string) (string, bool) {
	if to == "" || to == from {
		return p, false
	}
	if p == from {
		return to, true
	}
	if rest, ok := strings.CutPrefix(p, from+"/"); ok {
		return to + "/" + rest, true
	}
	return p, false
}
