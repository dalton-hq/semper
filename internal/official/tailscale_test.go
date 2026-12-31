package official

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
)

func TestDetectTailscale(t *testing.T) {
	tests := []struct {
		name     string
		bin      string
		out      string
		err      error
		loggedIn bool
		dns      string
		problem  string
	}{
		{"running", "tailscale", `{"BackendState":"Running","Self":{"DNSName":"mac.tail1234.ts.net."}}`, nil, true, "mac.tail1234.ts.net", ""},
		{"signed out", "tailscale", `{"BackendState":"NeedsLogin"}`, errors.New("exit status 1"), false, "", "not signed in"},
		{"stopped", "tailscale", `{"BackendState":"Stopped","Self":{"DNSName":"mac.tail1234.ts.net."}}`, nil, false, "", "not signed in"},
		{"no MagicDNS", "tailscale", `{"BackendState":"Running","Self":{"DNSName":""}}`, nil, true, "", "MagicDNS"},
		{"not installed", "tailscale", ``, &exec.Error{Name: "tailscale", Err: exec.ErrNotFound}, false, "", "not installed"},
		{"garbage", "tailscale", `nope`, nil, false, "", "did not answer"},
	}
	for _, tt := range tests {
		var ran []string
		run := func(_ context.Context, name string, args ...string) ([]byte, error) {
			ran = append([]string{name}, args...)
			return []byte(tt.out), tt.err
		}
		got := DetectTailscale(context.Background(), tt.bin, run)
		if got.LoggedIn != tt.loggedIn || got.DNSName != tt.dns || !strings.Contains(got.Problem, tt.problem) || (tt.problem == "") != (got.Problem == "") {
			t.Errorf("%s: %+v", tt.name, got)
		}
		// It only reads: status, never serve or funnel.
		if strings.Join(ran, " ") != "tailscale status --json" {
			t.Errorf("%s ran %v", tt.name, ran)
		}
	}
}

func TestServeCommandAndConnectorURL(t *testing.T) {
	if got := ServeCommand(7725); got != "tailscale serve --bg 7725" {
		t.Errorf("command = %q", got)
	}
	if got := (Tailscale{DNSName: "mac.tail1234.ts.net"}).ConnectorURL(); got != "https://mac.tail1234.ts.net/mcp" {
		t.Errorf("url = %q", got)
	}
	if (Tailscale{}).ConnectorURL() != "" {
		t.Error("no name, no URL")
	}
}

func TestSkillAndLines(t *testing.T) {
	s := Skill()
	for _, want := range []string{"semper_checkin", "semper_answers", "semper_ask", "semper_ask_approval", "semper_report", "semper_suggest", "Never put secrets"} {
		if !strings.Contains(s, want) {
			t.Errorf("skill lacks %q", want)
		}
	}
	if strings.Contains(s, "—") {
		t.Error("no em dashes in copy")
	}
	if got := AgentLine("blog"); got != "Use the Report to Semper skill. Your Semper id is blog." {
		t.Errorf("line = %q", got)
	}
	if got := RoutineMessage("blog"); !strings.Contains(got, "Semper inbox") || !strings.Contains(got, "webhook") {
		t.Errorf("routine message = %q", got)
	}
}
