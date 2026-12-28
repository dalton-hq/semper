package kept

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const t0 = int64(1_766_890_800_000)

func report(n int, status string) Report {
	at := t0 + int64(n)*60_000
	return Report{V: Version, ID: fmt.Sprintf("run%05d", n), Run: fmt.Sprintf("run%05d", n), Bot: "backup", Job: "nightly", StartedMS: at - 5000, AtMS: at, Status: status, Summary: "said " + status}
}

func write(t *testing.T, dir string, rs ...Report) {
	t.Helper()
	for _, r := range rs {
		if err := Write(dir, r); err != nil {
			t.Fatal(err)
		}
	}
}

// unsynced leaves out the wait for the disk, for a test that writes hundreds.
func unsynced(t *testing.T) {
	putFile = func(f *os.File, b []byte) error { _, err := f.Write(b); return err }
	t.Cleanup(func() { putFile = put })
}

func list(t *testing.T, dir string) []Entry {
	t.Helper()
	es, _, err := List(dir)
	if err != nil {
		t.Fatal(err)
	}
	return es
}

func TestAReportIsKeptAndReadBack(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "home", Dir)
	if es, foreign, err := List(dir); err != nil || len(es)+len(foreign) != 0 {
		t.Fatalf("no folder yet: %v, %v, %v", es, foreign, err)
	}
	later, sooner := report(2, "done"), report(1, "failed")
	later.Links = []string{"https://example.com/a"}
	write(t, dir, later, sooner)
	es := list(t, dir)
	if len(es) != 2 || es[0].Class != Failed || es[1].Class != OK {
		t.Fatalf("entries = %+v, want the one that ended first first", es)
	}
	got, err := Read(dir, es[1])
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(later)
	if string(a) != string(b) {
		t.Errorf("read %s, want %s", a, b)
	}
	if runtime.GOOS != "windows" {
		for path, want := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, es[0].Name): 0o600} {
			if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != want {
				t.Errorf("%s has mode %v, want %v", path, fi.Mode().Perm(), want)
			}
		}
	}
	// The same report again is the same file.
	write(t, dir, sooner)
	if es := list(t, dir); len(es) != 2 {
		t.Errorf("a report twice made %d files", len(es))
	}
	if err := Remove(dir, es[0]); err != nil {
		t.Fatal(err)
	}
	if err := Remove(dir, es[0]); err != nil {
		t.Errorf("removing it twice: %v", err)
	}
}

// A folder that somebody opened to others is closed again.
func TestTheFolderIsForItsUserOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a mode says little there: the folder is in the user's own")
	}
	dir := filepath.Join(t.TempDir(), Dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, dir, report(1, "done"))
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
}

func TestWhatCannotBeKeptSaysWhyAndLeavesNothing(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder that refuses its user")
	}
	home := t.TempDir()
	if err := os.Chmod(home, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(home, 0o700)
	if err := Write(filepath.Join(home, Dir), report(1, "done")); err == nil {
		t.Error("a read-only home took it")
	}
	// A full disk: the write fails, and no half file stays.
	dir := filepath.Join(t.TempDir(), Dir)
	write(t, dir, report(1, "done"))
	full := errors.New("no space left on device")
	putFile = func(*os.File, []byte) error { return full }
	defer func() { putFile = put }()
	if err := Write(dir, report(2, "failed")); !errors.Is(err, full) {
		t.Errorf("a full disk: %v", err)
	}
	all, _ := os.ReadDir(dir)
	if len(all) != 1 {
		t.Errorf("left behind: %v", all)
	}
}

func TestAJobKeepsItsNewest(t *testing.T) {
	unsynced(t)
	dir := filepath.Join(t.TempDir(), Dir)
	other := report(0, "done")
	other.Bot, other.ID, other.Run = "sync", "other000", "other000"
	write(t, dir, other)
	for i := range MaxPerJob + 7 { // two failures early on
		status := "done"
		if i == 1 || i == 3 {
			status = "failed"
		}
		write(t, dir, report(i, status))
	}
	es := list(t, dir)
	if len(es) != MaxPerJob+1 {
		t.Fatalf("%d are kept", len(es))
	}
	failed := 0
	for _, e := range es {
		if e.Class == Failed {
			failed++
		}
	}
	if failed != 2 || !slices.ContainsFunc(es, func(e Entry) bool { return e.Job == JobKey("sync", "nightly") }) {
		t.Errorf("a failure or another job's run went before the ones that went well: %d failed", failed)
	}
	key := JobKey("backup", "nightly")
	if g := GoneOf(dir, key); g != (Gone{OK: 7}) {
		t.Errorf("gone = %+v, want 7 that went well", g)
	}
	if g := GoneOf(dir, JobKey("sync", "nightly")); g != (Gone{}) {
		t.Errorf("another job's gone = %+v", g)
	}
	ForgetGone(dir, key)
	if g := GoneOf(dir, key); g != (Gone{}) {
		t.Errorf("gone after it was said = %+v", g)
	}
}

func TestOnlyFailuresLeftTheOldestGoes(t *testing.T) {
	unsynced(t)
	dir := filepath.Join(t.TempDir(), Dir)
	for i := range MaxPerJob + 2 {
		write(t, dir, report(i, "failed"))
	}
	es := list(t, dir)
	if len(es) != MaxPerJob || es[0].AtMS != report(2, "").AtMS || GoneOf(dir, es[0].Job) != (Gone{Failed: 2}) {
		t.Errorf("%d kept, the first of %d, gone %+v", len(es), es[0].AtMS, GoneOf(dir, es[0].Job))
	}
}

// Over all jobs the oldest that went well goes first, and a job's last word
// is the last thing to go.
func TestTheWholeFolderHasALimit(t *testing.T) {
	e := func(job string, at int64, c Class, size int64) Entry {
		return Entry{Name: fmt.Sprintf("%s-%d", job, at), Job: job, AtMS: at, Class: c, Size: size}
	}
	names := func(es []Entry) string {
		var out []string
		for _, e := range es {
			out = append(out, e.Name)
		}
		return strings.Join(out, " ")
	}
	big := int64(MaxBytes / 4)
	for _, c := range []struct {
		why  string
		have []Entry
		add  Entry
		want string
	}{
		{"room for all", []Entry{e("a", 1, OK, 10)}, e("a", 2, OK, 10), ""},
		{"too large: the oldest that went well", []Entry{e("a", 1, Failed, big), e("a", 2, OK, big), e("a", 3, OK, big), e("b", 4, OK, big)}, e("c", 5, Failed, 10), "a-2"},
		{"where a run is only on its way, that goes first", []Entry{e("a", 1, OK, big), e("a", 2, Part, big), e("a", 3, Failed, big), e("b", 4, OK, big)}, e("c", 5, OK, 10), "a-2"},
		{"no success to spare: the oldest failure that is not a last word", []Entry{e("a", 1, OK, big), e("b", 2, Failed, big), e("b", 3, Failed, 2*big)}, e("c", 4, OK, 10), "b-2"},
		{"only last words: the oldest that went well", []Entry{e("a", 1, Failed, big), e("b", 2, OK, big), e("d", 3, OK, 2*big)}, e("c", 4, OK, 10), "b-2"},
	} {
		if got := names(tooMany(c.have, c.add)); got != c.want {
			t.Errorf("%s: %q goes, want %q", c.why, got, c.want)
		}
	}
	many := make([]Entry, 0, MaxFiles)
	for i := range MaxFiles {
		many = append(many, e(fmt.Sprintf("job%d", i%50), int64(i), OK, 10))
	}
	if got := names(tooMany(many, e("new", MaxFiles, Failed, 10))); got != "job0-0" {
		t.Errorf("too many: %q goes", got)
	}
}

// Ten programs that end at the same moment neither lose a report nor count
// one twice.
func TestManyAtOnce(t *testing.T) {
	unsynced(t)
	dir := filepath.Join(t.TempDir(), Dir)
	for i := range MaxPerJob {
		write(t, dir, report(i, "done"))
	}
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := Write(dir, report(MaxPerJob+i, "done")); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	es := list(t, dir)
	g := GoneOf(dir, JobKey("backup", "nightly"))
	if len(es)+g.OK != MaxPerJob+10 || len(es) > MaxPerJob+10 || len(es) < MaxPerJob-10 {
		t.Errorf("%d kept and %d gone, of %d", len(es), g.OK, MaxPerJob+10)
	}
}

func TestWhatIsNoReportIsSetAside(t *testing.T) {
	dir := filepath.Join(t.TempDir(), Dir)
	write(t, dir, report(1, "done"), report(2, "done"), report(3, "done"))
	es := list(t, dir)
	put := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(es[0].Name, `{"v":1,"id":`)                         // cut short
	put(es[1].Name, `{"v":99,"id":"run00002"}`)             // from a newer Semper
	put("notes.txt", "mine")                                // somebody else's
	put(".DS_Store", "the system's")                        // not worth a word
	put(".new-123", "a program was killed while it wrote ") // young: perhaps at work
	put(".new-456", "and one long ago")
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(filepath.Join(dir, ".new-456"), old, old); err != nil {
		t.Fatal(err)
	}
	es, foreign, err := List(dir)
	if err != nil || len(es) != 3 || !slices.Equal(foreign, []string{"notes.txt"}) {
		t.Fatalf("list = %v, %v, %v", es, foreign, err)
	}
	if _, err := Read(dir, es[0]); !errors.Is(err, ErrBroken) {
		t.Errorf("cut short: %v", err)
	}
	if _, err := Read(dir, es[1]); !errors.Is(err, ErrNewer) {
		t.Errorf("newer: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".new-456")); !os.IsNotExist(err) {
		t.Error("what a killed program left stays for good")
	}
	if _, err := os.Stat(filepath.Join(dir, ".new-123")); err != nil {
		t.Error("a program at work lost its file")
	}
	for _, name := range []string{es[0].Name, "notes.txt"} {
		if err := SetAside(dir, name); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(dir, Aside, name)); err != nil {
			t.Errorf("%s is not there: %v", name, err)
		}
	}
	if es, foreign, _ := List(dir); len(es) != 2 || len(foreign) != 0 {
		t.Errorf("after: %v, %v", es, foreign)
	}
	// Far too large, or no file at all: not read.
	put(es[2].Name, strings.Repeat("x", MaxReport+1))
	if _, err := Read(dir, es[2]); !errors.Is(err, ErrBroken) {
		t.Errorf("too large: %v", err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Remove(filepath.Join(dir, es[2].Name)); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("/etc/hosts", filepath.Join(dir, es[2].Name)); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(dir, es[2]); !errors.Is(err, ErrBroken) {
			t.Errorf("a link to somewhere else: %v", err)
		}
	}
}

func TestIDs(t *testing.T) {
	a, b := NewID(), NewID()
	if a == b || !ID(a) || ID("") || ID("short") || ID("../../etc/passwd") || ID(strings.Repeat("a", 60)) {
		t.Errorf("ids: %q, %q", a, b)
	}
}
