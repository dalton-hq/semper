package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/provider/claude/claudemock"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	"github.com/dalton-hq/semper/internal/secrets"
)

const (
	routineURL   = "https://api.anthropic.com/v1/claude_code/routines/trig_01nightly/fire"
	routineToken = "sk-ant-oat01-cli-test-token-0123456789"
)

// claudeEnv is a fake Claude API with two agents and a Semper home. The CLI
// reaches the mock through Deps, set in code only.
func claudeEnv(t *testing.T) (*claudemock.Server, string) {
	t.Helper()
	keyring.MockInit() // in-memory: tests never touch the real keychain
	m := claudemock.NewServer(claudemock.Key)
	t.Cleanup(m.Close)
	m.AddAgent("agent_01a", "Builder", "")
	m.AddAgent("agent_01b", "Support", "")
	return m, shortHome(t)
}

func runClaude(t *testing.T, m *claudemock.Server, home, stdin string, args ...string) (string, string, error) {
	t.Helper()
	r := newCLIRun()
	d := r.deps(home)
	d.Stdin = strings.NewReader(stdin)
	d.Registry = secrets.NewRegistry()
	d.AnthropicURL, d.AnthropicPolicy = m.URL(), claudeapi.Policy{AllowLoopback: true}
	err := Execute(context.Background(), append([]string{"claude"}, args...), d)
	return r.out.String(), r.errOut.String(), err
}

func TestClaudeConnectKeepsTheKeyInTheKeychainOnly(t *testing.T) {
	m, home := claudeEnv(t)
	out, errOut, err := runClaude(t, m, home, claudemock.Key+"\n", "connect", "--environment", "env_01cloud")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Connected Claude Managed Agents") || !strings.Contains(out, "2 agents") {
		t.Errorf("output = %q", out)
	}
	c, err := config.Load(config.File(home))
	if err != nil {
		t.Fatal(err)
	}
	if !c.Claude.Configured() || c.Claude.EnvironmentID != "env_01cloud" {
		t.Errorf("config = %+v", c.Claude)
	}
	if got, err := keyring.Get(keychainOf(home), config.ClaudeKeyItem); err != nil || got != claudemock.Key {
		t.Errorf("keychain = %q, %v", got, err)
	}
	b, _ := os.ReadFile(config.File(home))
	for _, where := range []string{string(b), out, errOut} {
		if strings.Contains(where, claudemock.Key) {
			t.Errorf("the key leaked: %q", where)
		}
	}
	status, _, err := runClaude(t, m, home, "", "status")
	if err != nil || !strings.Contains(status, "Claude Managed Agents: answers, 2 agents") {
		t.Errorf("status = %q, %v", status, err)
	}
}

// TestClaudeConnectWithAWorkspace: --workspace takes the id or a Console
// address, is checked against the workspace Claude names for the key, and is
// kept in config.toml so Console links open there (DECISIONS 103).
func TestClaudeConnectWithAWorkspace(t *testing.T) {
	m, home := claudeEnv(t)
	m.Workspace = "wrkspc_01team"
	out, _, err := runClaude(t, m, home, claudemock.Key+"\n", "connect", "--workspace", "https://platform.claude.com/workspaces/wrkspc_01team/sessions")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Console links open in the workspace wrkspc_01team") {
		t.Errorf("output = %q", out)
	}
	c, err := config.Load(config.File(home))
	if err != nil || c.Claude.WorkspaceID != "wrkspc_01team" {
		t.Fatalf("config = %+v, %v", c.Claude, err)
	}
	status, _, err := runClaude(t, m, home, "", "status")
	if err != nil || !strings.Contains(status, "Console links open in the workspace wrkspc_01team") {
		t.Errorf("status = %q, %v", status, err)
	}
}

func TestClaudeConnectRefusals(t *testing.T) {
	m, home := claudeEnv(t)
	for _, tt := range []struct {
		name, key string
		args      []string
		want      string
	}{
		{"a wrong key", "sk-ant-wrong-0000000000", nil, "Claude refused the key"},
		{"no key", "", nil, "Paste a Claude API key"},
		{"a bad environment", claudemock.Key, []string{"--environment", "prod"}, "starts with env_"},
		{"a bad workspace", claudemock.Key, []string{"--workspace", "prod"}, "starts with wrkspc_"},
		{"another workspace", claudemock.Key, []string{"--workspace", "wrkspc_01other"},
			"This key belongs to the workspace wrkspc_01mockdefault, not wrkspc_01other"},
	} {
		_, _, err := runClaude(t, m, home, tt.key+"\n", append([]string{"connect"}, tt.args...)...)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want %q", tt.name, err, tt.want)
		}
		if err != nil && strings.Contains(err.Error(), claudemock.Key) {
			t.Errorf("%s: the error carries the key", tt.name)
		}
	}
	if _, err := os.Stat(config.File(home)); !errors.Is(err, os.ErrNotExist) {
		t.Error("a refused connect wrote the config")
	}
}

func TestClaudeDisconnectForgetsTheKey(t *testing.T) {
	m, home := claudeEnv(t)
	if _, _, err := runClaude(t, m, home, claudemock.Key+"\n", "connect"); err != nil {
		t.Fatal(err)
	}
	out, _, err := runClaude(t, m, home, "", "disconnect")
	if err != nil || !strings.Contains(out, "Disconnected Claude Managed Agents") {
		t.Fatalf("disconnect = %q, %v", out, err)
	}
	if _, err := keyring.Get(keychainOf(home), config.ClaudeKeyItem); !errors.Is(err, keyring.ErrNotFound) {
		t.Errorf("keychain after disconnect: %v", err)
	}
	if c, _ := config.Load(config.File(home)); c.Claude.Configured() {
		t.Errorf("config after disconnect: %+v", c.Claude)
	}
	status, _, _ := runClaude(t, m, home, "", "status")
	if !strings.Contains(status, "not connected") {
		t.Errorf("status = %q", status)
	}
}

func TestRoutineAddListRemove(t *testing.T) {
	m, home := claudeEnv(t)
	out, errOut, err := runClaude(t, m, home, routineToken+"\n", "routine", "add", "--name", "Nightly review", routineURL)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Added Nightly review") || !strings.Contains(out, "cannot check the token") {
		t.Errorf("output = %q", out)
	}
	c, _ := config.Load(config.File(home))
	if len(c.ClaudeRoutines.Routines) != 1 || c.ClaudeRoutines.Routines[0] != (config.ClaudeRoutine{ID: "trig_01nightly", Name: "Nightly review"}) {
		t.Errorf("config = %+v", c.ClaudeRoutines)
	}
	if got, err := keyring.Get(keychainOf(home), config.RoutineTokenPrefix+"trig_01nightly"); err != nil || got != routineToken {
		t.Errorf("keychain = %q, %v", got, err)
	}
	b, _ := os.ReadFile(config.File(home))
	for _, where := range []string{string(b), out, errOut} {
		if strings.Contains(where, routineToken) {
			t.Errorf("the token leaked: %q", where)
		}
	}
	list, _, err := runClaude(t, m, home, "", "routine", "list")
	if err != nil || !strings.Contains(list, "trig_01nightly  Nightly review") {
		t.Errorf("list = %q, %v", list, err)
	}
	if out, _, err := runClaude(t, m, home, "", "routine", "rm", "trig_01nightly"); err != nil || !strings.Contains(out, "Removed Nightly review") {
		t.Fatalf("rm = %q, %v", out, err)
	}
	if _, err := keyring.Get(keychainOf(home), config.RoutineTokenPrefix+"trig_01nightly"); !errors.Is(err, keyring.ErrNotFound) {
		t.Errorf("keychain after rm: %v", err)
	}
	if c, _ := config.Load(config.File(home)); c.ClaudeRoutines.Configured() {
		t.Errorf("config after rm: %+v", c.ClaudeRoutines)
	}
}

// TestSecurityRoutineAddTakesOnlyAnthropicURLs: the fire URL must be on
// api.anthropic.com; the token is never sent while adding.
func TestSecurityRoutineAddTakesOnlyAnthropicURLs(t *testing.T) {
	m, home := claudeEnv(t)
	for _, tt := range []struct{ url, token, want string }{
		{"https://evil.com/v1/claude_code/routines/trig_01x/fire", routineToken, "fire URL"},
		{"http://api.anthropic.com/v1/claude_code/routines/trig_01x/fire", routineToken, "fire URL"},
		{routineURL, "", "Paste the routine's token"},
	} {
		_, _, err := runClaude(t, m, home, tt.token+"\n", "routine", "add", tt.url)
		if err == nil || !strings.Contains(err.Error(), tt.want) || strings.Contains(err.Error(), routineToken) {
			t.Errorf("%s: %v, want %q", tt.url, err, tt.want)
		}
	}
	if _, err := os.Stat(config.File(home)); !errors.Is(err, os.ErrNotExist) {
		t.Error("a refused add wrote the config")
	}
}

// TestTheConnectorsServeSettings: ConnectProvider reaches the right connector
// for each provider, and removing one routine keeps the others running.
func TestTheConnectorsServeSettings(t *testing.T) {
	keyring.MockInit()
	m, home := claudeEnv(t)
	d := newCLIRun().deps(home)
	d.Registry, d.AnthropicURL, d.AnthropicPolicy = secrets.NewRegistry(), m.URL(), claudeapi.Policy{AllowLoopback: true}
	conns := newConnectors(d.fill())
	ctx := context.Background()

	spec, err := conns.Connect(ctx, api.ConnectRequest{Provider: "claude", APIKey: claudemock.Key, WorkspaceID: "wrkspc_01mockdefault"})
	if err != nil || spec.Provider.ID() != "claude" || spec.CredentialSource != "keychain" || spec.Address != claudeapi.BaseURL ||
		spec.Workspace != "wrkspc_01mockdefault" {
		t.Fatalf("claude = %+v, %v", spec, err)
	}
	for _, r := range []struct{ id, name string }{{"trig_01a", "One"}, {"trig_01b", "Two"}} {
		spec, err = conns.Connect(ctx, api.ConnectRequest{Provider: "claude-routines", BaseURL: r.id, APIKey: routineToken, Name: r.name})
		if err != nil || spec.Provider.ID() != "claude-routines" {
			t.Fatalf("routine = %+v, %v", spec, err)
		}
	}
	bots, _ := spec.Provider.ListBots(ctx)
	if len(bots) != 2 {
		t.Fatalf("routines = %+v", bots)
	}
	rest, err := conns.Disconnect(ctx, "claude-routines", "trig_01a")
	if err != nil || rest == nil {
		t.Fatalf("remove one = %v, %v", rest, err)
	}
	if bots, _ := rest.Provider.ListBots(ctx); len(bots) != 1 || bots[0].ID != "trig_01b" {
		t.Errorf("left = %+v", bots)
	}
	if rest, err := conns.Disconnect(ctx, "claude-routines", "trig_01b"); err != nil || rest != nil {
		t.Errorf("remove the last = %v, %v", rest, err)
	}
	if _, err := conns.Connect(ctx, api.ConnectRequest{Provider: "someday", APIKey: "x"}); err == nil {
		t.Error("an unknown provider was connected")
	}
}

// TestSecurityClaudeKeyNeverLogged: serving with Claude connected logs
// through the redacting handler, and the key never shows.
func TestSecurityClaudeKeyNeverLogged(t *testing.T) {
	m, home := claudeEnv(t)
	if _, _, err := runClaude(t, m, home, claudemock.Key+"\n", "connect"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runClaude(t, m, home, routineToken+"\n", "routine", "add", routineURL); err != nil {
		t.Fatal(err)
	}
	reg := secrets.NewRegistry()
	var buf bytes.Buffer
	d := Deps{Getenv: func(k string) string {
		if k == "SEMPER_HOME" {
			return home
		}
		return ""
	}, Stderr: &buf, Registry: reg, AnthropicURL: m.URL(), AnthropicPolicy: claudeapi.Policy{AllowLoopback: true}}.fill()
	c := newClaudeConnector(d)
	agents, err := c.agentsSpec(context.Background())
	if err != nil || agents == nil {
		t.Fatalf("agents = %v, %v", agents, err)
	}
	rs, err := c.routinesSpec()
	if err != nil || rs == nil {
		t.Fatalf("routines = %v, %v", rs, err)
	}
	d.logger().Warn("claude", "key", claudemock.Key, "token", routineToken, "agents", agents, "routines", rs)
	if strings.Contains(buf.String(), claudemock.Key) || strings.Contains(buf.String(), routineToken) {
		t.Errorf("log carries a secret: %s", buf.String())
	}
}
