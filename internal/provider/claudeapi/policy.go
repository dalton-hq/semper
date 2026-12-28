// Package claudeapi is how Semper talks to Anthropic's API (docs/CLAUDE_API.md,
// DECISIONS 065): the network policy, and one small HTTP client shared by the
// Claude Managed Agents provider and the Claude Code routines provider.
//
// A Claude API key or a routine token goes only to https://api.anthropic.com
// on port 443: never another host, never plain http, never user info in the
// URL, never after a redirect. Loopback is open only to tests and the demo,
// through a field set in code.
package claudeapi

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// The API Semper talks to, and the values it sends with every call.
const (
	// BaseURL is Anthropic's API. Semper never sends a key anywhere else.
	BaseURL = "https://api.anthropic.com"
	// Host is BaseURL's host.
	Host = "api.anthropic.com"
	// Version is the anthropic-version header (docs/CLAUDE_API.md 3).
	Version = "2026-10-21"
	// BetaManagedAgents is the beta header every Managed Agents call carries.
	BetaManagedAgents = "managed-agents-2026-04-01"
	// BetaRoutines is the routine fire beta header. The endpoint accepts calls
	// with and without it; Semper sends it so a later dated version is a choice.
	BetaRoutines = "experimental-cc-routine-2026-04-01"
)

// ErrHostNotAllowed means a key or token would go somewhere other than
// Anthropic's API. Nothing was sent.
var ErrHostNotAllowed = errors.New("host is not allowed to receive a Claude key")

// Policy decides which URLs may receive a Claude key or routine token.
type Policy struct {
	// AllowLoopback lets tests and the demo talk to a mock on this computer.
	// Set it in code only, never from the environment or a flag.
	AllowLoopback bool
}

// Check returns nil when rawURL may receive a key: https, the host
// api.anthropic.com exactly, port 443, no user info. With AllowLoopback, also
// http or https to 127.0.0.1, ::1 or localhost on any port.
func (p Policy) Check(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return deny("", "not an absolute URL")
	}
	host := strings.ToLower(u.Hostname())
	if u.User != nil {
		return deny(host, "URL has user info")
	}
	if p.AllowLoopback && isLoopback(host) && (u.Scheme == "http" || u.Scheme == "https") {
		return nil
	}
	switch {
	case u.Scheme != "https":
		return deny(host, "not https")
	case u.Port() != "" && u.Port() != "443":
		return deny(host, "not port 443")
	case host != Host:
		return deny(host, "not "+Host)
	}
	return nil
}

func isLoopback(host string) bool {
	return host == "127.0.0.1" || host == "::1" || host == "localhost"
}

func deny(host, why string) error {
	if host == "" {
		return fmt.Errorf("%w: %s", ErrHostNotAllowed, why)
	}
	return fmt.Errorf("%w: %s: %s", ErrHostNotAllowed, host, why)
}

// routineID is the shape of a routine's id: "trig_" and letters and digits.
var routineID = regexp.MustCompile(`^trig_[A-Za-z0-9]{1,64}$`)

// FirePath is the path that starts a routine (docs/CLAUDE_API.md 6).
func FirePath(id string) string { return "/v1/claude_code/routines/" + id + "/fire" }

// ParseRoutine reads a routine's id from its fire URL, as Claude Code's web
// UI shows it, or from the bare id. The URL must be the fire endpoint on
// api.anthropic.com and nothing else. Semper keeps only the id: it never sends
// the token to the URL the person pasted, it builds the request from BaseURL.
func ParseRoutine(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if routineID.MatchString(raw) {
		return raw, nil
	}
	bad := fmt.Errorf("%w: use the routine's fire URL, https://%s/v1/claude_code/routines/trig_.../fire", ErrHostNotAllowed, Host)
	if strings.ContainsAny(raw, "#") {
		return "", bad
	}
	u, err := url.Parse(raw)
	if err != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" {
		return "", bad
	}
	if (Policy{}).Check(raw) != nil {
		return "", bad
	}
	rest, ok := strings.CutPrefix(u.Path, "/v1/claude_code/routines/")
	if !ok {
		return "", bad
	}
	id, tail, _ := strings.Cut(rest, "/")
	if tail != "fire" || !routineID.MatchString(id) {
		return "", bad
	}
	return id, nil
}

// The Claude Console, where "Open in Claude" goes for Managed Agents
// (docs/CLAUDE_API.md 1.7). Nothing is ever sent there: Semper only links.
const (
	ConsoleHost = "platform.claude.com"
	// WorkspaceHeader names the workspace a key resolved to on every answer
	// that passed authentication, the Default workspace included (Docs,
	// Workspaces: "Identify the workspace behind an API response").
	WorkspaceHeader = "Anthropic-Workspace-Id"
	// defaultWorkspace is the Console's path segment for the Default workspace.
	defaultWorkspace = "default"
)

// workspaceID is the shape of a workspace id (Docs: "Workspace identifiers
// use the wrkspc_ prefix").
var workspaceID = regexp.MustCompile(`^wrkspc_[A-Za-z0-9]{1,64}$`)

// ValidWorkspace reports whether id is a workspace id.
func ValidWorkspace(id string) bool { return workspaceID.MatchString(id) }

// ErrBadWorkspace means Semper could not read a workspace id.
var ErrBadWorkspace = errors.New("a workspace id starts with wrkspc_, such as wrkspc_01abc. Copy it from the Claude Console's address bar, " +
	"or paste the address. Leave it empty for the Default workspace")

// ParseWorkspace reads the workspace Console links open in (DECISIONS 103):
// a workspace id, or any Claude Console address inside the workspace,
// https://platform.claude.com/workspaces/<id>/... Empty and "default" are
// the Default workspace, returned as "". Only an id is kept, because it goes
// into the path of every Console link.
func ParseWorkspace(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, defaultWorkspace) {
		return "", nil
	}
	if workspaceID.MatchString(raw) {
		return raw, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawPath != "" || strings.ToLower(u.Host) != ConsoleHost {
		return "", ErrBadWorkspace
	}
	rest, ok := strings.CutPrefix(u.Path, "/workspaces/")
	if !ok {
		return "", ErrBadWorkspace
	}
	seg, _, _ := strings.Cut(rest, "/")
	switch {
	case seg == defaultWorkspace:
		return "", nil
	case workspaceID.MatchString(seg):
		return seg, nil
	}
	return "", ErrBadWorkspace
}

// ConsoleURL is a Console page in a workspace: the Default workspace when
// workspace is empty or not an id.
func ConsoleURL(workspace, path string) string {
	if !workspaceID.MatchString(workspace) {
		workspace = defaultWorkspace
	}
	return "https://" + ConsoleHost + "/workspaces/" + workspace + "/" + path
}
