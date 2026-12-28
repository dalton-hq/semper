package tunnel

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Door is where the tunnel leads on this computer.
type Door struct {
	// Port is the door's port on 127.0.0.1.
	Port int
	// Socket is the door's private Unix socket, "" for none. With one, the
	// tunnel leads there and nowhere else: a port is anyone's to take once
	// Semper is closed, a socket in the person's own folder is not
	// (DECISIONS 374).
	Socket string
}

// SocketFile is the door's private socket, in the Semper home.
const SocketFile = "door.sock"

// DoorFor is the door the tunnel leads to on goos: the private socket in the
// Semper home, or on Windows, where neither side of it was tried, the port.
func DoorFor(goos, home string, port int) Door {
	d := Door{Port: port}
	if goos != "windows" {
		d.Socket = filepath.Join(home, SocketFile)
	}
	return d
}

// target is the door as cloudflared's configuration names it.
func (d Door) target() string {
	if d.Socket != "" {
		return "unix:" + d.Socket
	}
	return "http://127.0.0.1:" + strconv.Itoa(d.Port)
}

// url is --url, which only asks cloudflared for a quick tunnel: the
// configuration says where it leads. With a socket it names port 0, which
// nothing can listen on, so a cloudflared that did not read the
// configuration would reach no one rather than someone else.
func (d Door) url() string {
	if d.Socket != "" {
		return "http://127.0.0.1:0"
	}
	return d.target()
}

// ConfigFile is cloudflared's configuration for Semper's tunnel, in the
// Semper home: one rule, every call to the door. Naming it also keeps the
// person's own ~/.cloudflared/config.yml out of Semper's tunnel. Never a
// secret.
const ConfigFile = "cloudflared.yml"

// config is ConfigFile's content. A JSON string is a YAML string too, so any
// path is quoted right.
func (d Door) config() ([]byte, error) {
	target, err := json.Marshal(d.target())
	if err != nil {
		return nil, err
	}
	return []byte("# Written by Semper for its own tunnel, each time it starts one.\ningress:\n  - service: " + string(target) + "\n"), nil
}

// writeConfig writes ConfigFile whole, 0600.
func writeConfig(home string, d Door) (string, error) {
	b, err := d.config()
	if err != nil {
		return "", err
	}
	path := filepath.Join(home, ConfigFile)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("replace cloudflared's configuration: %w", err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return "", fmt.Errorf("write cloudflared's configuration: %w", err)
	}
	return path, nil
}

// Args are cloudflared's arguments for a quick tunnel to the door, with its
// metrics on 127.0.0.1:metrics and its configuration at config.
func Args(metrics int, d Door, config string) []string {
	return []string{"tunnel", "--no-autoupdate", "--metrics", "127.0.0.1:" + strconv.Itoa(metrics), "--url", d.url(), "--config", config}
}

// Command is the command Semper runs, for Settings, Usage. home is the
// Semper home as the page shows it.
func Command(d Door, home string) string {
	return "cloudflared " + strings.Replace(strings.Join(Args(0, d, home+"/"+ConfigFile), " "), "127.0.0.1:0 ", "127.0.0.1:<a free port> ", 1)
}
