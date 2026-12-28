package appbundle

import (
	"os"
	"path/filepath"
	"testing"
)

func bundle(t *testing.T, plist string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "Some.app")
	if err := os.MkdirAll(filepath.Join(dir, "Contents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Contents", "Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestVersion(t *testing.T) {
	good := bundle(t, "<dict>\n<key>CFBundleShortVersionString</key>\n\t<string>1.2.3-beta</string>\n</dict>")
	none := bundle(t, "<dict><key>CFBundleVersion</key><string>42</string></dict>")
	for _, tt := range []struct {
		name    string
		bundles []string
		want    string
	}{
		{"the first readable bundle", []string{filepath.Join(t.TempDir(), "Missing.app"), none, good}, "1.2.3"},
		{"no bundle", nil, ""},
		{"no short version", []string{none}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := Version(tt.bundles...); got != tt.want {
				t.Errorf("Version = %q, want %q", got, tt.want)
			}
		})
	}
	for in, want := range map[string]string{"v1.10.0": "1.10.0", "1.1.3830": "1.1.3830", "nightly": "", "1.2": ""} {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}
