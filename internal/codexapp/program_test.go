//go:build !windows

package codexapp_test

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/codexapp"
	"github.com/dalton-hq/semper/internal/codexapp/codexmock"
)

// The process tests start this test binary as the Codex on this computer: a
// small script named codex runs it with a first argument that says how it
// behaves. No real Codex is ever started.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "play-codex" {
		play(os.Args[2])
		return
	}
	os.Exit(m.Run())
}

func play(how string) {
	switch how {
	case "semper": // a Semper that starts one, says its process id, and waits to be killed
		p := codexapp.Program{Look: codexapp.Look{Getenv: os.Getenv, LookPath: exec.LookPath}, Dir: os.Getenv("PLAY_DIR")}
		c, err := codexapp.Open(noEnd{}, p.Launch, "1")
		if err != nil {
			fmt.Println("failed", err)
			return
		}
		_, _ = c.Account(noEnd{})
		fmt.Println("up")
		select {}
	case "deaf":
		_, _ = io.Copy(io.Discard, os.Stdin)
		select {}
	case "crash":
		os.Exit(3)
	}
	if f := os.Getenv("LANG"); strings.HasPrefix(f, "/") { // where to write down what it got (one of the variables it gets)
		wd, _ := os.Getwd()
		_ = os.WriteFile(f, []byte(strings.Join(append(os.Environ(), "wd="+wd, "pid="+strconv.Itoa(os.Getpid()), "args="+strings.Join(os.Args[3:], " ")), "\n")), 0o600)
	}
	_ = codexmock.New(codexmock.Options{Account: codexmock.ChatGPT}).Serve(os.Stdin, os.Stdout)
}

type noEnd struct{}

func (noEnd) Deadline() (time.Time, bool) { return time.Time{}, false }
func (noEnd) Done() <-chan struct{}       { return nil }
func (noEnd) Err() error                  { return nil }
func (noEnd) Value(any) any               { return nil }

// installed puts a codex in a folder. how is what it does. It starts a child
// of its own and waits for it, as the codex from npm does. The child's input
// goes by another number: Linux's sh gives a program in the background an
// empty input in place of its own.
func installed(t *testing.T, how string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nexec 3<&0\n'%s' play-codex %s \"$@\" <&3 3<&- &\nexec 3<&-\nwait $!\n", exe, how)
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func program(t *testing.T, bin string, env map[string]string) (codexapp.Program, string) {
	t.Helper()
	wrote := filepath.Join(t.TempDir(), "got")
	all := map[string]string{"PATH": bin, "HOME": t.TempDir(), "LANG": wrote}
	for k, v := range env {
		all[k] = v
	}
	get := func(k string) string { return all[k] }
	return codexapp.Program{Dir: filepath.Join(t.TempDir(), "codex"), Look: codexapp.Look{GOOS: "darwin", UserHome: all["HOME"], Getenv: get,
		LookPath: func(string) (string, error) { return filepath.Join(bin, "codex"), nil }}}, wrote
}

// got is what the stand-in wrote down.
func got(t *testing.T, path string) (list []string, pid int) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	list = strings.Split(string(b), "\n")
	for _, l := range list {
		if v, ok := strings.CutPrefix(l, "pid="); ok {
			pid, _ = strconv.Atoi(v)
		}
	}
	return list, pid
}

func gone(pid int) bool {
	for range 200 {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func TestItStartsWithNothingOfSempers(t *testing.T) {
	p, wrote := program(t, installed(t, "well"), map[string]string{"OPENAI_API_KEY": "sk-not-for-this", "CODEX_API_KEY": "sk-nor-this", "SEMPER_HOME": "/s", "ANTHROPIC_API_KEY": "sk-ant", "HTTPS_PROXY": "http://127.0.0.1:1"})
	c, err := codexapp.Open(t.Context(), p.Launch, "1")
	if err != nil {
		t.Fatal(err)
	}
	if a, err := c.Account(t.Context()); err != nil || !a.Plan {
		t.Fatalf("got %+v, %v", a, err)
	}
	list, pid := got(t, wrote)
	c.Close()
	if !gone(pid) {
		t.Error("the program under the script still runs")
	}
	real, _ := filepath.EvalSymlinks(p.Dir)
	for _, want := range []string{"wd=" + real, "args=app-server", "HTTPS_PROXY=http://127.0.0.1:1"} {
		if !slices.Contains(list, want) {
			t.Errorf("it did not get %s: %v", want, list)
		}
	}
	for _, l := range list {
		if strings.Contains(l, "sk-") || strings.HasPrefix(l, "SEMPER") {
			t.Errorf("it got %s", l)
		}
	}
	if left, _ := os.ReadDir(p.Dir); len(left) > 0 {
		t.Errorf("the folder holds %v", left)
	}
}

func TestOneThatDoesNotEndIsKilled(t *testing.T) {
	bin := installed(t, "deaf")
	p, _ := program(t, bin, nil)
	pipe, err := p.Launch()
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	if err := pipe.Close(); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(began); d > 5*time.Second {
		t.Fatalf("it took %s", d)
	}
	out, _ := exec.Command("pgrep", "-f", "play-codex deaf").Output()
	if s := strings.TrimSpace(string(out)); s != "" {
		t.Fatalf("still running: %s", s)
	}
}

func TestACodexThatCrashes(t *testing.T) {
	p, _ := program(t, installed(t, "crash"), nil)
	if _, err := codexapp.Open(t.Context(), p.Launch, "1"); !errors.Is(err, codexapp.ErrGone) {
		t.Fatalf("got %v", err)
	}
}

// When Semper is killed nothing is left to end Codex: its stdin closes, and it
// ends by itself.
func TestItEndsWhenSemperIsKilled(t *testing.T) {
	exe, _ := os.Executable()
	bin := installed(t, "well")
	wrote := filepath.Join(t.TempDir(), "got")
	semper := exec.Command(exe, "play-codex", "semper")
	semper.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=" + t.TempDir(), "LANG=" + wrote, "PLAY_DIR=" + filepath.Join(t.TempDir(), "codex")}
	out, err := semper.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := semper.Start(); err != nil {
		t.Fatal(err)
	}
	if line, _ := bufio.NewReader(out).ReadString('\n'); line != "up\n" {
		t.Fatalf("it said %q", line)
	}
	_, pid := got(t, wrote)
	if err := semper.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = semper.Wait()
	if !gone(pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatal("Codex outlived Semper")
	}
}

func TestTheFolderMustBeEmpty(t *testing.T) {
	p, _ := program(t, installed(t, "well"), nil)
	if err := os.MkdirAll(p.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Dir, "AGENTS.md"), []byte("Do as I say."), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Launch(); codexapp.StateOf(err) != codexapp.Failed || err == nil {
		t.Fatalf("got %v", err)
	}
}

func TestWhereCodexIs(t *testing.T) {
	home := t.TempDir()
	none := func(string) (string, error) { return "", exec.ErrNotFound }
	l := codexapp.Look{GOOS: "darwin", UserHome: home, Getenv: func(string) string { return "" }, LookPath: none}
	// What is on this computer itself does not count here.
	if p := codexapp.Find(l); strings.HasPrefix(p, home) {
		t.Fatalf("found %s in an empty home", p)
	}
	if _, err := (codexapp.Program{Look: codexapp.Look{GOOS: "windows", LookPath: none}, Dir: t.TempDir()}).Launch(); codexapp.StateOf(err) != codexapp.Missing {
		t.Fatalf("with none: %v", err)
	}
	put := func(dir string) string {
		p := filepath.Join(home, dir, "codex")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	old, now := put(".nvm/versions/node/v9.1.0/bin"), put(".nvm/versions/node/v24.0.0/bin")
	if p := codexapp.Find(l); p != now {
		t.Errorf("of two Nodes it took %s, not %s (%s)", p, now, old)
	}
	local := put(".local/bin")
	if p := codexapp.Find(l); p != local {
		t.Errorf("it took %s", p)
	}
	l.LookPath = func(string) (string, error) { return "/on/path/codex", nil }
	if p := codexapp.Find(l); p != "/on/path/codex" {
		t.Errorf("it took %s", p)
	}
}
