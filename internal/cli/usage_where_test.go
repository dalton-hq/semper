package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dalton-hq/semper/internal/daemon"
	"github.com/dalton-hq/semper/internal/provider/claudedesktop"
	"github.com/dalton-hq/semper/internal/usage"
)

// TestUsageNamesWhereThisSemperLives: serve tells Settings, Usage where
// this Semper keeps its things: its home, its keychain service (each home
// its own, DECISIONS 234), Claude's folder as config.toml,
// CLAUDE_CONFIG_DIR or a running Claude Desktop reads it (DECISIONS 272).
func TestUsageNamesWhereThisSemperLives(t *testing.T) {
	user := t.TempDir()
	env := func(vars map[string]string) func(string) string { return func(k string) string { return vars[k] } }
	lab := filepath.Join(user, ".semper-lab")
	if err := os.MkdirAll(lab, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lab, "config.toml"), []byte("[claude_desktop]\ndir = \""+filepath.Join(user, "work", "claude")+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	shown := filepath.Join(lab, "claude-desktop")
	running := []daemon.ProviderSpec{{Provider: claudedesktop.New(claudedesktop.Options{Dir: shown}), Address: shown}}
	for _, tt := range []struct {
		name  string
		home  string
		env   map[string]string
		specs []daemon.ProviderSpec
		want  usage.Where
	}{
		{"the default home", filepath.Join(user, ".semper"), nil, nil,
			usage.Where{Home: "~/.semper", Keychain: "semper", ClaudeDir: "~/.claude"}},
		{"CLAUDE_CONFIG_DIR", filepath.Join(user, ".semper"), map[string]string{"CLAUDE_CONFIG_DIR": filepath.Join(user, "cc")}, nil,
			usage.Where{Home: "~/.semper", Keychain: "semper", ClaudeDir: "~/cc"}},
		{"another home, Claude's folder in its config", lab, nil, nil,
			usage.Where{Home: "~/.semper-lab", Keychain: "semper@" + lab, ClaudeDir: "~/work/claude"}},
		{"a Claude Desktop that runs on another folder", lab, nil, running,
			usage.Where{Home: "~/.semper-lab", Keychain: "semper@" + lab, ClaudeDir: "~/.semper-lab/claude-desktop"}},
		{"a home outside the user's", "/srv/semper", nil, nil,
			usage.Where{Home: "/srv/semper", Keychain: "semper@/srv/semper", ClaudeDir: "~/.claude"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := Deps{Getenv: env(tt.env), UserHome: user}
			if got := usageWhere(d, tt.home, tt.specs, filepath.Join(tt.home, "semper.db")); got != tt.want {
				t.Errorf("usageWhere = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestUsageNamesTheDemosDatabaseWhereItIs: the mock demo's database is a
// throwaway in a folder of its own, and Usage says so (DECISIONS 272).
func TestUsageNamesTheDemosDatabaseWhereItIs(t *testing.T) {
	user := t.TempDir()
	tmp := filepath.Join(t.TempDir(), "semper-demo1")
	got := usageWhere(Deps{Getenv: func(string) string { return "" }, UserHome: user}, "/srv/semper", nil, filepath.Join(tmp, "semper.db"))
	if got.Data != tmp || got.Home != "/srv/semper" {
		t.Errorf("usageWhere = %+v, want the database's folder %s and the home kept", got, tmp)
	}
}
