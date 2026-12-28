package official

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Tailscale is what Semper learned about the person's Tailscale, read only
// when the person opens the setup. Semper never runs `tailscale serve` for
// them: it shows the command (DECISIONS 175).
type Tailscale struct {
	Installed bool
	LoggedIn  bool
	// DNSName is this computer's name on the tailnet, without the final dot.
	DNSName string
	// Problem says in one sentence what is missing, when something is.
	Problem string
}

// ServeCommand is the exact command that serves Semper's MCP port over
// HTTPS on the tailnet, and nowhere else.
func ServeCommand(port int) string { return fmt.Sprintf("tailscale serve --bg %d", port) }

// ServeOffCommand stops it.
const ServeOffCommand = "tailscale serve --https=443 off"

// ConnectorURL is the address Grok Bot's custom connector points at, once
// the port is served: "" while the tailnet name is unknown.
func (t Tailscale) ConnectorURL() string {
	if t.DNSName == "" {
		return ""
	}
	return "https://" + t.DNSName + Path
}

// Runner runs a command and returns its standard output.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// ExecRunner runs the command for real.
func ExecRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}

// macApp is where the Tailscale app for macOS keeps its command line tool.
const macApp = "/Applications/Tailscale.app/Contents/MacOS/Tailscale"

// tailscaleBinary finds the CLI: on the PATH, or inside the Mac app.
func tailscaleBinary() string {
	if p, err := exec.LookPath("tailscale"); err == nil {
		return p
	}
	if _, err := os.Stat(macApp); err == nil {
		return macApp
	}
	return ""
}

// DetectTailscale asks `tailscale status --json`, which only reads. bin ""
// finds the CLI; tests pass a name and a fake runner.
func DetectTailscale(ctx context.Context, bin string, run Runner) Tailscale {
	if bin == "" {
		bin = tailscaleBinary()
	}
	if bin == "" {
		return Tailscale{Problem: "Tailscale is not installed on this computer. Install it from tailscale.com, sign in, then look again."}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := run(ctx, bin, "status", "--json")
	var ee *exec.Error
	if errors.As(err, &ee) || errors.Is(err, exec.ErrNotFound) {
		return Tailscale{Problem: "Tailscale is not installed on this computer. Install it from tailscale.com, sign in, then look again."}
	}
	var st struct {
		BackendState string `json:"BackendState"`
		Self         *struct {
			DNSName string `json:"DNSName"`
		} `json:"Self"`
	}
	if jerr := json.Unmarshal(out, &st); jerr != nil {
		return Tailscale{Installed: true, Problem: "Tailscale did not answer. Open the Tailscale app, then look again."}
	}
	t := Tailscale{Installed: true}
	if st.BackendState != "Running" {
		t.Problem = "Tailscale is not signed in or not on. Open Tailscale, sign in, then look again."
		return t
	}
	t.LoggedIn = true
	if st.Self != nil {
		t.DNSName = strings.TrimSuffix(st.Self.DNSName, ".")
	}
	if t.DNSName == "" {
		t.Problem = "Tailscale has no name for this computer yet. Turn on MagicDNS in Tailscale's admin console, then look again."
	}
	return t
}
