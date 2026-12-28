package claudeapi

import (
	"errors"
	"testing"
)

// TestSecurityAnthropicHostOnly: a Claude API key or a routine token goes to
// https://api.anthropic.com on port 443 and nowhere else (DECISIONS 065).
// Loopback is open only with the code-only option tests and the demo use.
func TestSecurityAnthropicHostOnly(t *testing.T) {
	tests := []struct {
		url      string
		strict   bool // allowed by the production policy
		loopback bool // allowed with AllowLoopback
	}{
		{url: "https://api.anthropic.com", strict: true, loopback: true},
		{url: "https://api.anthropic.com/v1/agents", strict: true, loopback: true},
		{url: "https://API.ANTHROPIC.COM/v1/sessions", strict: true, loopback: true},
		{url: "https://api.anthropic.com:443/v1/agents", strict: true, loopback: true},
		{url: "https://api.anthropic.com/v1/claude_code/routines/trig_01ABC/fire", strict: true, loopback: true},
		{url: "http://api.anthropic.com/v1/agents"},
		{url: "https://api.anthropic.com:8443/v1/agents"},
		{url: "https://anthropic.com/v1/agents"},
		{url: "https://console.anthropic.com/v1/agents"},
		{url: "https://platform.claude.com/v1/agents"},
		{url: "https://claude.ai/code/session_01"},
		{url: "https://api.anthropic.com.evil.net/v1/agents"},
		{url: "https://evilapi.anthropic.com/v1/agents"},
		{url: "https://evil.com/api.anthropic.com"},
		{url: "https://evil.com?h=api.anthropic.com"},
		{url: "https://user:pass@api.anthropic.com/v1/agents"},
		{url: "https://user@api.anthropic.com"},
		{url: "https://api.anthropic.com."},
		{url: "ftp://api.anthropic.com"},
		{url: "//api.anthropic.com"},
		{url: "not a url"},
		{url: ""},
		{url: "http://127.0.0.1:8080/v1/agents", loopback: true},
		{url: "http://localhost:8080", loopback: true},
		{url: "http://[::1]:8080", loopback: true},
		{url: "http://127.0.0.2:8080"},
		{url: "http://10.0.0.1:8080"},
		{url: "http://user:pw@127.0.0.1:8080"},
	}
	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			if got := (Policy{}).Check(tt.url) == nil; got != tt.strict {
				t.Errorf("strict policy allows = %v, want %v", got, tt.strict)
			}
			if got := (Policy{AllowLoopback: true}).Check(tt.url) == nil; got != tt.loopback {
				t.Errorf("with loopback allows = %v, want %v", got, tt.loopback)
			}
		})
	}
}

func TestPolicyErrorsAreErrHostNotAllowed(t *testing.T) {
	if err := (Policy{}).Check("https://api.anthropic.com.evil.net"); !errors.Is(err, ErrHostNotAllowed) {
		t.Fatalf("err = %v, want ErrHostNotAllowed", err)
	}
}

func TestParseRoutine(t *testing.T) {
	for _, tt := range []struct {
		in, want string
	}{
		{"https://api.anthropic.com/v1/claude_code/routines/trig_01ABCDEFGHJKLMNOPQRSTUVW/fire", "trig_01ABCDEFGHJKLMNOPQRSTUVW"},
		{"  https://api.anthropic.com/v1/claude_code/routines/trig_01ABC/fire  ", "trig_01ABC"},
		{"https://api.anthropic.com:443/v1/claude_code/routines/trig_01ABC/fire", "trig_01ABC"},
		{"trig_01ABC", "trig_01ABC"},
	} {
		got, err := ParseRoutine(tt.in)
		if err != nil || got != tt.want {
			t.Errorf("ParseRoutine(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
		}
	}
}

// TestSecurityRoutineFireURLMustBeAnthropic: Semper takes only a fire URL on
// api.anthropic.com, and only its id. The token is never sent to the URL the
// person pasted: the client builds the request from the fixed base.
func TestSecurityRoutineFireURLMustBeAnthropic(t *testing.T) {
	for _, in := range []string{
		"",
		"routine_01ABC",
		"trig_",
		"trig_01/../agents",
		"trig_01ABC?x=1",
		"http://api.anthropic.com/v1/claude_code/routines/trig_01ABC/fire",
		"https://evil.com/v1/claude_code/routines/trig_01ABC/fire",
		"https://api.anthropic.com.evil.net/v1/claude_code/routines/trig_01ABC/fire",
		"https://user@api.anthropic.com/v1/claude_code/routines/trig_01ABC/fire",
		"https://api.anthropic.com:8443/v1/claude_code/routines/trig_01ABC/fire",
		"https://api.anthropic.com/v1/claude_code/routines/trig_01ABC/fire?then=https://evil.com",
		"https://api.anthropic.com/v1/claude_code/routines/trig_01ABC/fire#x",
		"https://api.anthropic.com/v1/claude_code/routines/trig_01ABC",
		"https://api.anthropic.com/v1/claude_code/routines/trig_01ABC/fire/extra",
		"https://api.anthropic.com/v1/claude_code/routines/trig_01%2F..%2Fagents/fire",
		"https://api.anthropic.com/v1/agents",
	} {
		if id, err := ParseRoutine(in); err == nil {
			t.Errorf("ParseRoutine(%q) = %q, want a refusal", in, id)
		}
	}
}

// TestParseWorkspace: the workspace Console links open in (DECISIONS 103) is
// a workspace id, or read from any Console address inside the workspace.
// Empty and "default" are the Default workspace.
func TestParseWorkspace(t *testing.T) {
	for _, tt := range []struct {
		in, want string
	}{
		{"", ""},
		{"  ", ""},
		{"default", ""},
		{"Default", ""},
		{"wrkspc_01JwQvzr7rXLA5AGx3HKfFUJ", "wrkspc_01JwQvzr7rXLA5AGx3HKfFUJ"},
		{"  wrkspc_01abc  ", "wrkspc_01abc"},
		{"https://platform.claude.com/workspaces/wrkspc_01abc/sessions/sesn_01x?event=sevt_02", "wrkspc_01abc"},
		{"https://platform.claude.com/workspaces/wrkspc_01abc", "wrkspc_01abc"},
		{"https://platform.claude.com/workspaces/wrkspc_01abc/deployments#top", "wrkspc_01abc"},
		{"https://platform.claude.com/workspaces/default/deployments", ""},
	} {
		got, err := ParseWorkspace(tt.in)
		if err != nil || got != tt.want {
			t.Errorf("ParseWorkspace(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
		}
	}
}

// TestSecurityWorkspaceIsOnlyAnId: the workspace goes into the path of every
// Console link Semper shows, so only an id is taken, and only from the
// Console's own address.
func TestSecurityWorkspaceIsOnlyAnId(t *testing.T) {
	for _, in := range []string{
		"prod",
		"wrkspc_",
		"wrkspc_01/../settings",
		"wrkspc_01abc?x=1",
		"wrkspc_01 abc",
		"workspace_01abc",
		"http://platform.claude.com/workspaces/wrkspc_01abc",
		"https://evil.com/workspaces/wrkspc_01abc",
		"https://platform.claude.com.evil.net/workspaces/wrkspc_01abc",
		"https://user@platform.claude.com/workspaces/wrkspc_01abc",
		"https://platform.claude.com:8443/workspaces/wrkspc_01abc",
		"https://platform.claude.com/settings/workspaces",
		"https://platform.claude.com/workspaces/",
		"https://platform.claude.com/workspaces/wrkspc_01%2F..%2Fx/sessions",
		"https://platform.claude.com/workspaces/javascript:alert(1)",
	} {
		if id, err := ParseWorkspace(in); err == nil {
			t.Errorf("ParseWorkspace(%q) = %q, want a refusal", in, id)
		}
	}
}

func TestConsoleURL(t *testing.T) {
	if got := ConsoleURL("", "deployments"); got != "https://platform.claude.com/workspaces/default/deployments" {
		t.Errorf("default = %s", got)
	}
	if got := ConsoleURL("wrkspc_01abc", "deployments"); got != "https://platform.claude.com/workspaces/wrkspc_01abc/deployments" {
		t.Errorf("a workspace = %s", got)
	}
	if got := ConsoleURL("../evil", "deployments"); got != "https://platform.claude.com/workspaces/default/deployments" {
		t.Errorf("a bad workspace = %s, want the Default workspace", got)
	}
}
