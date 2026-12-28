//go:build !windows

package tunnel

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The real runner, with /bin/sh standing in for cloudflared: its own
// process group, its output in the log, none of Semper's variables, and
// Stop ends it.
func TestExecRunnerRunsItInItsOwnGroup(t *testing.T) {
	t.Setenv("SEMPER_TEST_SECRET", "do-not-pass-me")
	t.Setenv("TUNNEL_TOKEN", "do-not-pass-me-either")
	log := filepath.Join(t.TempDir(), "cloudflared.log")
	var r ExecRunner
	p, err := r.Start("/bin/sh", []string{"-c", `echo "secret=$SEMPER_TEST_SECRET token=$TUNNEL_TOKEN home=$HOME"; exec sleep 30`}, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Kill(-p.Pid, syscall.SIGKILL) })
	if g, err := syscall.Getpgid(p.Pid); err != nil || g != p.Pid {
		t.Errorf("process group %d (%v), want its own, %d", g, err, p.Pid)
	}
	if !r.Alive(p.Pid) {
		t.Fatal("not alive after Start")
	}
	deadline := time.Now().Add(5 * time.Second)
	var out string
	for time.Now().Before(deadline) {
		b, _ := os.ReadFile(log)
		if out = string(b); strings.Contains(out, "home=") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if strings.Contains(out, "do-not-pass") || !strings.Contains(out, "home="+os.Getenv("HOME")) {
		t.Errorf("the child saw %q", out)
	}
	if err := r.Stop(p.Pid); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.Done:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not end it")
	}
	if r.Alive(p.Pid) {
		t.Error("alive after Stop")
	}
}
