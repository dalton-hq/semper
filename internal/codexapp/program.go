package codexapp

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// Program starts the Codex that is installed on this computer.
type Program struct {
	Look Look
	// Dir is the folder it stands in: Semper's own, and empty.
	Dir string
	// Args are for a stand-in only: nil starts `codex app-server`.
	Args []string
}

// stopWait is how long an app-server has to end by itself once its stdin
// closed. It then writes down what it has to, such as a renewed sign-in.
const stopWait = time.Second

// Launch starts one app-server, straight and not through a shell, in a
// process group of its own. What it writes to stderr is dropped: it could
// hold anything.
func (p Program) Launch() (Pipe, error) {
	bin := Find(p.Look)
	if bin == "" {
		return nil, &StateError{State: Missing}
	}
	if err := emptyDir(p.Dir); err != nil {
		return nil, &StateError{State: Failed, Err: err}
	}
	args := p.Args
	if args == nil {
		args = []string{"app-server"}
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, err
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir, cmd.Env, cmd.Stdin, cmd.Stdout, cmd.SysProcAttr = p.Dir, p.Look.environment(bin), inR, outW, ownGroup()
	err = cmd.Start()
	inR.Close() // the process has its own
	outW.Close()
	if err != nil {
		inW.Close()
		outR.Close()
		return nil, &StateError{State: Failed, Err: fmt.Errorf("start codex: %w", err)}
	}
	r := &running{in: inW, out: outR, pid: cmd.Process.Pid, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait() // reaps it: nothing of it is left behind
		killRest(r.pid)
		close(r.done)
	}()
	return r, nil
}

// emptyDir makes sure that the folder is there and has nothing in it.
func emptyDir(dir string) error {
	if dir == "" {
		return errors.New("no folder for Codex to stand in")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	if names, err := f.Readdirnames(1); err != io.EOF {
		if err == nil {
			err = fmt.Errorf("the folder %s is Semper's own and must be empty, and holds %s", filepath.Base(dir), names[0])
		}
		return err
	}
	return nil
}

type running struct {
	in, out *os.File
	pid     int
	done    chan struct{}
	once    sync.Once
}

func (r *running) Read(b []byte) (int, error)  { return r.out.Read(b) }
func (r *running) Write(b []byte) (int, error) { return r.in.Write(b) }

// Close closes its stdin, on which an app-server ends by itself, and kills it
// and all it started when it does not do so at once.
func (r *running) Close() error {
	r.once.Do(func() {
		r.in.Close()
		t := time.NewTimer(stopWait)
		defer t.Stop()
		select {
		case <-r.done:
		case <-t.C:
			killGroup(r.pid)
			<-r.done
		}
		r.out.Close()
	})
	return nil
}
