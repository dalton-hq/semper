package tunnel

import (
	"errors"
	"io/fs"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

type fakeInfo struct {
	mode fs.FileMode
}

func (f fakeInfo) Name() string       { return "cloudflared" }
func (f fakeInfo) Size() int64        { return 1 }
func (f fakeInfo) Mode() fs.FileMode  { return f.mode }
func (f fakeInfo) ModTime() time.Time { return time.Time{} }
func (f fakeInfo) IsDir() bool        { return f.mode.IsDir() }
func (f fakeInfo) Sys() any           { return nil }

// Semper looks on PATH first, then where Homebrew puts it, then in its own
// bin folder, and takes only a file it can run.
func TestFindLooksOnPathThenTheUsualFolders(t *testing.T) {
	home := filepath.Join("/", "Users", "me", ".semper")
	own := filepath.Join(home, "bin", "cloudflared")
	for _, tc := range []struct {
		name  string
		goos  string
		path  string // what PATH gives, "" for nothing
		files map[string]fs.FileMode
		want  string
	}{
		{"on PATH", "darwin", "/usr/bin/cloudflared", map[string]fs.FileMode{"/opt/homebrew/bin/cloudflared": 0o755}, "/usr/bin/cloudflared"},
		{"Homebrew on Apple silicon", "darwin", "", map[string]fs.FileMode{"/opt/homebrew/bin/cloudflared": 0o755, own: 0o755}, "/opt/homebrew/bin/cloudflared"},
		{"Homebrew on Intel", "darwin", "", map[string]fs.FileMode{"/usr/local/bin/cloudflared": 0o755, own: 0o755}, "/usr/local/bin/cloudflared"},
		{"the one Semper downloaded", "darwin", "", map[string]fs.FileMode{own: 0o755}, own},
		{"a file it cannot run", "darwin", "", map[string]fs.FileMode{"/opt/homebrew/bin/cloudflared": 0o644, own: 0o755}, own},
		{"a folder of that name", "linux", "", map[string]fs.FileMode{"/usr/local/bin/cloudflared": fs.ModeDir | 0o755}, ""},
		{"nowhere", "darwin", "", nil, ""},
		{"Windows: PATH, then Semper's own", "windows", "", map[string]fs.FileMode{
			"/opt/homebrew/bin/cloudflared.exe": 0o644, filepath.Join(home, "bin", "cloudflared.exe"): 0o644}, filepath.Join(home, "bin", "cloudflared.exe")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var asked string
			got := Find(Look{GOOS: tc.goos, Home: home,
				LookPath: func(name string) (string, error) {
					asked = name
					if tc.path == "" {
						return "", exec.ErrNotFound
					}
					return tc.path, nil
				},
				Stat: func(p string) (fs.FileInfo, error) {
					if m, ok := tc.files[p]; ok {
						return fakeInfo{mode: m}, nil
					}
					return nil, fs.ErrNotExist
				}})
			if got != tc.want {
				t.Errorf("Find = %q, want %q", got, tc.want)
			}
			if asked != BinName(tc.goos) {
				t.Errorf("PATH was asked for %q", asked)
			}
		})
	}
}

// A relative answer from PATH (a "." in it) is never run.
func TestFindRefusesARelativePath(t *testing.T) {
	for _, err := range []error{exec.ErrDot, nil} {
		got := Find(Look{GOOS: "linux", Home: "/h",
			LookPath: func(string) (string, error) { return "cloudflared", err },
			Stat:     func(string) (fs.FileInfo, error) { return nil, errors.New("none") }})
		if got != "" {
			t.Errorf("Find with %v = %q, want nothing", err, got)
		}
	}
}
