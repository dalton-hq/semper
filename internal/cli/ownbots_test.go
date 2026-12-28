package cli

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestTheCommandKeepsItsPathAcrossUpdates(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no link there")
	}
	user := t.TempDir()
	home := filepath.Join(user, ".semper")
	quiet := slog.New(slog.DiscardHandler)
	at := func(p string) func() (string, error) { return func() (string, error) { return p, nil } }
	first, second := filepath.Join(user, "one", "semper"), filepath.Join(user, "two", "semper")

	o := ownBots(home, user, at(first), quiet)
	link := filepath.Join(home, "bin", "semper")
	if o.Command != link || o.Home != "" || o.UserHome != user {
		t.Fatalf("got %+v, want the link in the usual home", o)
	}
	for _, exe := range []string{second, second} { // an update, then a plain restart
		if o := ownBots(home, user, at(exe), quiet); o.Command != link {
			t.Fatalf("the command moved to %s", o.Command)
		}
		if to, err := os.Readlink(link); err != nil || to != second {
			t.Fatalf("the link goes to %q (%v), want the new one", to, err)
		}
	}
	// Started through the link itself, it must not point at itself.
	if o := ownBots(home, user, at(link), quiet); o.Command != link {
		t.Fatalf("got %s", o.Command)
	}
	if to, _ := os.Readlink(link); to != second {
		t.Fatalf("the link now goes to %q", to)
	}

	// Another home says so, for the command to find its Semper.
	other := filepath.Join(user, "lab")
	if o := ownBots(other, user, at(first), quiet); o.Home != other || o.Command != filepath.Join(other, "bin", "semper") {
		t.Fatalf("got %+v", o)
	}
}

func TestAFileInTheCommandsPlaceStays(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no link there")
	}
	home := t.TempDir()
	mine := filepath.Join(home, "bin", "semper")
	if err := os.MkdirAll(filepath.Dir(mine), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mine, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	o := ownBots(home, home, func() (string, error) { return "/opt/semper", nil }, slog.New(slog.DiscardHandler))
	if o.Command != "/opt/semper" {
		t.Fatalf("got %s, want the long path", o.Command)
	}
	if b, _ := os.ReadFile(mine); string(b) != "mine" {
		t.Fatal("somebody's file was replaced")
	}
	if o := ownBots(home, home, func() (string, error) { return "", errors.New("no") }, slog.New(slog.DiscardHandler)); o.Command != "" {
		t.Fatalf("got %s for a command nobody knows", o.Command)
	}
}
