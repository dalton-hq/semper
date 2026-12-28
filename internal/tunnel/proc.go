package tunnel

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"time"
)

// ExecRunner runs cloudflared for real, in its own process group, so
// quitting or updating Semper does not end it. Its output goes to a file, never
// to Semper, so it runs on when Semper is gone. It gets only the
// environment it needs: none of Semper's own variables.
type ExecRunner struct{}

// stopWait is how long Stop waits for cloudflared to end before it kills it.
const stopWait = 3 * time.Second

// Start runs bin with args, with stdout and stderr in the file at log,
// started fresh.
func (ExecRunner) Start(bin string, args []string, log string) (Proc, error) {
	f, err := os.OpenFile(log, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return Proc{}, fmt.Errorf("open cloudflared's log: %w", err)
	}
	defer f.Close() // cloudflared has its own copy
	cmd := exec.Command(bin, args...)
	cmd.Stdout, cmd.Stderr = f, f
	cmd.Env = childEnv()
	cmd.SysProcAttr = ownGroup()
	if err := cmd.Start(); err != nil {
		return Proc{}, fmt.Errorf("start cloudflared: %w", err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait() // reaps it, so a pid that ended never looks alive
		close(done)
	}()
	return Proc{Pid: cmd.Process.Pid, Done: done}, nil
}

// Stop asks pid's process group to end, then kills it after stopWait.
func (r ExecRunner) Stop(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("no process %d", pid)
	}
	if err := terminate(pid); err != nil {
		return err
	}
	for deadline := time.Now().Add(stopWait); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if !r.Alive(pid) {
			return nil
		}
	}
	return kill(pid)
}

// childEnv is what cloudflared sees of the environment: where to find
// programs, the home folder and the temporary folder. Never a TUNNEL_
// variable or a key Semper was started with.
func childEnv() []string {
	keys := []string{"PATH", "HOME", "TMPDIR", "USER", "LANG"}
	if runtime.GOOS == "windows" {
		keys = []string{"PATH", "SystemRoot", "SystemDrive", "TEMP", "TMP", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "ProgramData"}
	}
	var env []string
	for _, k := range keys {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}
