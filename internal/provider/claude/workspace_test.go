package claude

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// TestDeploymentLinksOpenTheChosenWorkspace: a routine's "Open in Claude"
// goes to the Console's deployments page of the workspace the person gave,
// else the Default workspace (DECISIONS 103).
func TestDeploymentLinksOpenTheChosenWorkspace(t *testing.T) {
	e := routinesEnv(t)
	if got := routineByID(t, listOne(t, e.a), "depl_01nightly").OpenURL; got != "https://platform.claude.com/workspaces/default/deployments" {
		t.Errorf("without a workspace: %s", got)
	}
	a := newAdapter(t, e.m, Options{Workspace: "wrkspc_01team"})
	if got := routineByID(t, listOne(t, a), "depl_01nightly").OpenURL; got != "https://platform.claude.com/workspaces/wrkspc_01team/deployments" {
		t.Errorf("with a workspace: %s", got)
	}
}

// TestConnectChecksTheWorkspace: Claude names the key's workspace on every
// answer (the anthropic-workspace-id header), so a workspace id that is not
// the key's is refused at connect, with both ids, before any link is wrong.
func TestConnectChecksTheWorkspace(t *testing.T) {
	ctx := context.Background()
	m, _ := newMock(t)
	m.Workspace = "wrkspc_01team"

	if err := newAdapter(t, m, Options{Workspace: "wrkspc_01team"}).Connect(ctx); err != nil {
		t.Errorf("the key's own workspace: %v", err)
	}
	if err := newAdapter(t, m, Options{}).Connect(ctx); err != nil {
		t.Errorf("no workspace given: %v", err)
	}
	err := newAdapter(t, m, Options{Workspace: "wrkspc_01other"}).Connect(ctx)
	var we *WorkspaceError
	if !errors.As(err, &we) || we.Key != "wrkspc_01team" || we.Given != "wrkspc_01other" {
		t.Fatalf("another workspace = %v", err)
	}
	if !strings.Contains(err.Error(), "wrkspc_01team") || !strings.Contains(err.Error(), "wrkspc_01other") {
		t.Errorf("words = %q", err.Error())
	}

	// Without the header, or with one Semper cannot read, nothing is checked.
	m.Workspace = ""
	if err := newAdapter(t, m, Options{Workspace: "wrkspc_01other"}).Connect(ctx); err != nil {
		t.Errorf("no header: %v", err)
	}
	m.Workspace = "not an id"
	if err := newAdapter(t, m, Options{Workspace: "wrkspc_01other"}).Connect(ctx); err != nil {
		t.Errorf("an unreadable header: %v", err)
	}
}
