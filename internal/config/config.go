// Package config resolves Semper's data folder and reads and writes config.toml.
// The config holds choices only (where Hermes listens, which Claude routines
// to show), never a token or a key.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

// Config is the content of config.toml. A section it does not name, such as
// one an older Semper wrote, is ignored: it loads and starts nothing.
type Config struct {
	GrokBotOfficial GrokBotOfficial `toml:"grokbot_official,omitempty"`
	Connector       Connector       `toml:"connector,omitempty"`
	Hermes          Hermes          `toml:"hermes,omitempty"`
	Claude          Claude          `toml:"claude,omitempty"`
	ClaudeRoutines  ClaudeRoutines  `toml:"claude_routines,omitempty"`
	ClaudeDesktop   ClaudeDesktop   `toml:"claude_desktop,omitempty"`
	VersionCheck    VersionCheck    `toml:"version_check,omitempty"`
	SiteIcons       SiteIcons       `toml:"site_icons,omitempty"`
	Ask             Ask             `toml:"ask,omitempty"`
	Hooks           Hooks           `toml:"hooks,omitempty"`
}

// Hooks is where hooks listen (DECISIONS 218): the mailboxes Semper watches
// and the port of the webhook door. The hooks themselves are inputs, and
// every password and secret is in the keychain.
type Hooks struct {
	// Port is the webhook door's own port on 127.0.0.1, never the app's
	//: 0 is 7727. 7726 is the device door's (DECISIONS 222).
	Port      int       `toml:"port,omitempty"`
	Mailboxes []Mailbox `toml:"mailboxes,omitempty"`
}

// DefaultHooksPort is the webhook door's port unless [hooks] port says.
const DefaultHooksPort = 7727

// DoorPort is the webhook door's port.
func (h Hooks) DoorPort() int {
	if h.Port > 0 {
		return h.Port
	}
	return DefaultHooksPort
}

// Mailbox is one IMAP mailbox a hook can listen to. Its app password is in
// the keychain under MailPasswordPrefix + ID, and goes only to Host.
type Mailbox struct {
	ID      string `toml:"id"`      // id("mbx", host, address)
	Preset  string `toml:"preset"`  // gmail | icloud | fastmail | yahoo | other
	Address string `toml:"address"` // the sign-in name, and the mailbox's own address
	Host    string `toml:"host"`    // the one host its password goes to, over TLS
	Port    int    `toml:"port"`    // 993
	// TrustedCheck is the id the person's mail server writes in its
	// Authentication-Results header (mx.google.com for Gmail). Empty: no
	// sender is verified, so every match waits for a click.
	TrustedCheck string `toml:"trusted_check,omitempty"`
	// Aliases and AgentAddresses are never hooked: mail from the person and
	// from their agents.
	Aliases        []string `toml:"aliases,omitempty"`
	AgentAddresses []string `toml:"agent_addresses,omitempty"`
}

// MailPasswordPrefix + a mailbox id is the keychain item with its app password.
const MailPasswordPrefix = "mail-password:"

// HookSecretPrefix + a hook id is the keychain item with a webhook hook's secret.
const HookSecretPrefix = "hook-secret:"

// HookBoundaryKeyItem is the keychain item with the key that makes each
// event's fence.
const HookBoundaryKeyItem = "hook-boundary-key"

// GrokBotOfficial is Grok Bot's official mode (DECISIONS 175): Grok Bot's
// agents report to Semper through its MCP server. The server's key and each
// webhook routine's key live in the OS keychain (OfficialKeyItem,
// OfficialWebhookKeyPrefix), never here.
type GrokBotOfficial struct {
	On     bool                   `toml:"on,omitempty"`
	Port   int                    `toml:"port,omitempty"` // 0: 7725
	Agents []GrokBotOfficialAgent `toml:"agents,omitempty"`
}

// GrokBotOfficialAgent is one agent the person set up in official mode.
type GrokBotOfficialAgent struct {
	Key        string `toml:"key"`                   // its Semper id
	AppID      string `toml:"app_id,omitempty"`      // its id in Grok Bot, from its share link
	WebhookURL string `toml:"webhook_url,omitempty"` // its Semper inbox routine
}

// OfficialKeyItem is where official mode's MCP key lives in the OS keychain.
const OfficialKeyItem = "grokbot-official-mcp-key"

// OfficialWebhookKeyPrefix plus an agent's key is where its webhook
// routine's key lives in the OS keychain.
const OfficialWebhookKeyPrefix = "grokbot-official-webhook-key:"

// Connector is the Semper connector for the platforms that sign in with
// OAuth (DECISIONS 198): Claude Duet, OpenAI dots, Meta Muse, Rakazo and other MCP agents, on
// official mode's port. Tokens are in Semper's database, hashed; each MCP
// Events subscription's secret is in the OS keychain
// (ConnectorEventSecretPrefix), never here.
type Connector struct {
	On []string `toml:"on,omitempty"` // providers: claude-duet, openai-dots, meta-muse, rakazo, mcp-agent
	// PublicHost is this computer's name on the tailnet, kept once Funnel
	// was seen carrying the door.
	PublicHost string `toml:"public_host,omitempty"`
	// Door is how platforms reach the door (DECISIONS 230): "relay", the
	// Semper relay, "funnel", the person's own Tailscale Funnel, "address",
	// the person's own https address (DECISIONS 281), or "tunnel", the
	// Cloudflare tunnel Semper runs (DECISIONS 282). Empty is the relay,
	// unless Funnel was set up before (PublicHost is set); while the relay
	// is not live, empty and "relay" are the tunnel.
	Door string `toml:"door,omitempty"`
	// Address is the person's own https address, https://host[:port], such
	// as a tunnel they run. Kept while another door is picked. Never a secret.
	Address string `toml:"address,omitempty"`
	// RelayDomain is the Semper relay's domain; empty is relay.DefaultDomain.
	RelayDomain string `toml:"relay_domain,omitempty"`
}

// RelayKeyItem is where the relay key, this Semper's Ed25519 key on the
// Semper relay, lives in the OS keychain (DECISIONS 230).
const RelayKeyItem = "relay-key"

// RelayCertPrefix starts each keychain item of the relay address's
// certificate and its ACME account key, in pieces (DECISIONS 230).
const RelayCertPrefix = "relay-cert:"

// ConnectorEventSecretPrefix plus a subscription's id is where its signing
// secret lives in the OS keychain.
const ConnectorEventSecretPrefix = "connector-event-secret:"

// VersionCheck is Settings' "Check for new versions" (DECISIONS 157): once a
// day the daemon asks GitHub for Semper's newest release. On unless the person
// turned it off, so an empty file checks.
type VersionCheck struct {
	Off bool `toml:"off,omitempty"`
}

// On reports whether the daemon checks.
func (v VersionCheck) On() bool { return !v.Off }

// SiteIcons is Settings' "Show site icons on links" (DECISIONS 195): a link
// with no curated mark shows the icon its site publishes, which the daemon
// asks the site for. On unless the person turned it off.
type SiteIcons struct {
	Off bool `toml:"off,omitempty"`
}

// On reports whether the daemon fetches site icons.
func (s SiteIcons) On() bool { return !s.Off }

// Ask is where Ask Semper's model runs (DECISIONS 159): off until the person
// picks one. An Anthropic key lives in the OS keychain (AskKeyItem), never here.
type Ask struct {
	Where   string `toml:"where,omitempty"`     // "anthropic" | "local" | "codex"
	Model   string `toml:"model,omitempty"`     // claude-sonnet-5-5, claude-haiku-5-5, the local server's name, or Codex's
	BaseURL string `toml:"base_url,omitempty"`  // local: the model server on this computer
	Effort  string `toml:"effort,omitempty"`    // codex: how hard the model thinks, as Codex says it does by default
	Blind   bool   `toml:"no_images,omitempty"` // codex: the model takes no images
}

// AskKeyItem is where Ask Semper's Anthropic API key lives in the OS
// keychain (service "semper"). It is its own item: Ask Semper and Claude
// Managed Agents may use different keys, and disconnecting one keeps the other.
const AskKeyItem = "ask-anthropic-api-key"

// ClaudeDesktop is Claude Desktop's local scheduled tasks, read only from
// Claude's folder (DECISIONS 087). Off until the person turns it on.
type ClaudeDesktop struct {
	Enabled bool `toml:"enabled,omitempty"`
	// Dir is Claude's folder. Empty: CLAUDE_CONFIG_DIR, else ~/.claude.
	Dir string `toml:"dir,omitempty"`
}

// Configured reports whether the person turned it on.
func (c ClaudeDesktop) Configured() bool { return c.Enabled }

// ClaudeDir is Claude's folder: the one set here, else CLAUDE_CONFIG_DIR
// (Docs: it moves every ~/.claude path), else ~/.claude.
func (c ClaudeDesktop) ClaudeDir(getenv func(string) string, userHome string) string {
	switch {
	case c.Dir != "":
		return c.Dir
	case getenv("CLAUDE_CONFIG_DIR") != "":
		return getenv("CLAUDE_CONFIG_DIR")
	}
	return filepath.Join(userHome, ".claude")
}

// ClaudeKeyItem is where the Claude API key lives in the OS keychain
// (service "semper"). Keys are never written to this file.
const ClaudeKeyItem = "claude-api-key"

// RoutineTokenPrefix plus a routine's id is where that routine's token lives
// in the OS keychain.
const RoutineTokenPrefix = "claude-routine-token:"

// Claude is the connected Claude Managed Agents workspace: the one the API
// key belongs to (docs/CLAUDE_API.md, DECISIONS 066).
type Claude struct {
	Connected bool `toml:"connected,omitempty"`
	// EnvironmentID is where Semper starts its conversation with an agent that
	// has no session to take it from. Empty: Semper picks as CLAUDE_API.md 1.3 says.
	EnvironmentID string `toml:"environment_id,omitempty"`
	// WorkspaceID is the workspace the key belongs to (wrkspc_...), so Console
	// links open there. Empty: the Default workspace (DECISIONS 103).
	WorkspaceID string `toml:"workspace_id,omitempty"`
}

// Configured reports whether `semper claude connect` has run.
func (c Claude) Configured() bool { return c.Connected }

// ClaudeRoutines are the Claude Code routines Semper can start (DECISIONS 067).
type ClaudeRoutines struct {
	Routines []ClaudeRoutine `toml:"routines,omitempty"`
}

// ClaudeRoutine is one routine: its id from the fire URL and its name in Semper.
type ClaudeRoutine struct {
	ID   string `toml:"id"`
	Name string `toml:"name"`
}

// Configured reports whether any routine was added.
func (c ClaudeRoutines) Configured() bool { return len(c.Routines) > 0 }

// HermesKeyPrefix plus a profile's id is where that profile's Hermes Agent
// API key lives in the OS keychain (KeychainService). Keys are never written
// to this file.
const HermesKeyPrefix = "hermes-api-key:"

// Hermes is the connected Hermes Agent: one entry per profile, on this
// computer only (DECISIONS 059).
type Hermes struct {
	Profiles []HermesProfile `toml:"profiles,omitempty"`
}

// HermesProfile is one connected Hermes profile.
type HermesProfile struct {
	ID        string `toml:"id"`         // the Semper agent id: the profile's model id when connected
	BaseURL   string `toml:"base_url"`   // where its API server listens, e.g. http://127.0.0.1:8642
	SessionID string `toml:"session_id"` // the Hermes session Semper talks in
	// ApprovalTimeout is the profile's approvals.timeout in seconds, when the
	// person told Semper (Hermes does not send it); 0 means Hermes's default, 300.
	ApprovalTimeout int `toml:"approval_timeout_s,omitempty"`
}

// Configured reports whether `semper hermes connect` has run.
func (h Hermes) Configured() bool { return len(h.Profiles) > 0 }

// ResolveHome returns SEMPER_HOME, else ~/.semper.
func ResolveHome(getenv func(string) string, userHome string) string {
	if h := getenv(EnvPrefix + "HOME"); h != "" {
		return h
	}
	return filepath.Join(userHome, Current.Home)
}

// KeychainServiceFor is the OS keychain service for a Semper home:
// KeychainService for the default home (~/.semper), "semper@<home>" for any
// other, so a scratch Semper (SEMPER_HOME, the lab) never reads or
// overwrites the real one's keys (DECISIONS 234).
func KeychainServiceFor(home, userHome string) string {
	if home == "" {
		return KeychainService
	}
	home = filepath.Clean(home)
	if home == filepath.Clean(filepath.Join(userHome, Current.Home)) {
		return KeychainService
	}
	return KeychainService + "@" + home
}

// File returns the config path inside a Semper home.
func File(home string) string { return filepath.Join(home, "config.toml") }

// Load reads path. A missing file is an empty config.
func Load(path string) (Config, error) {
	var c Config
	_, err := toml.DecodeFile(path, &c)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("read %s: %w", path, err)
	}
	return c, nil
}

// Save writes path atomically, mode 0600, in a 0700 folder.
func Save(path string, c Config) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("protect %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".config-*.toml")
	if err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("write config: %w", err)
	}
	if err := toml.NewEncoder(tmp).Encode(c); err != nil {
		tmp.Close()
		return fmt.Errorf("write config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	return nil
}
