package daemon

import (
	"slices"
	"testing"

	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
)

// Every platform the connector has can be switched off by a release line and
// has a name in the outbox's lines. Meta Muse was in neither list at first.
func TestEveryConnectorPlatformIsInTheDaemonsLists(t *testing.T) {
	for _, p := range mcpconn.Platforms() {
		if !slices.Contains(remoteSwitchable, p.ID) {
			t.Errorf("a release line cannot switch %s off", p.ID)
		}
		if _, ok := outboxWords[p.ID]; !ok {
			t.Errorf("%s has no words for the outbox", p.ID)
		}
	}
}
