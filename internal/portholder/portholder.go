// Package portholder says who holds a port on this computer that Semper
// wants: the person themselves, or another user (DECISIONS 374). It only
// reads what the system shows everyone.
package portholder

import (
	"bufio"
	"context"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"os/user"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Holder is who listens on a port.
type Holder struct {
	// Known: the system said who. Everything else is empty without it.
	Known bool
	// Mine: a program of this user's.
	Mine bool
	// Program and Pid name the program, when the system says.
	Program string
	Pid     int
	// User is the other user's name, "" when the system does not say.
	User string
}

// Other reports whether somebody other than this user holds the port.
func (h Holder) Other() bool { return h.Known && !h.Mine }

// timeout is how long the system may take to say.
const timeout = 3 * time.Second

// Of is who listens on port on this computer now. Never an error: a system
// that does not say gives a Holder that is not Known.
func Of(ctx context.Context, port int) Holder {
	switch runtime.GOOS {
	case "darwin":
		return lsof(ctx, port, func(ctx context.Context, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, "/usr/sbin/lsof", args...).Output()
		})
	case "linux":
		return proc(port, os.Getuid(), "/proc/net/tcp", "/proc/net/tcp6")
	}
	return Holder{}
}

// lsof asks macOS. It shows a person only their own programs, and exits 1
// with no words when none of them holds the port: then somebody else does.
func lsof(ctx context.Context, port int, run func(context.Context, ...string) ([]byte, error)) Holder {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := run(ctx, "-nP", "-iTCP:"+strconv.Itoa(port), "-sTCP:LISTEN", "-Fpcu")
	h := Holder{Mine: true}
	for line := range strings.Lines(string(out)) {
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			continue
		}
		switch v := line[1:]; line[0] {
		case 'p':
			if h.Known {
				return h // the first program is enough
			}
			h.Pid, _ = strconv.Atoi(v)
			h.Known = h.Pid > 0
		case 'c':
			h.Program = v
		case 'u':
			if uid, err := strconv.Atoi(v); err == nil && uid != os.Getuid() {
				h.Mine, h.User = false, userName(v)
			}
		}
	}
	if h.Known {
		return h
	}
	var exit *exec.ExitError
	if err != nil && asExit(err, &exit) && exit.ExitCode() == 1 && len(exit.Stderr) == 0 && ctx.Err() == nil {
		return Holder{Known: true}
	}
	return Holder{}
}

func asExit(err error, to **exec.ExitError) bool {
	e, ok := err.(*exec.ExitError)
	if ok {
		*to = e
	}
	return ok
}

// proc reads Linux's own list of TCP sockets, which names each one's user.
func proc(port, me int, files ...string) Holder {
	for _, name := range files {
		f, err := os.Open(name)
		if err != nil {
			continue
		}
		uid, ok := listener(f, port)
		f.Close()
		if !ok {
			continue
		}
		if uid == me {
			return Holder{Known: true, Mine: true}
		}
		return Holder{Known: true, User: userName(strconv.Itoa(uid))}
	}
	return Holder{}
}

// listener finds who listens on port at an address a program on this
// computer reaches by 127.0.0.1 or localhost.
func listener(r io.Reader, port int) (uid int, ok bool) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 8 || f[3] != "0A" { // LISTEN
			continue
		}
		addr, p, found := strings.Cut(f[1], ":")
		n, err := strconv.ParseUint(p, 16, 16)
		if !found || err != nil || int(n) != port || !local(addr) {
			continue
		}
		if uid, err := strconv.Atoi(f[7]); err == nil {
			return uid, true
		}
	}
	return 0, false
}

// local reports whether an address in /proc/net/tcp or tcp6 is loopback or
// every address. Each 4 bytes are in the computer's own order; loopback is
// told from either.
func local(addr string) bool {
	b, err := hex.DecodeString(addr)
	if err != nil || (len(b) != 4 && len(b) != 16) {
		return false
	}
	if strings.Trim(addr, "0") == "" {
		return true // every address
	}
	last := b[len(b)-4:]
	if len(b) == 16 && strings.Trim(addr[:24], "0") == "" { // ::1
		return last[0] == 1 && last[3] == 0 || last[0] == 0 && last[3] == 1
	}
	if len(b) == 16 && !strings.Contains(strings.ToUpper(addr[:24]), "FFFF") {
		return false
	}
	return last[0] == 127 || last[3] == 127 // 127.0.0.0/8, also as ::ffff:127.x
}

func userName(uid string) string {
	if u, err := user.LookupId(uid); err == nil {
		return u.Username
	}
	return ""
}
