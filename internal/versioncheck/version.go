// Package versioncheck notices a newer Semper (DECISIONS 157). Shortly after
// the daemon starts, and then at most once a day, it asks GitHub for the
// newest published release of dalton-hq/semper and compares its tag with the
// running version. It records nothing in the store: what it learned lives in
// memory, and the switch that turns it off lives in config.toml. The request
// is one GET with no credential, no cookie and nothing about the person or
// their agents; a development build never makes it.
package versioncheck

import (
	"regexp"
	"strconv"
	"strings"
)

// Version is a semantic version (semver.org 2.0.0). Build metadata is dropped:
// it never orders versions.
type Version struct {
	Major, Minor, Patch uint64
	Pre                 []string // pre-release identifiers, "rc" and "1" for -rc.1
}

// String is the version without a leading v.
func (v Version) String() string {
	s := strconv.FormatUint(v.Major, 10) + "." + strconv.FormatUint(v.Minor, 10) + "." + strconv.FormatUint(v.Patch, 10)
	if len(v.Pre) > 0 {
		s += "-" + strings.Join(v.Pre, ".")
	}
	return s
}

// semver is semver.org's pattern, with an optional leading v.
var semver = regexp.MustCompile(`^v?(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)` +
	`(?:-((?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*)(?:\.(?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*))*))?` +
	`(?:\+([0-9a-zA-Z-]+(?:\.[0-9a-zA-Z-]+)*))?$`)

// Parse reads a version such as 0.1.0, v0.1.1 or 0.2.0-rc.1.
func Parse(s string) (Version, bool) {
	m := semver.FindStringSubmatch(s)
	if m == nil {
		return Version{}, false
	}
	var v Version
	var err error
	if v.Major, err = strconv.ParseUint(m[1], 10, 64); err != nil {
		return Version{}, false
	}
	if v.Minor, err = strconv.ParseUint(m[2], 10, 64); err != nil {
		return Version{}, false
	}
	if v.Patch, err = strconv.ParseUint(m[3], 10, 64); err != nil {
		return Version{}, false
	}
	if m[4] != "" {
		v.Pre = strings.Split(m[4], ".")
	}
	return v, true
}

// Compare returns -1, 0 or 1 as a is lower than, equal to or higher than b,
// in semver's precedence: a pre-release is lower than its release, and
// pre-release identifiers compare as numbers when both are digits.
func Compare(a, b Version) int {
	for _, d := range [][2]uint64{{a.Major, b.Major}, {a.Minor, b.Minor}, {a.Patch, b.Patch}} {
		if d[0] != d[1] {
			if d[0] < d[1] {
				return -1
			}
			return 1
		}
	}
	switch {
	case len(a.Pre) == 0 && len(b.Pre) == 0:
		return 0
	case len(a.Pre) == 0:
		return 1
	case len(b.Pre) == 0:
		return -1
	}
	for i := 0; i < len(a.Pre) && i < len(b.Pre); i++ {
		if c := compareIdent(a.Pre[i], b.Pre[i]); c != 0 {
			return c
		}
	}
	switch {
	case len(a.Pre) < len(b.Pre):
		return -1
	case len(a.Pre) > len(b.Pre):
		return 1
	}
	return 0
}

func compareIdent(a, b string) int {
	an, aerr := strconv.ParseUint(a, 10, 64)
	bn, berr := strconv.ParseUint(b, 10, 64)
	switch {
	case aerr == nil && berr == nil:
		switch {
		case an < bn:
			return -1
		case an > bn:
			return 1
		}
		return 0
	case aerr == nil: // numbers come before words
		return -1
	case berr == nil:
		return 1
	}
	return strings.Compare(a, b)
}

// described is what git describe adds to a version on a commit after a tag
// (0.1.0-3-g62e436d), and what tools/release/release.py names a build with
// uncommitted changes (-dirty).
var described = regexp.MustCompile(`(?:-\d+-g[0-9a-f]{4,})?(?:-dirty)$|-\d+-g[0-9a-f]{4,}$`)

// IsRelease reports whether running is a version a release names, so a newer
// one is worth saying. A development build is not: "dev", an empty version,
// anything before the first tag (0.0.0-...), a git describe version
// (0.1.0-3-g62e436d) and a build with uncommitted changes. Those never check.
func IsRelease(running string) bool {
	if described.MatchString(running) {
		return false
	}
	v, ok := Parse(running)
	if !ok {
		return false
	}
	return v.Major != 0 || v.Minor != 0 || v.Patch != 0
}

// Newer reports whether the release tagged tag is newer than running. Never
// for a development build, and never for a pre-release tag: Semper says only
// what a person can install from the releases page.
func Newer(running, tag string) bool {
	if !IsRelease(running) {
		return false
	}
	cur, _ := Parse(running)
	latest, ok := Parse(tag)
	if !ok || len(latest.Pre) > 0 {
		return false
	}
	return Compare(latest, cur) > 0
}

// Shown is the running version as Settings and doctor show it: without a
// leading v, and "dev" for a build that has none.
func Shown(running string) string {
	if running == "" {
		return "dev"
	}
	if _, ok := Parse(running); ok {
		return strings.TrimPrefix(running, "v")
	}
	return running
}
