package config

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

// Names for the tests: "new" is the product now, "old" and "older" came before.
var (
	newNames   = Names{Product: "New", Home: ".new", DB: "new.db", Socket: "new.sock"}
	oldNames   = Names{Product: "Old", Home: ".old", DB: "old.db", Socket: "old.sock"}
	olderNames = Names{Product: "Older", Home: ".older", DB: "older.db", Socket: "older.sock"}
	formers    = []Names{oldNames, olderNames}
)

func nobody(string) bool { return false }

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func gone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s is still there (%v)", path, err)
	}
}

func TestTheFormerHomeMovesWithItsDatabase(t *testing.T) {
	user := t.TempDir()
	old := filepath.Join(user, ".old")
	write(t, filepath.Join(old, "config.toml"), "cfg")
	write(t, filepath.Join(old, "old.db"), "db")
	write(t, filepath.Join(old, "old.db-wal"), "wal")
	write(t, filepath.Join(old, "old.db-shm"), "shm")

	moved, err := moveFormer("", user, newNames, formers, nobody)
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(user, ".new")
	want := []Moved{{old, home}, {filepath.Join(home, "old.db"), filepath.Join(home, "new.db")}}
	if !reflect.DeepEqual(moved, want) {
		t.Errorf("moved = %v, want %v", moved, want)
	}
	for name, body := range map[string]string{"config.toml": "cfg", "new.db": "db", "new.db-wal": "wal", "new.db-shm": "shm"} {
		if got := read(t, filepath.Join(home, name)); got != body {
			t.Errorf("%s = %q, want %q", name, got, body)
		}
	}
	gone(t, old)
	gone(t, filepath.Join(home, "old.db-wal"))

	again, err := moveFormer("", user, newNames, formers, nobody)
	if err != nil || len(again) != 0 {
		t.Errorf("second run moved %v (%v), want nothing", again, err)
	}
}

func TestTheNewestFormerHomeWins(t *testing.T) {
	user := t.TempDir()
	write(t, filepath.Join(user, ".old", "old.db"), "newer")
	write(t, filepath.Join(user, ".older", "older.db"), "older")
	if _, err := moveFormer("", user, newNames, formers, nobody); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(user, ".new", "new.db")); got != "newer" {
		t.Errorf("new.db = %q, want the newer home's", got)
	}
	if got := read(t, filepath.Join(user, ".older", "older.db")); got != "older" {
		t.Errorf("the older home changed: %q", got)
	}
}

func TestAHomeFromTwoNamesAgoMovesToo(t *testing.T) {
	user := t.TempDir()
	write(t, filepath.Join(user, ".older", "older.db"), "db")
	moved, err := moveFormer("", user, newNames, formers, nobody)
	if err != nil || len(moved) != 2 {
		t.Fatalf("moved = %v, %v; want the home and the database", moved, err)
	}
	if got := read(t, filepath.Join(user, ".new", "new.db")); got != "db" {
		t.Errorf("new.db = %q", got)
	}
}

func TestNothingMovesOverTheNewNames(t *testing.T) {
	user := t.TempDir()
	write(t, filepath.Join(user, ".old", "old.db"), "old")
	write(t, filepath.Join(user, ".new", "new.db"), "new")
	write(t, filepath.Join(user, ".new", "old.db"), "old inside")
	moved, err := moveFormer("", user, newNames, formers, nobody)
	if err != nil || len(moved) != 0 {
		t.Fatalf("moved = %v, %v; want nothing", moved, err)
	}
	if got := read(t, filepath.Join(user, ".new", "new.db")); got != "new" {
		t.Errorf("new.db = %q, want it untouched", got)
	}
	if got := read(t, filepath.Join(user, ".old", "old.db")); got != "old" {
		t.Errorf("the old home changed: %q", got)
	}
}

func TestAStrayFileWithTheNewNameStopsTheDatabaseMove(t *testing.T) {
	home := filepath.Join(t.TempDir(), ".new")
	write(t, filepath.Join(home, "old.db"), "db")
	write(t, filepath.Join(home, "new.db-wal"), "stray")
	moved, err := moveFormer(home, "", newNames, formers, nobody)
	if err != nil || len(moved) != 0 {
		t.Fatalf("moved = %v, %v; want nothing", moved, err)
	}
	if got := read(t, filepath.Join(home, "old.db")); got != "db" {
		t.Errorf("old.db = %q", got)
	}
}

func TestASetHomeStaysButItsDatabaseMoves(t *testing.T) {
	user := t.TempDir()
	set := filepath.Join(user, "elsewhere")
	write(t, filepath.Join(user, ".old", "old.db"), "default home")
	write(t, filepath.Join(set, "old.db"), "set home")
	moved, err := moveFormer(set, user, newNames, formers, nobody)
	if err != nil {
		t.Fatal(err)
	}
	if want := []Moved{{filepath.Join(set, "old.db"), filepath.Join(set, "new.db")}}; !reflect.DeepEqual(moved, want) {
		t.Errorf("moved = %v, want %v", moved, want)
	}
	if got := read(t, filepath.Join(user, ".old", "old.db")); got != "default home" {
		t.Errorf("the default home changed: %q", got)
	}
}

func TestNothingMovesWhileAFormerDaemonRuns(t *testing.T) {
	user := t.TempDir()
	write(t, filepath.Join(user, ".old", "old.db"), "db")
	running := func(socket string) bool { return socket == filepath.Join(user, ".old", "old.sock") }
	moved, err := moveFormer("", user, newNames, formers, running)
	if !errors.Is(err, ErrFormerRunning) || len(moved) != 0 {
		t.Fatalf("moved = %v, %v; want ErrFormerRunning and nothing moved", moved, err)
	}
	var fr *FormerRunning
	if !errors.As(err, &fr) || fr.Product != "Old" || fr.Home != filepath.Join(user, ".old") {
		t.Errorf("err = %#v, want the old product and its home", err)
	}
	gone(t, filepath.Join(user, ".new"))

	// The same in a set home: the database stays while the old daemon has it open.
	set := filepath.Join(user, "elsewhere")
	write(t, filepath.Join(set, "old.db"), "db")
	inSet := func(socket string) bool { return socket == filepath.Join(set, "old.sock") }
	if moved, err := moveFormer(set, user, newNames, formers, inSet); !errors.Is(err, ErrFormerRunning) || len(moved) != 0 {
		t.Fatalf("set home: moved = %v, %v; want ErrFormerRunning", moved, err)
	}
	gone(t, filepath.Join(set, "new.db"))
}

func TestAFormerNameEqualToTheCurrentOneIsSkipped(t *testing.T) {
	// Before the sweep that retires a name, it is both current and former.
	user := t.TempDir()
	write(t, filepath.Join(user, ".new", "new.db"), "db")
	moved, err := moveFormer("", user, newNames, []Names{newNames, oldNames}, func(string) bool { return true })
	if err != nil || len(moved) != 0 {
		t.Fatalf("moved = %v, %v; want nothing", moved, err)
	}
}

func TestSocketAnswers(t *testing.T) {
	dir, err := os.MkdirTemp("", "s") // short: a Unix socket path has a length limit
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "d.sock")
	if SocketAnswers(path) {
		t.Error("no socket, but it answers")
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	if !SocketAnswers(path) {
		t.Error("a listening socket does not answer")
	}
	ln.Close()
	write(t, filepath.Join(dir, "stale.sock"), "")
	if SocketAnswers(filepath.Join(dir, "stale.sock")) {
		t.Error("a stale socket file answers")
	}
}

func TestTheShippedFormerNames(t *testing.T) {
	// The homes, databases and sockets Semper had under its former names.
	var homes []string
	for _, f := range Former {
		homes = append(homes, f.Home)
	}
	for _, want := range []string{".orus", ".oru"} { // rename:keep
		if !slices.Contains(homes, want) {
			t.Errorf("Former has no %s: %v", want, homes)
		}
	}
	if !slices.Contains(FormerEnvPrefixes, "ORUS_") { // rename:keep
		t.Errorf("FormerEnvPrefixes = %v", FormerEnvPrefixes)
	}
	if !slices.Contains(FormerKeychainServices, "orus") { // rename:keep
		t.Errorf("FormerKeychainServices = %v", FormerKeychainServices)
	}
}

func TestAFormerEnvVariableIsReadWhenTheNewOneIsNotSet(t *testing.T) {
	env := map[string]string{"OLD_HOME": "/data/x", "OLD_ALLOW_SEND": "1", "NEW_ALLOW_SEND": "0", "OLDER_PORT": "1", "PATH": "/bin"}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	set := func(k, v string) error { env[k] = v; return nil }
	environ := []string{"OLD_HOME=/data/x", "OLD_ALLOW_SEND=1", "NEW_ALLOW_SEND=0", "OLDER_PORT=1", "PATH=/bin"}

	adopted, err := adoptEnv(environ, lookup, set, "NEW_", []string{"OLD_"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []Adopted{{Old: "OLD_HOME", New: "NEW_HOME"}}; !reflect.DeepEqual(adopted, want) {
		t.Errorf("adopted = %v, want %v", adopted, want)
	}
	if env["NEW_HOME"] != "/data/x" {
		t.Errorf("NEW_HOME = %q", env["NEW_HOME"])
	}
	if env["NEW_ALLOW_SEND"] != "0" {
		t.Errorf("NEW_ALLOW_SEND = %q: the new name must win", env["NEW_ALLOW_SEND"])
	}
	if _, ok := env["NEW_PORT"]; ok {
		t.Error("OLDER_PORT was read, but OLDER_ is not a former prefix")
	}
}

func TestAnEmptyNewEnvVariableStillWins(t *testing.T) {
	env := map[string]string{"OLD_DEV_SEND_BOTS": "a,b", "NEW_DEV_SEND_BOTS": ""}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	set := func(k, v string) error { env[k] = v; return nil }
	adopted, err := adoptEnv([]string{"OLD_DEV_SEND_BOTS=a,b", "NEW_DEV_SEND_BOTS="}, lookup, set, "NEW_", []string{"OLD_"})
	if err != nil || len(adopted) != 0 || env["NEW_DEV_SEND_BOTS"] != "" {
		t.Errorf("adopted = %v, %v, NEW_DEV_SEND_BOTS = %q; want nothing adopted", adopted, err, env["NEW_DEV_SEND_BOTS"])
	}
}
