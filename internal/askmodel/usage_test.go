package askmodel

import (
	"strings"
	"testing"

	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	"github.com/dalton-hq/semper/internal/usage/usagetest"
)

func TestUsageDeclaresEveryRoute(t *testing.T) {
	a, l, c := AnthropicUsage(), LocalUsage(), CodexUsage()
	for _, tool := range []struct {
		name string
		err  error
	}{{"anthropic", a.Check()}, {"local", l.Check()}, {"codex", c.Check()}} {
		if tool.err != nil {
			t.Errorf("%s: %v", tool.name, tool.err)
		}
	}
	if a.Hosts[0].Host != claudeapi.Host {
		t.Errorf("Anthropic's host %q", a.Hosts[0].Host)
	}
	if !strings.Contains(l.Hosts[0].Host, DefaultLocalURL) {
		t.Errorf("the local host does not name %s", DefaultLocalURL)
	}
	// Both backends' routes live in this one package.
	both := a
	both.Reads = append(append(both.Reads[:0:0], a.Reads...), l.Reads...)
	usagetest.CheckRoutes(t, ".", both, []string{"/v1/", "/models", "/chat/", "/api/"})
}
