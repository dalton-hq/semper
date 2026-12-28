package portholder

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The real system names this test as the holder of its own port.
func TestItNamesAProgramOfYours(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("only macOS and Linux say")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	h := Of(context.Background(), ln.Addr().(*net.TCPAddr).Port)
	if !h.Known || !h.Mine || h.Other() {
		t.Fatalf("holder = %+v, want this program", h)
	}
	if runtime.GOOS == "darwin" && (h.Pid != os.Getpid() || h.Program == "") {
		t.Errorf("holder = %+v, want pid %d with a name", h, os.Getpid())
	}
}

// macOS shows a person only their own programs: silence means somebody else.
func TestLsof(t *testing.T) {
	exit1 := func(stderr string) error {
		err := exec.Command("/bin/sh", "-c", "exit 1").Run()
		var e *exec.ExitError
		if !errors.As(err, &e) {
			t.Fatal(err)
		}
		e.Stderr = []byte(stderr)
		return e
	}
	me := fmt.Sprint(os.Getuid())
	for name, c := range map[string]struct {
		out  string
		err  error
		want Holder
	}{
		"mine":          {"p4242\ncnode\nu" + me + "\nf12\n", nil, Holder{Known: true, Mine: true, Program: "node", Pid: 4242}},
		"two of mine":   {"p4242\ncnode\nu" + me + "\nf12\np4243\ncruby\nu" + me + "\n", nil, Holder{Known: true, Mine: true, Program: "node", Pid: 4242}},
		"somebody else": {"", exit1(""), Holder{Known: true}},
		"it complained": {"", exit1("lsof: illegal option"), Holder{}},
		"no lsof":       {"", errors.New("no such file"), Holder{}},
		"nothing said":  {"", nil, Holder{}},
	} {
		var asked []string
		got := lsof(context.Background(), 7725, func(_ context.Context, args ...string) ([]byte, error) {
			asked = args
			return []byte(c.out), c.err
		})
		if got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
		if !strings.Contains(strings.Join(asked, " "), "-iTCP:7725 -sTCP:LISTEN") {
			t.Errorf("%s: asked %v", name, asked)
		}
	}
	other := lsof(context.Background(), 7725, func(context.Context, ...string) ([]byte, error) {
		return []byte("p99\ncnginx\nu4294967\n"), nil
	})
	if !other.Other() || other.Program != "nginx" {
		t.Errorf("another user's program, seen as root: %+v", other)
	}
}

// Linux names each socket's user.
func TestProc(t *testing.T) {
	const head = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
	row := func(addr, state string, uid int) string {
		return fmt.Sprintf("   0: %s 00000000:0000 %s 00000000:00000000 00:00000000 00000000 %5d        0 31337 1 0000000000000000 100 0 0 10 0\n", addr, state, uid)
	}
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(head+body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	empty := write("empty", "")
	const port, me = 7725, 1000 // 0x1E2D
	for name, c := range map[string]struct {
		four, six string
		want      Holder
	}{
		"mine":                     {row("0100007F:1E2D", "0A", me), "", Holder{Known: true, Mine: true}},
		"another user's":           {row("0100007F:1E2D", "0A", 4294967), "", Holder{Known: true}},
		"on every address":         {row("00000000:1E2D", "0A", 4294967), "", Holder{Known: true}},
		"on every address, IPv6":   {"", row("00000000000000000000000000000000:1E2D", "0A", 4294967), Holder{Known: true}},
		"on ::1":                   {"", row("00000000000000000000000001000000:1E2D", "0A", 4294967), Holder{Known: true}},
		"on 127.0.0.1 as IPv6":     {"", row("0000000000000000FFFF00000100007F:1E2D", "0A", 4294967), Holder{Known: true}},
		"a call, not a listener":   {row("0100007F:1E2D", "01", 4294967), "", Holder{}},
		"another port":             {row("0100007F:1E2E", "0A", 4294967), "", Holder{}},
		"on the network card only": {row("0A01A8C0:1E2D", "0A", 4294967), "", Holder{}},
	} {
		got := proc(port, me, write("tcp", c.four), write("tcp6", c.six), filepath.Join(dir, "missing"), empty)
		if got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}
