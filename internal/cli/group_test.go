package cli

import (
	"context"
	"strings"
	"testing"
	"time"
)

func runGroup(t *testing.T, home string, args ...string) (string, error) {
	t.Helper()
	r := newCLIRun()
	err := Execute(context.Background(), append([]string{"group"}, args...), r.deps(home))
	return r.out.String(), err
}

// groupBlock is one group's lines of semper group list.
func groupBlock(list, name string) string {
	i := strings.Index(list, name+" (grp_")
	if i < 0 {
		return ""
	}
	first, rest, _ := strings.Cut(list[i:], "\n")
	for line := range strings.Lines(rest) {
		if strings.Contains(line, " (grp_") {
			break
		}
		first += "\n" + strings.TrimRight(line, "\n")
	}
	return first
}

func TestGroupSaveListEditArchiveRestore(t *testing.T) {
	home := shortHome(t)
	serveMock(t, home, "--scenario", "claude") // it saves no group of its own

	out, err := runGroup(t, home, "list")
	// The demo makes a group of its own, Launch team, once its agents are here.
	if err != nil || !strings.Contains(out, "No groups yet") && !strings.Contains(out, "Launch team") {
		t.Fatalf("list = %q, %v", out, err)
	}
	// The demo agents arrive with the first roster read.
	deadline := time.Now().Add(10 * time.Second)
	for {
		out, err = runGroup(t, home, "save", "--name", "Night crew", "--agent", "claude:agent_01demosupport", "--agent", "claude:agent_01demorelease", "--note", "Answer in one paragraph.")
		if err == nil || !strings.Contains(err.Error(), "does not know the agent") || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if !strings.Contains(out, "Saved the group Night crew (2 agents).") {
		t.Errorf("save said %q", out)
	}

	out, err = runGroup(t, home, "list")
	if err != nil {
		t.Fatal(err)
	}
	out = groupBlock(out, "Night crew")
	for _, want := range []string{"Night crew (grp_", "2 agents", "claude:agent_01demosupport", "claude:agent_01demorelease", "Note: Answer in one paragraph."} {
		if !strings.Contains(out, want) {
			t.Errorf("list %q lacks %q", out, want)
		}
	}

	// Edit by name: only the flags given change.
	if out, err = runGroup(t, home, "save", "night crew", "--agent", "claude-routines:trig_01demoreview"); err != nil || !strings.Contains(out, "Saved the group Night crew (1 agent).") {
		t.Fatalf("edit = %q, %v", out, err)
	}
	out, _ = runGroup(t, home, "list")
	if out = groupBlock(out, "Night crew"); !strings.Contains(out, "claude-routines:trig_01demoreview") || strings.Contains(out, "claude:agent_01demosupport") || !strings.Contains(out, "Note: Answer") {
		t.Errorf("after edit, list = %q", out)
	}
	if _, err := runGroup(t, home, "save", "--name", "NIGHT CREW", "--agent", "claude:agent_01demosupport"); err == nil || err.Error() != "Another group is called NIGHT CREW." {
		t.Errorf("a taken name = %v", err)
	}

	if out, err = runGroup(t, home, "archive", "Night crew"); err != nil || !strings.Contains(out, "Archived the group Night crew. Past sends keep its name.") {
		t.Errorf("archive = %q, %v", out, err)
	}
	out, _ = runGroup(t, home, "list")
	if out = groupBlock(out, "Night crew"); !strings.Contains(out, "Archived.") {
		t.Errorf("list after archive = %q", out)
	}
	if out, err = runGroup(t, home, "restore", "Night crew"); err != nil || !strings.Contains(out, "Restored the group Night crew.") {
		t.Errorf("restore = %q, %v", out, err)
	}
	if _, err := runGroup(t, home, "archive", "nope"); err == nil || err.Error() != "There is no group called nope." {
		t.Errorf("archive unknown = %v", err)
	}
}

func TestGroupCommandsCheckBeforeAsking(t *testing.T) {
	home := shortHome(t)
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"save", "--agent", "claude-duet:planner"}, "Give the group a name with --name."},
		{[]string{"save", "--name", "x"}, "Pick its agents with --agent, once per agent."},
		{[]string{"save", "--name", "x", "--agent", "planner"}, "Semper does not know which agent \"planner\" is. An agent's id names its provider first, like hermes:hermes-agent: it ends the address of the agent's page in the app."},
		{[]string{"list"}, "Semper is not running. Start it with semper serve."},
	} {
		if _, err := runGroup(t, home, tt.args...); err == nil || err.Error() != tt.want {
			t.Errorf("%v = %v, want %q", tt.args, err, tt.want)
		}
	}
}
