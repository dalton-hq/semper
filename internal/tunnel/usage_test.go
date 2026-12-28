package tunnel

import (
	"strings"
	"testing"
)

// The declaration names what the code does: the three calls it counts, the
// command with --no-autoupdate, the pinned hash, that Cloudflare can read
// the traffic, and when Semper replaces a tunnel that lost its connection.
func TestUsageSaysWhatTheTunnelDoes(t *testing.T) {
	u := Usage("darwin", "arm64", 7725, "0.1.0")
	if err := u.Check(); err != nil {
		t.Fatal(err)
	}
	keys := u.Keys()
	for _, k := range []string{DownloadCall, MetricsCall, ReadyCall} {
		if !keys[k] {
			t.Errorf("%q is not declared", k)
		}
	}
	a, _ := AssetFor("darwin", "arm64")
	all := u.Connects
	for _, h := range u.Hosts {
		all += " " + h.Host + " " + h.What
	}
	for _, f := range u.Files {
		all += " " + f.Path + " " + f.What
	}
	for _, r := range u.Reads {
		all += " " + r.What + " " + r.When
	}
	all += " " + u.Note
	for _, want := range []string{
		"cloudflared tunnel --no-autoupdate --metrics 127.0.0.1:<a free port> --url http://127.0.0.1:0 --config ~/.semper/cloudflared.yml",
		"a private socket in the Semper home", "~/.semper/" + ConfigFile,
		a.SHA256, a.Name, Version, ReleaseHost, AssetHost, "can read everything", "own process group",
		"~/.semper/" + RecordFile, "~/.semper/bin/cloudflared", "~/.semper/" + LogFile,
		"Tunnel not found", "every 15 s while it runs", "15 min",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("the declaration does not say %q", want)
		}
	}
}

// On Windows the tunnel leads to the port, and the declaration says so.
func TestUsageOnWindowsNamesThePort(t *testing.T) {
	u := Usage("windows", "amd64", 7725, "0.1.0")
	if !strings.Contains(u.Connects, "--url http://127.0.0.1:7725 ") || strings.Contains(u.Connects, "private socket") {
		t.Errorf("on Windows: %s", u.Connects)
	}
}
