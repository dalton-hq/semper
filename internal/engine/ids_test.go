package engine

import (
	"regexp"
	"testing"
)

func TestIDIsDeterministicAndShaped(t *testing.T) {
	a := ID("run", "testbot", "b1", "t1u")
	if a != ID("run", "testbot", "b1", "t1u") {
		t.Fatal("the same parts gave different ids")
	}
	if !regexp.MustCompile(`^run_[a-z2-7]{20}$`).MatchString(a) {
		t.Errorf("id %q, want run_ and 20 lower-case base32 characters", a)
	}
	// Known answer: base32 of sha256("testbot\x00b1\x00t1u"), computed by hand with Python:
	// base64.b32encode(hashlib.sha256(b"testbot\x00b1\x00t1u").digest()).decode().lower()[:20]
	if a != "run_"+knownRunID {
		t.Errorf("id = %q, want run_%s", a, knownRunID)
	}
}

func TestIDPartsAreSeparated(t *testing.T) {
	if ID("run", "ab", "c") == ID("run", "a", "bc") {
		t.Error("parts must be joined with a separator, so ab+c differs from a+bc")
	}
	if ID("run", "x") == ID("int", "x") {
		t.Error("the kind must be part of the id")
	}
}

const knownRunID = "ucxlre5rbicl4nk5rvr7"
