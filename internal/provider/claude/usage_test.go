package claude

import (
	"github.com/dalton-hq/semper/internal/poller"
	"testing"

	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	"github.com/dalton-hq/semper/internal/usage/usagetest"
)

func TestUsageDeclaresEveryRouteAndNoOther(t *testing.T) {
	tool := Usage(poller.UsageCadence())
	if err := tool.Check(); err != nil {
		t.Fatal(err)
	}
	if tool.ID != string(ID) || tool.Provider != string(ID) {
		t.Errorf("id %q, provider %q", tool.ID, tool.Provider)
	}
	if len(tool.Hosts) != 1 || tool.Hosts[0].Host != claudeapi.Host {
		t.Errorf("hosts %+v, the policy allows only %s", tool.Hosts, claudeapi.Host)
	}
	usagetest.CheckRoutes(t, ".", tool, []string{"/v1/"})
}
