package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/provider/claudedesktop"
)

// TestClaudeDesktopIsOffUntilTurnedOn: nothing runs until the person turns it
// on; then Semper reads Claude's folder from CLAUDE_CONFIG_DIR, says where,
// and saves only that it is on. Turning it off stops it.
func TestClaudeDesktopIsOffUntilTurnedOn(t *testing.T) {
	home := shortHome(t)
	claudeDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(claudeDir, "scheduled-tasks", "daily-review"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := newCLIRun()
	d := r.deps(home)
	getenv := d.Getenv
	d.Getenv = func(k string) string {
		if k == "CLAUDE_CONFIG_DIR" {
			return claudeDir
		}
		return getenv(k)
	}
	c := newDesktopConnector(d)
	ctx := context.Background()
	if spec, err := c.spec(ctx); err != nil || spec != nil {
		t.Fatalf("before it is on: %v, %v", spec, err)
	}
	spec, err := c.Connect(ctx, api.ConnectRequest{Provider: claudedesktop.ID})
	if err != nil {
		t.Fatal(err)
	}
	if spec.Provider.ID() != claudedesktop.ID || spec.Address != claudeDir || spec.CredentialSource != "local-files" {
		t.Errorf("spec = %+v", spec)
	}
	cfg, _ := config.Load(config.File(home))
	if !cfg.ClaudeDesktop.Enabled || cfg.ClaudeDesktop.Dir != "" {
		t.Errorf("config = %+v", cfg.ClaudeDesktop)
	}
	if again, err := c.spec(ctx); err != nil || again == nil {
		t.Errorf("after it is on: %v, %v", again, err)
	}
	if _, err := c.Disconnect(ctx, claudedesktop.ID, ""); err != nil {
		t.Fatal(err)
	}
	if spec, _ := c.spec(ctx); spec != nil {
		t.Errorf("after it is off: %+v", spec)
	}
}

// TestClaudeDesktopWithoutAFolderSaysSo: a folder that is not there is
// refused in words and nothing is saved.
func TestClaudeDesktopWithoutAFolderSaysSo(t *testing.T) {
	home := shortHome(t)
	r := newCLIRun()
	d := r.deps(home)
	_, err := newDesktopConnector(d).Connect(context.Background(), api.ConnectRequest{Provider: claudedesktop.ID})
	if err == nil || !strings.Contains(err.Error(), "Semper cannot read Claude's folder at /nonexistent/.claude") {
		t.Errorf("err = %v", err)
	}
	if cfg, _ := config.Load(config.File(home)); cfg.ClaudeDesktop.Enabled {
		t.Error("saved as on")
	}
}
