package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestResolveHome(t *testing.T) {
	tests := []struct {
		name, env, home, want string
	}{
		{"SEMPER_HOME wins", "/data/semper", "/Users/me", "/data/semper"},
		{"default under the user's home", "", "/Users/me", "/Users/me/.semper"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := func(k string) string {
				if k == "SEMPER_HOME" {
					return tt.env
				}
				return ""
			}
			if got := ResolveHome(env, tt.home); got != tt.want {
				t.Errorf("ResolveHome = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLoadMissingFileIsEmpty(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c, Config{}) {
		t.Errorf("a missing file reads as %+v, want an empty config", c)
	}
}

func TestSaveThenLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "config.toml")
	in := Config{GrokBotOfficial: GrokBotOfficial{On: true, Port: 7725, Agents: []GrokBotOfficialAgent{{Key: "blog", AppID: "app-1"}}}}
	if err := Save(path, in); err != nil {
		t.Fatal(err)
	}
	out, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out, in) {
		t.Errorf("round trip = %+v, want %+v", out, in)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "[grokbot_official]") {
		t.Errorf("file does not have a [grokbot_official] table:\n%s", b)
	}
}

// TestAnOldGrokBotSectionIsIgnored: an older Semper wrote a [grokbot]
// section for a connection this one does not have. It loads without an error,
// says nothing is set up, leaves the rest as it is, and goes on the next save.
func TestAnOldGrokBotSectionIsIgnored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	old := "[grokbot]\nsource = \"an-old-source\"\naccount = \"acct-1\"\n\n[claude]\nconnected = true\n"
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("an old config does not load: %v", err)
	}
	if want := (Config{Claude: Claude{Connected: true}}); !reflect.DeepEqual(c, want) {
		t.Errorf("config = %+v, want only Claude: %+v", c, want)
	}
	if err := Save(path, c); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "[grokbot]") || strings.Contains(string(b), "acct-1") {
		t.Errorf("the saved file still has the old section:\n%s", b)
	}
}

func TestSecuritySaveIsPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "semper")
	path := filepath.Join(dir, "config.toml")
	if err := Save(path, Config{Claude: Claude{Connected: true}}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("config mode = %o, want 600", perm)
	}
	di, _ := os.Stat(dir)
	if perm := di.Mode().Perm(); perm != 0o700 {
		t.Errorf("dir mode = %o, want 700", perm)
	}
}

func TestLoadRejectsBrokenFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[claude\nconnected ="), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("want an error for a broken file")
	}
}

func TestHermesRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	in := Config{Hermes: Hermes{Profiles: []HermesProfile{
		{ID: "hermes-agent", BaseURL: "http://127.0.0.1:8642", SessionID: "semper-1a2b3c4d"},
		{ID: "alice", BaseURL: "http://127.0.0.1:8642/p/alice", SessionID: "semper-5e6f7a8b"},
	}}}
	if err := Save(path, in); err != nil {
		t.Fatal(err)
	}
	out, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out, in) || !out.Hermes.Configured() {
		t.Errorf("round trip = %+v, want %+v", out, in)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "[[hermes.profiles]]") || !strings.Contains(string(b), `base_url = "http://127.0.0.1:8642"`) {
		t.Errorf("file:\n%s", b)
	}
	if (Hermes{}).Configured() {
		t.Error("an empty Hermes table says it is configured")
	}
}

func TestClaudeRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	in := Config{Claude: Claude{Connected: true, EnvironmentID: "env_01cloud", WorkspaceID: "wrkspc_01team"}, ClaudeRoutines: ClaudeRoutines{Routines: []ClaudeRoutine{
		{ID: "trig_01nightly", Name: "Nightly review"}, {ID: "trig_01triage", Name: "Alert triage"},
	}}}
	if err := Save(path, in); err != nil {
		t.Fatal(err)
	}
	out, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out, in) || !out.Claude.Configured() || !out.ClaudeRoutines.Configured() {
		t.Errorf("round trip = %+v, want %+v", out, in)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), `workspace_id = "wrkspc_01team"`) {
		t.Errorf("config.toml = %s", b)
	}
	if !strings.Contains(string(b), "[claude]") || !strings.Contains(string(b), "[[claude_routines.routines]]") {
		t.Errorf("file:\n%s", b)
	}
	if (Claude{}).Configured() || (ClaudeRoutines{}).Configured() {
		t.Error("an empty table says it is configured")
	}
	if ClaudeKeyItem != "claude-api-key" || RoutineTokenPrefix+"trig_01" != "claude-routine-token:trig_01" {
		t.Error("keychain item names changed: existing keys would be lost")
	}
}

func TestClaudeDirComesFromConfigThenTheEnvironmentThenHome(t *testing.T) {
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == "CLAUDE_CONFIG_DIR" {
				return v
			}
			return ""
		}
	}
	if got := (ClaudeDesktop{Dir: "/x/claude"}).ClaudeDir(env("/env/claude"), "/home/me"); got != "/x/claude" {
		t.Errorf("from config = %q", got)
	}
	if got := (ClaudeDesktop{}).ClaudeDir(env("/env/claude"), "/home/me"); got != "/env/claude" {
		t.Errorf("from the environment = %q", got)
	}
	if got := (ClaudeDesktop{}).ClaudeDir(env(""), "/home/me"); got != filepath.Join("/home/me", ".claude") {
		t.Errorf("from home = %q", got)
	}
}

func TestClaudeDesktopRoundTrips(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := Save(path, Config{ClaudeDesktop: ClaudeDesktop{Enabled: true, Dir: "/x/claude"}}); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil || !c.ClaudeDesktop.Configured() || c.ClaudeDesktop.Dir != "/x/claude" {
		t.Errorf("config = %+v, %v", c, err)
	}
}

// TestVersionCheckIsOnUnlessTurnedOff: an empty config checks for new
// versions (DECISIONS 157); turned off, the file says so and keeps it.
func TestVersionCheckIsOnUnlessTurnedOff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := Save(path, Config{}); err != nil {
		t.Fatal(err)
	}
	out, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !out.VersionCheck.On() {
		t.Error("an empty config does not check for new versions")
	}
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), "version_check") {
		t.Errorf("an empty config names the switch:\n%s", b)
	}
	if err := Save(path, Config{VersionCheck: VersionCheck{Off: true}}); err != nil {
		t.Fatal(err)
	}
	if out, err = Load(path); err != nil || out.VersionCheck.On() {
		t.Errorf("turned off, it reads %+v, %v", out.VersionCheck, err)
	}
	b, _ = os.ReadFile(path)
	if !strings.Contains(string(b), "[version_check]") || !strings.Contains(string(b), "off = true") {
		t.Errorf("file:\n%s", b)
	}
}

// TestSiteIconsAreOnUnlessTurnedOff: links show their site's icon by default
// (DECISIONS 195); turned off, the file says so and keeps it.
func TestSiteIconsAreOnUnlessTurnedOff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := Save(path, Config{}); err != nil {
		t.Fatal(err)
	}
	out, err := Load(path)
	if err != nil || !out.SiteIcons.On() {
		t.Fatalf("an empty config shows no site icons: %+v, %v", out.SiteIcons, err)
	}
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), "site_icons") {
		t.Errorf("an empty config names the switch:\n%s", b)
	}
	if err := Save(path, Config{SiteIcons: SiteIcons{Off: true}}); err != nil {
		t.Fatal(err)
	}
	if out, err = Load(path); err != nil || out.SiteIcons.On() {
		t.Errorf("turned off, it reads %+v, %v", out.SiteIcons, err)
	}
	b, _ = os.ReadFile(path)
	if !strings.Contains(string(b), "[site_icons]") || !strings.Contains(string(b), "off = true") {
		t.Errorf("file:\n%s", b)
	}
}

// A Semper home other than the default keeps its keys under its own keychain
// service, so a scratch Semper (SEMPER_HOME, the lab) never reads or
// overwrites the real one's.
func TestKeychainServiceFor(t *testing.T) {
	user := filepath.Join(string(filepath.Separator), "Users", "ana")
	def := filepath.Join(user, Current.Home)
	lab := filepath.Join(string(filepath.Separator), "tmp", "semper-lab")
	cases := []struct {
		home, want string
	}{
		{"", KeychainService},
		{def, KeychainService},
		{def + string(filepath.Separator), KeychainService},
		{lab, KeychainService + "@" + lab},
		{filepath.Join(lab, "..", "semper-lab"), KeychainService + "@" + lab},
	}
	for _, c := range cases {
		if got := KeychainServiceFor(c.home, user); got != c.want {
			t.Errorf("KeychainServiceFor(%q) = %q, want %q", c.home, got, c.want)
		}
	}
}
