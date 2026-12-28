package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	connectrpc "connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/claude"
	"github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/provider/hermes"
	"github.com/dalton-hq/semper/internal/provider/routines"
)

// syncBuffer is a buffer two goroutines can share.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// shortHome is a Semper home with a short path, for the Unix socket.
func shortHome(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "semper")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return filepath.Join(d, "home")
}

type cliRun struct {
	out, errOut *syncBuffer
	opened      []string
	mu          sync.Mutex
}

// userHomeOf is the user's home a test home implies: its parent when it is
// named like the default home (<user>/.semper), else none.
func userHomeOf(home string) string {
	if filepath.Base(home) == config.Current.Home {
		return filepath.Dir(home)
	}
	return "/nonexistent"
}

// keychainOf is the keychain service the CLI uses for a test home.
func keychainOf(home string) string { return config.KeychainServiceFor(home, userHomeOf(home)) }

func (c *cliRun) deps(home string) Deps {
	return Deps{
		Stdout: c.out, Stderr: c.errOut, UserHome: userHomeOf(home),
		Getenv: func(k string) string {
			if k == "SEMPER_HOME" {
				return home
			}
			return ""
		},
		OpenBrowser: func(url string) error {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.opened = append(c.opened, url)
			return nil
		},
	}
}

func newCLIRun() *cliRun { return &cliRun{out: &syncBuffer{}, errOut: &syncBuffer{}} }

func TestServeMockThenOpenSignsIn(t *testing.T) {
	home := shortHome(t)
	server := newCLIRun()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Execute(ctx, []string{"serve", "--provider", "mock", "--port", "0"}, server.deps(home))
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
	}()

	deadline := time.Now().Add(45 * time.Second) // a busy computer is slow to start it
	for !strings.Contains(server.out.String(), "Semper is running at http://127.0.0.1:") {
		if time.Now().After(deadline) {
			t.Fatalf("serve did not say where it runs: %q %q", server.out.String(), server.errOut.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(server.out.String(), "Demo mode") {
		t.Errorf("serve --provider mock does not say it is a demo: %q", server.out.String())
	}
	info, err := os.Stat(home)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("Semper home: %v, %v; want a 0700 directory", info, err)
	}
	if _, err := os.Stat(filepath.Join(home, "semper.db")); err == nil {
		t.Error("demo mode wrote to the real database")
	}

	open := newCLIRun()
	if err := Execute(context.Background(), []string{"open"}, open.deps(home)); err != nil {
		t.Fatal(err)
	}
	if len(open.opened) != 1 || !strings.Contains(open.opened[0], "/auth?code=") {
		t.Errorf("opened %v, want one sign-in link", open.opened)
	}
	if !strings.Contains(open.out.String(), "/auth?code=") {
		t.Errorf("open printed %q, want the link too", open.out.String())
	}

	// --print is how the desktop app signs in where Node cannot reach a Unix
	// socket (Windows): only the link on stdout, and no browser.
	printed := newCLIRun()
	if err := Execute(context.Background(), []string{"open", "--print"}, printed.deps(home)); err != nil {
		t.Fatal(err)
	}
	line := printed.out.String()
	if !strings.HasPrefix(line, "http://127.0.0.1:") || !strings.Contains(line, "/auth?code=") || strings.Count(line, "\n") != 1 || !strings.HasSuffix(line, "\n") {
		t.Errorf("open --print wrote %q, want the link alone on one line", line)
	}
	if len(printed.opened) != 0 {
		t.Errorf("open --print opened %v, want no browser", printed.opened)
	}
}

func TestOpenWithoutADaemonSaysHowToStartOne(t *testing.T) {
	r := newCLIRun()
	err := Execute(context.Background(), []string{"open"}, r.deps(shortHome(t)))
	if err == nil || err.Error() != "Semper is not running. Start it with semper serve." {
		t.Errorf("err = %v", err)
	}
	if len(r.opened) != 0 {
		t.Error("opened a browser with no daemon")
	}
}

func TestServeRejectsBadFlags(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"serve", "--provider", "nope"}, "Unknown provider"},
		{[]string{"serve", "--provider", "grokbot"}, "Unknown provider"},
		{[]string{"serve", "--scenario", "demo"}, "only with --provider mock"},
		{[]string{"serve", "--provider", "mock", "--scenario", "nope"}, "Unknown scenario"},
		{[]string{"serve", "--provider", "mock", "--scenario", "morning"}, "Unknown scenario"},
		{[]string{"serve", "--provider", "mock", "--scenario", "nope"}, "demo, bots, hermes or claude"},
	}
	for _, tt := range tests {
		r := newCLIRun()
		err := Execute(context.Background(), tt.args, r.deps(shortHome(t)))
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%v: %v, want %q", tt.args, err, tt.want)
		}
	}
}

// A new user has nothing connected yet: Semper still starts, so Settings can
// connect a provider, and it says how.
func TestServeStartsWithNothingConnectedAndSaysHowToConnect(t *testing.T) {
	home := shortHome(t)
	r := newCLIRun()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Execute(ctx, []string{"serve", "--port", "0"}, r.deps(home)) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
	}()
	deadline := time.Now().Add(startWait)
	for !strings.Contains(r.out.String(), "Semper is running at http://127.0.0.1:") {
		if time.Now().After(deadline) {
			t.Fatalf("serve did not start: %q %q", r.out.String(), r.errOut.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	out := r.out.String()
	for _, want := range []string{"Nothing is connected yet.", "semper hermes connect", "Settings"} {
		if !strings.Contains(out, want) {
			t.Errorf("serve said %q, want %q in it", out, want)
		}
	}
}

// One platform's key that is gone from the keychain, or a keychain that says
// no, must not keep Semper from starting: that platform says why, and the
// rest runs (DECISIONS 319).
func TestServeStartsWhenASavedKeyIsGone(t *testing.T) {
	home := shortHome(t)
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.File(home), []byte(`[hermes]
  [[hermes.profiles]]
    id = "hermes-agent"
    base_url = "http://127.0.0.1:9"
    session_id = "s"
[claude]
  connected = true
[claude_routines]
  [[claude_routines.routines]]
    id = "trig_01abc"
    name = "Nightly"
`), 0o600); err != nil {
		t.Fatal(err)
	}
	r := newCLIRun()
	specs, later := savedPlatforms(context.Background(), r.deps(home).fill())
	if len(specs) != 0 {
		t.Errorf("runs %d platforms with no key", len(specs))
	}
	want := map[provider.ID]string{
		hermes.ID:   "The key for hermes-agent is not in your keychain. Connect Hermes again.",
		claude.ID:   "The Claude API key is not in your keychain. Connect Claude again.",
		routines.ID: "The token for the routine Nightly is not in your keychain. Add the routine again.",
	}
	for _, ps := range later {
		if ps.CredentialSource != "keychain" {
			t.Errorf("%s has no source: %+v", ps.ID, ps)
		}
		if _, err := ps.Open(context.Background()); err == nil || err.Error() != want[ps.ID] {
			t.Errorf("%s: %v, want %q", ps.ID, err, want[ps.ID])
		}
		delete(want, ps.ID)
	}
	if len(want) != 0 {
		t.Errorf("nothing said for %v", want)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Execute(ctx, []string{"serve", "--port", "0"}, r.deps(home)) }()
	deadline := time.Now().Add(startWait)
	for !strings.Contains(r.out.String(), "Semper is running at http://127.0.0.1:") {
		select {
		case err := <-done:
			t.Fatalf("serve ended: %v", err)
		case <-time.After(20 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatalf("serve did not start: %q %q", r.out.String(), r.errOut.String())
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("serve: %v", err)
	}
}

func TestTheSendGuardrailAllowsOnlyListedAgents(t *testing.T) {
	env := func(vars map[string]string) func(string) string { return func(k string) string { return vars[k] } }
	tests := []struct {
		name string
		vars map[string]string
		bot  string
		ok   bool
	}{
		{"nothing set", nil, "b1", false},
		{"listed", map[string]string{"SEMPER_DEV_SEND_BOTS": "b0, b1"}, "b1", true},
		{"not listed", map[string]string{"SEMPER_DEV_SEND_BOTS": "b0"}, "b1", false},
		{"empty entries do not match", map[string]string{"SEMPER_DEV_SEND_BOTS": ", ,"}, "", false},
		{"allow all", map[string]string{"SEMPER_ALLOW_SEND": "1"}, "b1", true},
		{"allow must be exactly 1", map[string]string{"SEMPER_ALLOW_SEND": "yes"}, "b1", false},
	}
	for _, tt := range tests {
		allowed := sendGuardrail("", env(tt.vars))
		if allowed == nil {
			t.Fatalf("%s: a dev build has no guardrail", tt.name)
		}
		err := allowed("hermes", tt.bot)
		if (err == nil) != tt.ok {
			t.Errorf("%s: %v, want allowed %v", tt.name, err, tt.ok)
		}
		// The words reach the app: plain, with no env var or agent id in them.
		if err != nil && (strings.Contains(err.Error(), "SEMPER_") || (tt.bot != "" && strings.Contains(err.Error(), tt.bot))) {
			t.Errorf("%s: %q is not for the app", tt.name, err)
		}
		if err != nil && !strings.Contains(err.Error(), "Semper app") {
			t.Errorf("%s: %q does not say what to do next", tt.name, err)
		}
	}
}

func TestTheGuardrailStaysClosedAcrossTheRename(t *testing.T) {
	// The binary reads a variable under its former name (SEMPER_ALLOW_SEND) as
	// the current one when the current one is not set at all (DECISIONS 070).
	// With neither set, nothing is sent.
	cur, old := config.EnvPrefix, "ORUS_" // rename:keep
	tests := []struct {
		name    string
		environ []string
		ok      bool
	}{
		{"neither set", nil, false},
		{"the former name allows all", []string{old + "ALLOW_SEND=1"}, true},
		{"the former name lists the agent", []string{old + "DEV_SEND_BOTS=b0,b1"}, true},
		{"the current name wins", []string{cur + "ALLOW_SEND=0", old + "ALLOW_SEND=1"}, false},
		{"an empty current list wins", []string{cur + "DEV_SEND_BOTS=", old + "DEV_SEND_BOTS=b1"}, false},
	}
	for _, tt := range tests {
		if cur == old && len(tt.environ) > 1 {
			continue // before the sweep, the two names are one
		}
		env := map[string]string{}
		for _, kv := range tt.environ {
			k, v, _ := strings.Cut(kv, "=")
			env[k] = v
		}
		lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
		set := func(k, v string) error { env[k] = v; return nil }
		if _, err := config.AdoptFormerEnv(tt.environ, lookup, set); err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		err := sendGuardrail("", func(k string) string { return env[k] })("hermes", "b1")
		if (err == nil) != tt.ok {
			t.Errorf("%s: %v, want allowed %v", tt.name, err, tt.ok)
		}
	}
}

// The refusal names the app where the person can send instead, for every
// provider, the connector's platforms too (DECISIONS 198).
func TestTheGuardrailNamesTheAgentsOwnApp(t *testing.T) {
	refuse := sendGuardrail("", func(string) string { return "" })
	for p, app := range map[provider.ID]string{
		"grokbot-official": "Grok Bot", "hermes": "Hermes", "claude": "Claude", "claude-routines": "Claude Code",
		"claude-duet": "Claude Duet", "openai-dots": "ChatGPT", "meta-muse": "Muse", "rakazo": "Rakazo", "mcp-agent": "your agent's own app",
	} {
		err := refuse(p, "b1")
		if err == nil || !strings.HasSuffix(err.Error(), "Send it from the Semper app or in "+app) {
			t.Errorf("%s: %v, want it to name %s", p, err, app)
		}
	}
}

// Your own scripts and the bots made in Semper live in this Semper, on this
// computer: a build from source sends to them, and they get your answers.
func TestTheGuardrailLeavesTheBotsHereAlone(t *testing.T) {
	refuse := sendGuardrail("", func(string) string { return "" })
	for _, p := range []provider.ID{connector.LocalID, api.SemperProvider} {
		if err := refuse(p, "b1"); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
}

func TestTheInstalledAppSendsToEveryAgent(t *testing.T) {
	// A release build (the installed app, DECISIONS 054) has no guardrail: every
	// send and answer still needs your click, with Undo.
	if allowed := sendGuardrail("release", func(string) string { return "" }); allowed != nil {
		t.Errorf("a release build limits sends: %v", allowed("hermes", "b1"))
	}
}

func TestServeSaysWhatThisBuildMaySendTo(t *testing.T) {
	tests := []struct {
		name             string
		provider         string
		guarded, nothing bool
		want             []string
		not              []string
	}{
		{"demo", "mock", false, false, []string{"Demo mode", "Semper is running at http://127.0.0.1:7724."}, []string{"Dev build"}},
		{"dev build", "", true, false, []string{"Dev build", "SEMPER_DEV_SEND_BOTS", "Semper is running"}, []string{"Demo mode"}},
		{"release build", "", false, false, []string{"Semper is running"}, []string{"Dev build", "Demo mode", "Nothing is connected"}},
		// Settings comes first, then the commands.
		{"nothing connected", "", false, true,
			[]string{"Nothing is connected yet. Connect your agents in Settings", "semper hermes connect", "semper claude connect"}, []string{"Grok Bot"}},
	}
	for _, tt := range tests {
		got := strings.Join(readyLines(tt.provider, "", tt.guarded, tt.nothing, "http://127.0.0.1:7724"), "\n")
		for _, w := range tt.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q lacks %q", tt.name, got, w)
			}
		}
		for _, n := range tt.not {
			if strings.Contains(got, n) {
				t.Errorf("%s: %q says %q", tt.name, got, n)
			}
		}
	}
}

// TestServeTheClaudeScenario: --scenario claude runs the Claude mocks and
// says it is a demo; nothing reaches Claude.
func TestServeTheClaudeScenario(t *testing.T) {
	home := shortHome(t)
	server := newCLIRun()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Execute(ctx, []string{"serve", "--provider", "mock", "--scenario", "claude", "--port", "0"}, server.deps(home))
	}()
	deadline := time.Now().Add(startWait)
	for !strings.Contains(server.out.String(), "Semper is running at http://127.0.0.1:") {
		if time.Now().After(deadline) {
			t.Fatalf("serve did not start: %q %q", server.out.String(), server.errOut.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(server.out.String(), "nothing touches a real provider") {
		t.Errorf("output = %q", server.out.String())
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("serve: %v", err)
	}
}

// --scenario bots is what Semper supports now (DECISIONS 304, 405): Grok Bot
// and Hermes agents, a bot made in Semper and a script, and none of the
// platforms that come soon.
func TestServeTheBotsScenario(t *testing.T) {
	home := shortHome(t)
	server := newCLIRun()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Execute(ctx, []string{"serve", "--provider", "mock", "--scenario", "bots", "--port", "0"}, server.deps(home))
	}()
	defer func() { cancel(); <-done }()
	waitUntil(t, 30*time.Second, "serve started", func() bool {
		return strings.Contains(server.out.String(), "Semper is running at http://127.0.0.1:")
	})
	client := signedInClient(t, runningAt.FindStringSubmatch(server.out.String())[1], filepath.Join(home, config.Current.Socket))
	waitUntil(t, 20*time.Second, "the agents, two questions and mailroom at work", func() bool {
		snap, err := client.GetSnapshot(ctx, connectrpc.NewRequest(&semperv1.GetSnapshotRequest{}))
		if err != nil {
			return false
		}
		have, asks, works := map[string]bool{}, map[string]bool{}, false
		for _, b := range snap.Msg.Bots {
			have[b.BotKey], have[b.Provider+":"+b.Name] = true, true
			works = works || b.BotKey == "hermes:mailroom" && b.Running
			switch b.Provider {
			case "grokbot-official", "hermes", "semper", "local":
			default:
				t.Fatalf("%s is in the bots scenario, and Semper does not offer its platform yet", b.BotKey)
			}
		}
		for _, in := range snap.Msg.Interrupts {
			if in.Ask != nil {
				asks[in.BotKey] = true
			}
		}
		return have["hermes:hermes-agent"] && have["semper:triage"] && have["grokbot-official:studio"] && works &&
			asks["grokbot-official:planner"] && asks["grokbot-official:travel"]
	})
}

func TestServeSaysHowFarTheHistoryIs(t *testing.T) {
	var out bytes.Buffer
	now := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	tell := rebuildLines(&out, func() time.Time { return now })
	for _, done := range []int{0, 500, 1000} {
		tell(done, 1700)
		now = now.Add(600 * time.Millisecond)
	}
	tell(1500, 1700)
	tell(1700, 1700)
	// The desktop app reads these words (apps/desktop/test/start.test.ts).
	want := `Updating your history: 0 of 1700. This happens once after an update.
Updating your history: 1000 of 1700. This happens once after an update.
Updating your history: 1700 of 1700. This happens once after an update.
`
	if out.String() != want {
		t.Errorf("serve said:\n%s\nwant:\n%s", out.String(), want)
	}
}
