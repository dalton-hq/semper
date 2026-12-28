// Package kept holds what a program on this computer says of its runs while
// Semper is closed (DECISIONS 384): one small file for each report, in a
// folder of the Semper home that only the person's user can open. `semper bot`
// writes there when Semper does not answer, and the daemon hands them in when
// it starts, or soon after when it runs.
//
// A file is written whole or not at all, and never by two programs. Its name
// says when it was said, how it went and which job it is of, so whoever makes
// room reads no file. Nothing here waits or tries again: a script must not
// notice.
package kept

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// Dir is the folder's name in the Semper home.
	Dir = "kept-runs"
	// Aside is the folder in it with what is no report of Semper's.
	Aside = "set-aside"
	// Version is what this Semper writes. A higher one is a newer Semper's,
	// and waits for it.
	Version = 1
)

// The limits. What a report may say has its own (normalize.MaxDetails), so a
// file is a few kilobytes.
const (
	MaxPerJob = 100
	MaxFiles  = 500
	MaxBytes  = 8 << 20
	// MaxReport is the most one file may hold.
	MaxReport = 256 << 10
	// leftBehind is how old a file must be that a program was at work on,
	// before it counts as one that a killed program left.
	leftBehind = time.Hour
)

// The files a program is at work on: one it writes, and one it lets go.
const (
	coming = ".new-"
	going  = ".going-"
)

// Report is what a program says of one run: that it began, when Status is
// empty, or how it goes. The times are the program's own.
type Report struct {
	V int `json:"v"`
	// ID is this report's own. Semper takes a report once, however often and
	// on whichever way it comes.
	ID string `json:"id,omitempty"`
	// Run is the run it is about: the same in all that is said of it. Empty
	// for words that belong to no run, such as a report on its own.
	Run string `json:"run,omitempty"`
	Bot string `json:"bot"`
	// Job is what the work is called, the same every time.
	Job string `json:"job,omitempty"`
	// Chat is the run's chat, when Semper gave it one before.
	Chat      string `json:"chat,omitempty"`
	StartedMS int64  `json:"started_ms,omitempty"`
	// AtMS is when this was said: for a last report, when the run ended.
	AtMS int64 `json:"at_ms,omitempty"`

	Status   string   `json:"status,omitempty"`
	Summary  string   `json:"summary,omitempty"`
	Details  string   `json:"details,omitempty"`
	Deadline string   `json:"deadline,omitempty"`
	Links    []string `json:"links,omitempty"`
}

// Class is how much a file matters when there is no room for all.
type Class string

const (
	Part   Class = "part"   // where a run was on its way
	OK     Class = "ok"     // it went well
	Failed Class = "failed" // it failed, or needs the person
)

func classOf(status string) Class {
	switch status {
	case "done":
		return OK
	case "failed", "blocked":
		return Failed
	}
	return Part
}

// Entry is one file, as its name tells.
type Entry struct {
	Name  string
	AtMS  int64
	Class Class
	Job   string // JobKey
	Size  int64
}

// Gone is how many of a job's reports made room for newer ones.
type Gone struct{ OK, Failed int }

var (
	// ErrBroken is a file that is no report.
	ErrBroken = errors.New("not a report of Semper's")
	// ErrNewer is a report that a newer Semper wrote.
	ErrNewer = errors.New("a newer Semper wrote this report")

	idRe   = regexp.MustCompile(`^[a-z0-9]{8,40}$`)
	nameRe = regexp.MustCompile(`^(\d{1,15})-(part|ok|failed)-([0-9a-f]{12})-[a-z0-9]{8,40}\.json$`)
)

const goneExt = ".gone"

// NewID is an id for a run or a report.
func NewID() string { return strings.ToLower(rand.Text()) }

// ID reports whether s can be the id of a run or a report.
func ID(s string) bool { return idRe.MatchString(s) }

// JobKey is a bot's job in a file's name.
func JobKey(bot, job string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(bot) + "\x00" + strings.ToLower(job)))
	return hex.EncodeToString(sum[:6])
}

func entryOf(r Report, size int64) Entry {
	e := Entry{AtMS: max(r.AtMS, 0), Class: classOf(r.Status), Job: JobKey(r.Bot, r.Job), Size: size}
	e.Name = fmt.Sprintf("%013d-%s-%s-%s.json", e.AtMS, e.Class, e.Job, r.ID)
	return e
}

// Write keeps a report until Semper takes it. When there is no room it lets
// older ones go, and counts them (GoneOf).
func Write(dir string, r Report) error {
	if !ID(r.ID) {
		return fmt.Errorf("a report needs an id, not %q", r.ID)
	}
	b, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("write the report: %w", err)
	}
	if err := makeDir(dir); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, coming+"*") // 0600
	if err != nil {
		return err
	}
	err = putFile(f, b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	e := entryOf(r, int64(len(b)))
	if err == nil {
		makeRoom(dir, e)
		err = os.Rename(f.Name(), filepath.Join(dir, e.Name))
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// putFile is put: tests fill the disk.
var putFile = put

func put(f *os.File, b []byte) error {
	if _, err := f.Write(b); err != nil {
		return err
	}
	return f.Sync()
}

func makeDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return nil // the user's own folder keeps others out
	}
	fi, err := os.Stat(dir)
	if err != nil || fi.Mode().Perm()&0o077 == 0 {
		return err
	}
	return os.Chmod(dir, 0o700)
}

// makeRoom lets go of what add has no room beside. What cannot be removed
// stays: a full folder is better than a lost report.
func makeRoom(dir string, add Entry) {
	have, _, err := List(dir)
	if err != nil {
		return
	}
	have = slices.DeleteFunc(have, func(e Entry) bool { return e.Name == add.Name })
	for _, e := range tooMany(have, add) {
		// A rename has one winner. On macOS a remove can have several, and each
		// would count.
		mine := filepath.Join(dir, going+e.Name)
		if os.Rename(filepath.Join(dir, e.Name), mine) != nil {
			continue // another program let it go
		}
		if e.Class == Part {
			os.Remove(mine) // nothing of a run is lost
			continue
		}
		// One byte for each, so programs that end at once do not get in each
		// other's way, and a script a minute for a year is no large file.
		if f, err := os.OpenFile(filepath.Join(dir, e.Job+goneExt), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			b := []byte{'+'}
			if e.Class == Failed {
				b[0] = '-'
			}
			_, _ = f.Write(b)
			f.Close()
		}
		os.Remove(mine)
	}
}

// tooMany is what goes so that add fits beside have. A job has a limit of its
// own first, so a noisy one pushes out nothing but itself. What goes first is
// the oldest that went well, then the oldest that failed. Over all jobs, a
// job's last word goes only when there is nothing else.
func tooMany(have []Entry, add Entry) (gone []Entry) {
	have = slices.SortedFunc(slices.Values(have), func(a, b Entry) int { return cmp.Compare(a.AtMS, b.AtMS) })
	pick := func(may func(Entry) bool) bool {
		for _, c := range []Class{Part, OK, Failed} {
			for i, e := range have {
				if e.Class == c && may(e) {
					gone, have = append(gone, e), slices.Delete(have, i, i+1)
					return true
				}
			}
		}
		return false
	}
	ofJob := 1
	for _, e := range have {
		if e.Job == add.Job {
			ofJob++
		}
	}
	for ; ofJob > MaxPerJob; ofJob-- {
		pick(func(e Entry) bool { return e.Job == add.Job })
	}
	for {
		size, last := add.Size, map[string]string{}
		for _, e := range have {
			size += e.Size
			last[e.Job] = e.Name
		}
		if len(have) == 0 || len(have)+1 <= MaxFiles && size <= MaxBytes {
			return gone
		}
		if !pick(func(e Entry) bool { return e.Job == add.Job || last[e.Job] != e.Name }) {
			pick(func(Entry) bool { return true })
		}
	}
}

// List is what waits, in the order it was said, and the names of what is no
// report. It takes away what a program that was killed left half written.
func List(dir string) (reports []Entry, foreign []string, err error) {
	files, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	for _, f := range files {
		name := f.Name()
		switch m := nameRe.FindStringSubmatch(name); {
		case m != nil:
			fi, err := f.Info()
			if err != nil {
				continue // taken since
			}
			at, _ := strconv.ParseInt(m[1], 10, 64)
			reports = append(reports, Entry{Name: name, AtMS: at, Class: Class(m[2]), Job: m[3], Size: fi.Size()})
		case strings.HasPrefix(name, coming), strings.HasPrefix(name, going):
			if fi, err := f.Info(); err == nil && time.Since(fi.ModTime()) > leftBehind {
				os.Remove(filepath.Join(dir, name))
			}
		case strings.HasPrefix(name, "."), strings.HasSuffix(name, goneExt), name == Aside:
		default:
			foreign = append(foreign, name)
		}
	}
	slices.SortStableFunc(reports, func(a, b Entry) int {
		return cmp.Or(cmp.Compare(a.AtMS, b.AtMS), cmp.Compare(a.Name, b.Name))
	})
	return reports, foreign, nil
}

// Read reads one report. ErrBroken and ErrNewer say that reading it again
// brings nothing else.
func Read(dir string, e Entry) (Report, error) {
	path := filepath.Join(dir, e.Name)
	fi, err := os.Lstat(path)
	if err != nil {
		return Report{}, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > MaxReport {
		return Report{}, ErrBroken
	}
	f, err := os.Open(path)
	if err != nil {
		return Report{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, MaxReport))
	if err != nil {
		return Report{}, err
	}
	var head struct {
		V int `json:"v"`
	}
	if json.Unmarshal(b, &head) != nil || head.V < 1 {
		return Report{}, ErrBroken
	}
	if head.V > Version {
		return Report{}, ErrNewer
	}
	var r Report
	if json.Unmarshal(b, &r) != nil || !ID(r.ID) {
		return Report{}, ErrBroken
	}
	return r, nil
}

// Remove takes a report away that Semper has now.
func Remove(dir string, e Entry) error {
	if err := os.Remove(filepath.Join(dir, e.Name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// SetAside puts a file that is no report where nobody reads it again.
func SetAside(dir, name string) error {
	if err := os.MkdirAll(filepath.Join(dir, Aside), 0o700); err != nil {
		return err
	}
	return os.Rename(filepath.Join(dir, name), filepath.Join(dir, Aside, name))
}

// GoneOf is how many of a job's reports made room since ForgetGone.
func GoneOf(dir, job string) (g Gone) {
	b, _ := os.ReadFile(filepath.Join(dir, job+goneExt))
	for _, c := range b {
		switch c {
		case '+':
			g.OK++
		case '-':
			g.Failed++
		}
	}
	return g
}

// ForgetGone begins the count again, once it was said.
func ForgetGone(dir, job string) { os.Remove(filepath.Join(dir, job+goneExt)) }
