// Package appbundle reads an installed app's version from its bundle on
// macOS: CFBundleShortVersionString in Contents/Info.plist. It reads that one
// small file and nothing else, and never anything with a secret in it. Tools
// use it to say which version of an app Semper reads (DECISIONS 149).
package appbundle

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
)

var (
	plistShort = regexp.MustCompile(`<key>CFBundleShortVersionString</key>\s*<string>([^<]+)</string>`)
	semver     = regexp.MustCompile(`^v?(\d+\.\d+\.\d+)`)
)

// Version returns the first bundle's version as MAJOR.MINOR.PATCH, or "" when
// no bundle has one Semper can read.
func Version(bundles ...string) string {
	for _, b := range bundles {
		if v := FromPlist(readSmall(filepath.Join(b, "Contents", "Info.plist"))); v != "" {
			return v
		}
	}
	return ""
}

// FromPlist reads CFBundleShortVersionString from an Info.plist's XML.
func FromPlist(plist []byte) string {
	if m := plistShort.FindSubmatch(plist); m != nil {
		return Normalize(string(m[1]))
	}
	return ""
}

// Normalize keeps MAJOR.MINOR.PATCH from a version string, or "".
func Normalize(v string) string {
	if m := semver.FindStringSubmatch(v); m != nil {
		return m[1]
	}
	return ""
}

// readSmall reads a file up to 1 MiB, or returns nil.
func readSmall(path string) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, 1<<20))
	return b
}
