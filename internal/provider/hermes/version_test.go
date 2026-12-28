package hermes

import (
	"context"
	"testing"

	"github.com/dalton-hq/semper/internal/provider"
)

// TestToolVersionIsWhatHermesHealthSays: the version is the health answer's
// (DECISIONS 149), read again each time, and a Hermes that stopped answering
// says no version and a mapped error.
func TestToolVersionIsWhatHermesHealthSays(t *testing.T) {
	var _ provider.Versioner = (*Adapter)(nil)
	e := newEnv(t)
	if v, err := e.a.ToolVersion(context.Background()); v != "mock" || err != nil {
		t.Fatalf("version = %q, %v", v, err)
	}
	e.m.SetVersion("0.21.1")
	if v, _ := e.a.ToolVersion(context.Background()); v != "0.21.1" {
		t.Errorf("version after an update = %q", v)
	}
	e.m.Close()
	if v, err := e.a.ToolVersion(context.Background()); v != "" || err == nil {
		t.Errorf("a Hermes that does not answer gave %q, %v", v, err)
	}
	if v, err := New(nil, Options{}).ToolVersion(context.Background()); v != "" || err != nil {
		t.Errorf("no profile gave %q, %v", v, err)
	}
}
