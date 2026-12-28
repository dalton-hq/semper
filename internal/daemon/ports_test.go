package daemon

import (
	"testing"

	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/devices"
	"github.com/dalton-hq/semper/internal/official"
)

// TestEveryDoorHasItsOwnPort: the app's door, official mode's MCP door, the
// device door and the hooks door each listen on their own default port, so
// turning one on never stops another (DECISIONS 175, 220, 222).
func TestEveryDoorHasItsOwnPort(t *testing.T) {
	doors := map[string]int{
		"the app":       DefaultPort,
		"official mode": official.DefaultPort,
		"devices":       devices.DefaultPort,
		"hooks":         config.DefaultHooksPort,
	}
	seen := map[int]string{}
	for name, port := range doors {
		if other, ok := seen[port]; ok {
			t.Errorf("%s and %s both default to port %d", name, other, port)
		}
		seen[port] = name
	}
}
