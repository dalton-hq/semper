package versioncheck

import "testing"

func TestParse(t *testing.T) {
	tests := []struct {
		in   string
		ok   bool
		want string
	}{
		{"0.1.0", true, "0.1.0"},
		{"v0.1.0", true, "0.1.0"},
		{"1.22.333", true, "1.22.333"},
		{"0.2.0-rc.1", true, "0.2.0-rc.1"},
		{"v1.0.0-alpha.beta.1", true, "1.0.0-alpha.beta.1"},
		{"1.0.0+build.5", true, "1.0.0"},
		{"1.0.0-rc.1+build.5", true, "1.0.0-rc.1"},
		{"", false, ""},
		{"dev", false, ""},
		{"v", false, ""},
		{"1.0", false, ""},
		{"1.0.0.0", false, ""},
		{"01.0.0", false, ""},
		{"1.0.0-", false, ""},
		{"1.0.0-rc..1", false, ""},
		{"1.0.0-01", false, ""},
		{"-1.0.0", false, ""},
		{" 1.0.0", false, ""},
		{"1.0.0-rc_1", false, ""},
		{"99999999999999999999.0.0", false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			v, ok := Parse(tt.in)
			if ok != tt.ok {
				t.Fatalf("Parse(%q) ok = %v, want %v", tt.in, ok, tt.ok)
			}
			if ok && v.String() != tt.want {
				t.Errorf("Parse(%q) = %q, want %q", tt.in, v.String(), tt.want)
			}
		})
	}
}

func TestCompare(t *testing.T) {
	// Each is lower than the next, as semver 2.0.0 section 11 orders them.
	order := []string{
		"0.0.9",
		"0.1.0-alpha",
		"0.1.0-alpha.1",
		"0.1.0-alpha.beta",
		"0.1.0-beta",
		"0.1.0-beta.2",
		"0.1.0-beta.11",
		"0.1.0-rc.1",
		"0.1.0",
		"0.1.1",
		"0.1.10",
		"0.2.0",
		"1.0.0",
	}
	for i := range order {
		for j := range order {
			a, _ := Parse(order[i])
			b, _ := Parse(order[j])
			want := 0
			switch {
			case i < j:
				want = -1
			case i > j:
				want = 1
			}
			if got := Compare(a, b); got != want {
				t.Errorf("Compare(%s, %s) = %d, want %d", order[i], order[j], got, want)
			}
		}
	}
	a, _ := Parse("1.0.0+one")
	b, _ := Parse("1.0.0+two")
	if Compare(a, b) != 0 {
		t.Error("build metadata must not order versions")
	}
}

func TestIsRelease(t *testing.T) {
	tests := []struct {
		running string
		want    bool
	}{
		{"0.1.0", true},
		{"v0.1.0", true}, // make build on a tagged commit
		{"0.2.0-rc.1", true},
		{"1.4.2", true},
		{"", false},
		{"dev", false},
		{"0.0.0", false},
		{"0.0.0-412-g62e436d", false},             // before the first tag
		{"0.0.0-412-g62e436d-dirty", false},       // and with changes
		{"0.1.0-3-g62e436d", false},               // three commits after a tag
		{"0.1.0-3-g62e436d-dirty", false},         //
		{"0.2.0-rc.1-3-g62e436d", false},          // after a pre-release tag
		{"v0.1.0-3-g62e436d", false},              //
		{"0.1.0-dirty", false},                    // a tag with changes
		{"not a version", false},                  //
		{"0.1.0 (abc1234, release build)", false}, // the whole version line is not a version
	}
	for _, tt := range tests {
		if got := IsRelease(tt.running); got != tt.want {
			t.Errorf("IsRelease(%q) = %v, want %v", tt.running, got, tt.want)
		}
	}
}

func TestNewer(t *testing.T) {
	tests := []struct {
		name, running, tag string
		want               bool
	}{
		{"a patch is out", "0.1.0", "v0.1.1", true},
		{"a minor is out", "0.1.3", "v0.2.0", true},
		{"the same", "0.1.1", "v0.1.1", false},
		{"older on GitHub", "0.2.0", "v0.1.9", false},
		{"no v on the tag", "0.1.0", "0.1.1", true},
		{"a release after the running rc", "0.2.0-rc.1", "v0.2.0", true},
		{"an older release than the running rc", "0.2.0-rc.1", "v0.1.9", false},
		{"never a pre-release tag", "0.1.0", "v0.2.0-rc.1", false},
		{"never for a dev build", "dev", "v0.1.1", false},
		{"never for a git describe build", "0.1.0-3-g62e436d", "v0.1.1", false},
		{"never before the first tag", "0.0.0-412-g62e436d", "v0.1.0", false},
		{"a tag that is not a version", "0.1.0", "latest", false},
		{"an empty tag", "0.1.0", "", false},
		{"ten is more than nine", "0.1.9", "v0.1.10", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Newer(tt.running, tt.tag); got != tt.want {
				t.Errorf("Newer(%q, %q) = %v, want %v", tt.running, tt.tag, got, tt.want)
			}
		})
	}
}

func TestShown(t *testing.T) {
	tests := map[string]string{
		"":                   "dev",
		"v0.1.0":             "0.1.0",
		"0.1.0":              "0.1.0",
		"0.0.0-412-g62e436d": "0.0.0-412-g62e436d",
		"dev":                "dev",
	}
	for in, want := range tests {
		if got := Shown(in); got != want {
			t.Errorf("Shown(%q) = %q, want %q", in, got, want)
		}
	}
}
