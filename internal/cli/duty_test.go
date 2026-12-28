package cli

import (
	"context"
	"strings"
	"testing"
	"time"
)

// startWait is how long a test waits for serve to say it runs. It takes a
// quarter of a second in use and about 3 s under -race alone, and passed 10 s
// beside every other package.
const startWait = 30 * time.Second

// serveMock runs semper serve --provider mock in home until the test ends.
func serveMock(t *testing.T, home string, flags ...string) {
	t.Helper()
	server := newCLIRun()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Execute(ctx, append([]string{"serve", "--provider", "mock", "--port", "0"}, flags...), server.deps(home))
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
	})
	deadline := time.Now().Add(startWait)
	for !strings.Contains(server.out.String(), "Semper is running at") {
		if time.Now().After(deadline) {
			t.Fatalf("serve did not start: %q %q", server.out.String(), server.errOut.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func runDuty(t *testing.T, home string, args ...string) (string, error) {
	t.Helper()
	r := newCLIRun()
	err := Execute(context.Background(), append([]string{"duty"}, args...), r.deps(home))
	return r.out.String(), err
}

func TestDutyListWithNoDeadlines(t *testing.T) {
	home := shortHome(t)
	serveMock(t, home, "--scenario", "claude") // it makes no deadline of its own
	if out, err := runDuty(t, home, "list"); err != nil || !strings.Contains(out, "No deadlines yet") {
		t.Fatalf("list = %q, %v", out, err)
	}
}

func TestDutyAddListEditRemove(t *testing.T) {
	home := shortHome(t)
	serveMock(t, home, "--scenario", "claude") // "demo" brings a deadline of its own

	// The demo agents arrive with the first roster read. The demo then makes a
	// deadline of its own, at any moment from here.
	var out string
	var err error
	deadline := time.Now().Add(10 * time.Second)
	for {
		out, err = runDuty(t, home, "add", "--agent", "claude:agent_01demosupport", "--name", "Daily post drafted", "--daily", "10:00", "--tz", "Asia/Jerusalem")
		if err == nil || !strings.Contains(err.Error(), "does not know the agent") || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if !strings.Contains(out, "Added the deadline daily-post-drafted.") || !strings.Contains(out, "Next due") {
		t.Errorf("add said %q", out)
	}

	out, err = runDuty(t, home, "list")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"daily-post-drafted: Daily post drafted (claude:agent_01demosupport)", "Every day by 10:00, Asia/Jerusalem",
		"grace 15m", "a report that names it counts", "Not decided yet", "Next due"} {
		if !strings.Contains(out, want) {
			t.Errorf("list %q lacks %q", out, want)
		}
	}

	// The same id twice is refused, in the daemon's words.
	if _, err := runDuty(t, home, "add", "--agent", "claude:agent_01demosupport", "--name", "Daily post drafted", "--daily", "11:00", "--tz", "UTC"); err == nil ||
		!strings.Contains(err.Error(), "exists already") {
		t.Errorf("a second add = %v", err)
	}

	out, err = runDuty(t, home, "edit", "daily-post-drafted", "--weekly", "fri 17:00", "--grace", "30m", "--counts", "any")
	if err != nil || !strings.Contains(out, "Saved the deadline daily-post-drafted.") {
		t.Fatalf("edit = %q, %v", out, err)
	}
	out, _ = runDuty(t, home, "list")
	for _, want := range []string{"Every Friday by 17:00, Asia/Jerusalem", "grace 30m", "any message counts", "Daily post drafted"} {
		if !strings.Contains(out, want) {
			t.Errorf("after edit, list %q lacks %q", out, want)
		}
	}
	if out, err = runDuty(t, home, "edit", "daily-post-drafted", "--pause"); err != nil || !strings.Contains(out, "Paused") {
		t.Errorf("pause = %q, %v", out, err)
	}
	if out, _ = runDuty(t, home, "list"); !strings.Contains(out, "Paused.") {
		t.Errorf("list after pause = %q", out)
	}

	if out, err = runDuty(t, home, "rm", "daily-post-drafted"); err != nil || !strings.Contains(out, "Deleted the deadline daily-post-drafted.") {
		t.Errorf("rm = %q, %v", out, err)
	}
	if _, err := runDuty(t, home, "rm", "daily-post-drafted"); err == nil || err.Error() != "There is no deadline with the id daily-post-drafted." {
		t.Errorf("rm again = %v", err)
	}
	if _, err := runDuty(t, home, "edit", "nope", "--daily", "09:00"); err == nil || err.Error() != "There is no deadline with the id nope." {
		t.Errorf("edit unknown = %v", err)
	}
}

func TestDutyCommandsCheckBeforeAsking(t *testing.T) {
	home := shortHome(t)
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"add", "--name", "x", "--daily", "10:00"}, "--agent"},
		{[]string{"add", "--agent", "hermes:a", "--daily", "10:00"}, "--name"},
		{[]string{"add", "--agent", "hermes:a", "--name", "x"}, "Say when it is due"},
		{[]string{"add", "--agent", "hermes:a", "--name", "x", "--daily", "10:00", "--weekdays", "9:00"}, "Pick one schedule"},
		{[]string{"add", "--agent", "hermes:a", "--name", "x", "--daily", "25:00"}, "HH:MM"},
		{[]string{"add", "--agent", "hermes:a", "--name", "x", "--weekly", "funday 10:00"}, "day"},
		{[]string{"add", "--agent", "hermes:a", "--name", "!!!", "--daily", "10:00"}, "--id"},
		{[]string{"add", "--agent", "hermes:a", "--name", "x", "--daily", "10:00", "--counts", "maybe"}, "--counts"},
		{[]string{"edit", "x", "--pause", "--resume"}, "--pause or --resume"},
		{[]string{"list"}, "Semper is not running. Start it with semper serve."},
	}
	for _, c := range cases {
		args := c.args
		if args[0] == "add" {
			args = append(args, "--tz", "UTC")
		}
		_, err := runDuty(t, home, args...)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want it to mention %q", c.args, err, c.want)
		}
	}
}

func TestPresetsBecomeCron(t *testing.T) {
	cases := []struct{ daily, weekdays, weekly, want string }{
		{"10:00", "", "", "0 10 * * *"},
		{"", "8:30", "", "30 8 * * 1-5"},
		{"", "", "fri 17:00", "0 17 * * 5"},
		{"", "", "Sunday 09:05", "5 9 * * 0"},
	}
	for _, c := range cases {
		got, err := preset(c.daily, c.weekdays, c.weekly)
		if err != nil || got != c.want {
			t.Errorf("preset(%q, %q, %q) = %q, %v; want %q", c.daily, c.weekdays, c.weekly, got, err, c.want)
		}
	}
}

func TestTheLocalTimeZoneComesFromTZOrTheSystem(t *testing.T) {
	env := func(tz string) func(string) string {
		return func(k string) string {
			if k == "TZ" {
				return tz
			}
			return ""
		}
	}
	if got := localZone(env("Europe/London"), func(string) (string, error) { return "", nil }); got != "Europe/London" {
		t.Errorf("from TZ: %q", got)
	}
	link := func(string) (string, error) { return "/var/db/timezone/zoneinfo/Asia/Jerusalem", nil }
	if got := localZone(env(""), link); got != "Asia/Jerusalem" {
		t.Errorf("from /etc/localtime: %q", got)
	}
	if got := localZone(env(":Not/AZone"), func(string) (string, error) { return "", nil }); got != "" {
		t.Errorf("unknown: %q", got)
	}
}
