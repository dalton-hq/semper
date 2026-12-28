// Package claudedesktop is the provider for Claude Desktop's local scheduled
// tasks, read only (docs/CLAUDE_API.md 10, DECISIONS 087). Each task in
// ~/.claude/scheduled-tasks/<name>/SKILL.md is one Semper agent. Its thread
// is the Claude Code sessions its runs made, found in ~/.claude/projects by
// matching each session's first message to the task: a guess, so every run is
// marked inferred. Semper reads through an fs.FS, which has no way to write,
// so it never changes anything in Claude's folder. It cannot start a task:
// Claude Desktop starts them on its own, while the app is open.
package claudedesktop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// ID is this provider's id.
const ID provider.ID = "claude-desktop"

const (
	// Title is every task agent's title.
	Title = "Claude Desktop local task"
	// CannotStart is what Semper says about starting a task.
	CannotStart = "Claude Desktop starts local tasks on its own, while the app is open. Semper cannot start them. To run one now, open Claude Desktop, then Code, then Scheduled, and click Run now."
	// HelpURL is Anthropic's page on local scheduled tasks. No documented
	// address opens Claude Desktop itself (DECISIONS 087).
	HelpURL = "https://code.claude.com/docs/en/desktop-scheduled-tasks#manage-scheduled-tasks"

	maxSkill      = 256 << 10 // the most of a SKILL.md Semper reads
	maxSession    = 64 << 20  // the most of a session file Semper reads
	headBytes     = 64 << 10  // how much of a session Semper reads to match it
	maxFiles      = 3000      // the newest session files Semper looks at
	window        = 30 * 24 * time.Hour
	runsKept      = 5
	minPromptHint = 20 // a prompt shorter than this must match exactly
	maxPrompt     = 4000
)

var taskName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// Options configures an Adapter.
type Options struct {
	// FS is Claude's folder (~/.claude, or CLAUDE_CONFIG_DIR), read only.
	FS fs.FS
	// Dir is that folder's path, for the provider status. Never read.
	Dir string
	// Now is the clock for the 30-day window. Default time.Now.
	Now func() time.Time
	// AppVersion reads the installed Claude Desktop app's version, "" when
	// unknown (DECISIONS 149). It reads the app's bundle, never Claude's
	// folder. nil: Semper does not say a version.
	AppVersion func() string
}

// Adapter implements provider.Provider for Claude Desktop local tasks.
type Adapter struct {
	opt Options

	mu      sync.Mutex
	heads   map[string]head        // session file path: what its start says
	full    map[string]fileRead    // session file path: the whole file, as last read
	matches map[string][]sessionAt // task name: its sessions, newest first
	tasks   map[string]task
}

type task struct {
	Name  string // the folder's name: the agent id
	Skill skill
}

// stamp is what tells a file changed.
type stamp struct {
	Size int64
	Mod  time.Time
}

type head struct {
	Stamp     stamp
	SessionID string
	FirstText string
	FirstAt   time.Time
}

type fileRead struct {
	Stamp stamp
	TR    transcript
}

type sessionAt struct {
	Path      string
	SessionID string
	At        time.Time // the first message's time, else the file's
	Stamp     stamp
	Match     string // how it was matched: path, command or prompt
}

// New returns an adapter over Claude's folder.
func New(o Options) *Adapter {
	return &Adapter{opt: o, heads: map[string]head{}, full: map[string]fileRead{}, matches: map[string][]sessionAt{}, tasks: map[string]task{}}
}

func (a *Adapter) ID() provider.ID { return ID }

// DefaultAppBundles lists where Claude Desktop is installed on goos, for its
// version. Elsewhere Semper does not know where to look.
func DefaultAppBundles(goos, home string) []string {
	if goos != "darwin" {
		return nil
	}
	return []string{"/Applications/Claude.app", path.Join(home, "Applications", "Claude.app")}
}

// ToolVersion is the installed Claude Desktop app's version
// (provider.Versioner, DECISIONS 149), or "" when unknown.
func (a *Adapter) ToolVersion(context.Context) (string, error) {
	if a.opt.AppVersion == nil {
		return "", nil
	}
	return a.opt.AppVersion(), nil
}

// Capabilities: Semper reads tasks and their runs. It sends nothing.
func (a *Adapter) Capabilities() provider.Capabilities {
	return provider.Capabilities{ListBots: true, ReadHistory: true, Attach: provider.AttachLimits{Name: "A Claude Desktop task",
		WhyNot: "Claude Desktop starts this task on its own; Semper cannot send it anything."}}
}

func (a *Adapter) now() time.Time {
	if a.opt.Now != nil {
		return a.opt.Now()
	}
	return time.Now()
}

// Connect checks that Claude's folder can be read.
func (a *Adapter) Connect(context.Context) error {
	if a.opt.FS == nil {
		return errors.New("no folder to read")
	}
	if _, err := fs.Stat(a.opt.FS, "."); err != nil {
		return fmt.Errorf("cannot read Claude's folder %s: %w", a.opt.Dir, mapErr(err))
	}
	return nil
}

// ListBots returns one agent per task, each with itself as its routine.
func (a *Adapter) ListBots(ctx context.Context) ([]provider.Bot, error) {
	if err := a.scan(ctx); err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	names := make([]string, 0, len(a.tasks))
	for n := range a.tasks {
		names = append(names, n)
	}
	sort.Strings(names)
	bots := make([]provider.Bot, 0, len(names))
	for _, n := range names {
		t := a.tasks[n]
		b := provider.Bot{ID: n, Name: fact.Sanitize(t.Skill.Name), Title: Title, Description: fact.Sanitize(t.Skill.Description)}
		if b.Name == "" {
			b.Name = n
		}
		if b.Description == "" {
			b.Description = firstLine(fact.Sanitize(t.Skill.Prompt))
		}
		r := provider.Routine{ID: n, Name: b.Name, Description: b.Description, Prompt: clip(fact.Sanitize(t.Skill.Prompt), maxPrompt),
			ScheduleNote: "Set in Claude Desktop", State: provider.RoutineUnknown, CannotStart: CannotStart, OpenURL: HelpURL}
		var sig []string
		for i, s := range a.matches[n] {
			sig = append(sig, fmt.Sprintf("%s=%d/%d", s.SessionID, s.Stamp.Size, s.Stamp.Mod.UnixNano()))
			if i < runsKept {
				r.Runs = append(r.Runs, provider.RoutineRun{ID: s.SessionID, At: s.At, State: provider.RunSeen, SessionID: s.SessionID, Inferred: true})
			}
			if s.Stamp.Mod.After(b.LastActivityAt) {
				b.LastActivityAt = s.Stamp.Mod.UTC()
			}
		}
		b.Routines = []provider.Routine{r}
		b.NewestEntryID = shortHash(strings.Join(sig, "\x00"))
		b.Raw = mustJSON(map[string]any{"task": n, "name": t.Skill.Name, "description": t.Skill.Description, "file": "scheduled-tasks/" + n + "/SKILL.md"})
		bots = append(bots, b)
	}
	return bots, nil
}

// scan reads the tasks and matches the newest session files to them. What it
// read before is reused while a file's size and time stay the same.
func (a *Adapter) scan(ctx context.Context) error {
	tasks, err := a.readTasks()
	if err != nil {
		return err
	}
	files, err := a.sessionFiles(ctx)
	if err != nil {
		return err
	}
	a.mu.Lock()
	known := a.heads
	a.mu.Unlock()
	heads := map[string]head{}
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		h, ok := known[f.Path]
		if !ok || h.Stamp != f.Stamp {
			data, err := readAtMost(a.opt.FS, f.Path, headBytes)
			if err != nil {
				return mapErr(err)
			}
			tr := readTranscript(strings.TrimSuffix(path.Base(f.Path), ".jsonl"), data)
			h = head{Stamp: f.Stamp, SessionID: tr.SessionID, FirstText: tr.FirstText, FirstAt: tr.FirstAt}
		}
		heads[f.Path] = h
	}
	matches := map[string][]sessionAt{}
	for _, f := range files {
		h := heads[f.Path]
		if h.FirstText == "" || h.SessionID == "" {
			continue
		}
		name, how := match(tasks, h.FirstText)
		if name == "" {
			continue
		}
		at := h.FirstAt
		if at.IsZero() {
			at = f.Stamp.Mod.UTC()
		}
		matches[name] = append(matches[name], sessionAt{Path: f.Path, SessionID: h.SessionID, At: at, Stamp: f.Stamp, Match: how})
	}
	for n := range matches {
		sort.SliceStable(matches[n], func(i, j int) bool {
			if !matches[n][i].At.Equal(matches[n][j].At) {
				return matches[n][i].At.After(matches[n][j].At)
			}
			return matches[n][i].SessionID > matches[n][j].SessionID
		})
	}
	a.mu.Lock()
	a.tasks, a.heads, a.matches = tasks, heads, matches
	for p := range a.full {
		if _, ok := heads[p]; !ok {
			delete(a.full, p)
		}
	}
	a.mu.Unlock()
	return nil
}

// readTasks reads scheduled-tasks/<name>/SKILL.md. A missing folder is no
// tasks; a folder whose name is not a plain name is skipped.
func (a *Adapter) readTasks() (map[string]task, error) {
	out := map[string]task{}
	entries, err := fs.ReadDir(a.opt.FS, "scheduled-tasks")
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, mapErr(err)
	}
	for _, e := range entries {
		if !e.IsDir() || !taskName.MatchString(e.Name()) {
			continue
		}
		data, err := readAtMost(a.opt.FS, "scheduled-tasks/"+e.Name()+"/SKILL.md", maxSkill)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, mapErr(err)
		}
		out[e.Name()] = task{Name: e.Name(), Skill: parseSkill(data)}
	}
	return out, nil
}

type file struct {
	Path  string
	Stamp stamp
}

// sessionFiles lists projects/<project>/<session>.jsonl changed in the last
// 30 days (Claude Code's default retention), newest first, at most maxFiles.
func (a *Adapter) sessionFiles(ctx context.Context) ([]file, error) {
	projects, err := fs.ReadDir(a.opt.FS, "projects")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, mapErr(err)
	}
	since := a.now().Add(-window)
	var out []file
	for _, p := range projects {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !p.IsDir() {
			continue
		}
		dir := "projects/" + p.Name()
		entries, err := fs.ReadDir(a.opt.FS, dir)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
				continue
			}
			return nil, mapErr(err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
				continue
			}
			info, err := e.Info()
			if err != nil || !info.Mode().IsRegular() || info.ModTime().Before(since) {
				continue
			}
			out = append(out, file{Path: dir + "/" + e.Name(), Stamp: stamp{Size: info.Size(), Mod: info.ModTime()}})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Stamp.Mod.Equal(out[j].Stamp.Mod) {
			return out[i].Stamp.Mod.After(out[j].Stamp.Mod)
		}
		return out[i].Path < out[j].Path
	})
	if len(out) > maxFiles {
		out = out[:maxFiles]
	}
	return out, nil
}

// match says which task a session ran, from its first message (Inferred:
// the docs do not say how a run's session names its task). In order: the
// message names the task's file, it invokes the task as a command, or it
// holds the task's prompt. The longest prompt wins a tie.
func match(tasks map[string]task, first string) (string, string) {
	names := make([]string, 0, len(tasks))
	for n := range tasks {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if strings.Contains(first, "scheduled-tasks/"+n+"/") {
			return n, "path"
		}
	}
	for _, n := range names {
		trimmed := strings.TrimSpace(first)
		if strings.Contains(first, "<command-name>/"+n+"</command-name>") || trimmed == "/"+n || strings.HasPrefix(trimmed, "/"+n+" ") {
			return n, "command"
		}
	}
	text := squash(first)
	best, bestLen := "", 0
	for _, n := range names {
		p := squash(tasks[n].Skill.Prompt)
		if p == "" {
			continue
		}
		if (len(p) >= minPromptHint && strings.Contains(text, p)) || text == p {
			if len(p) > bestLen {
				best, bestLen = n, len(p)
			}
		}
	}
	if best != "" {
		return best, "prompt"
	}
	return "", ""
}

func squash(s string) string { return strings.Join(strings.Fields(s), " ") }

// Fetch returns the lines of the task's sessions after the cursor, oldest
// first (ARCHITECTURE 9.3). Its seq is the line's time.
func (a *Adapter) Fetch(ctx context.Context, botID string, cur provider.Cursor, opt provider.FetchOptions) (provider.Page, error) {
	if err := a.scan(ctx); err != nil {
		return provider.Page{}, err
	}
	a.mu.Lock()
	sessions := append([]sessionAt(nil), a.matches[botID]...)
	a.mu.Unlock()

	var all []provider.RawEntry
	for _, s := range sessions {
		tr, err := a.read(s)
		if err != nil {
			return provider.Page{}, err
		}
		for _, l := range tr.Lines {
			all = append(all, a.entry(botID, s, l))
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return before(all[i], all[j]) })

	size := opt.PageSize
	if size <= 0 {
		size = 50
	}
	maxWalk := opt.MaxWalk
	if maxWalk <= 0 {
		maxWalk = 1000
	}
	ensure := map[string]bool{}
	for _, id := range opt.EnsureIDs {
		ensure[id] = true
	}
	var picked []provider.RawEntry
	gap := false
	switch {
	case cur.Empty() && opt.Since.IsZero():
		picked = tail(all, size)
	case cur.Empty():
		for _, e := range all {
			if *e.Seq >= opt.Since.UnixMilli() {
				picked = append(picked, e)
			}
		}
	default:
		for _, e := range all {
			if after(e, cur) {
				picked = append(picked, e)
			}
		}
		if len(picked) > maxWalk {
			picked, gap = tail(picked, maxWalk), true
		}
	}
	seen := map[string]bool{}
	for _, e := range picked {
		seen[e.EntryID] = true
	}
	for _, e := range all {
		if ensure[e.EntryID] && !seen[e.EntryID] {
			picked = append(picked, e)
		}
	}
	sort.SliceStable(picked, func(i, j int) bool { return before(picked[i], picked[j]) })
	out := provider.Page{Entries: picked, Next: cur, GapWalk: gap}
	if n := len(all); n > 0 && (cur.Empty() || after(all[n-1], cur)) {
		seq := *all[n-1].Seq
		out.Next = provider.Cursor{LastEntryID: all[n-1].EntryID, LastSeq: &seq}
	}
	return out, nil
}

func before(x, y provider.RawEntry) bool {
	if *x.Seq != *y.Seq {
		return *x.Seq < *y.Seq
	}
	return x.EntryID < y.EntryID
}

func after(e provider.RawEntry, cur provider.Cursor) bool {
	if cur.LastSeq == nil {
		return e.EntryID != cur.LastEntryID
	}
	return *e.Seq > *cur.LastSeq || (*e.Seq == *cur.LastSeq && e.EntryID > cur.LastEntryID)
}

func tail(es []provider.RawEntry, n int) []provider.RawEntry {
	if len(es) > n {
		return append([]provider.RawEntry(nil), es[len(es)-n:]...)
	}
	return es
}

// read returns a session's lines, read again only when the file changed.
func (a *Adapter) read(s sessionAt) (transcript, error) {
	a.mu.Lock()
	f, ok := a.full[s.Path]
	a.mu.Unlock()
	if ok && f.Stamp == s.Stamp {
		return f.TR, nil
	}
	data, err := readAtMost(a.opt.FS, s.Path, maxSession)
	if err != nil {
		return transcript{}, mapErr(err)
	}
	tr := readTranscript(s.SessionID, data)
	a.mu.Lock()
	a.full[s.Path] = fileRead{Stamp: s.Stamp, TR: tr}
	a.mu.Unlock()
	return tr, nil
}

// entry is what Semper records for one line (docs/CLAUDE_API.md 10.3).
func (a *Adapter) entry(botID string, s sessionAt, l line) provider.RawEntry {
	m := map[string]any{"kind": "line", "id": l.ID, "seq": l.Seq, "task": botID, "session": s.SessionID, "match": s.Match, "line": l.JSON}
	if l.AtMS > 0 {
		m["at_ms"] = l.AtMS
	}
	if l.First {
		m["first"] = true
	}
	if l.Tool != "" {
		m["tool"] = l.Tool
	}
	seq := l.Seq
	return provider.RawEntry{Provider: ID, BotID: botID, EntryID: l.ID, Seq: &seq, JSON: mustJSON(m)}
}

// errCannotSend is why a send to a local task is refused.
var errCannotSend = errors.New("only Claude Desktop can start a local task, on its own while the app is open. To run it now, open Claude Desktop, then Code, then Scheduled, and click Run now")

// Send is refused: Semper cannot start a local task.
func (a *Adapter) Send(context.Context, provider.SendRequest) (provider.Delivery, error) {
	return provider.DeliveryRejected, errCannotSend
}

// SendStatus: nothing was ever sent.
func (a *Adapter) SendStatus(context.Context, string, string) (provider.Delivery, error) {
	return provider.DeliveryNotFound, nil
}

// readAtMost reads the start of a file, at most n bytes.
func readAtMost(fsys fs.FS, name string, n int64) ([]byte, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, n))
}

// mapErr keeps a provider error the file system already carries (tests) and
// makes every other read failure "not answering": the poller retries.
func mapErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, provider.ErrRateLimited), errors.Is(err, provider.ErrUnavailable), errors.Is(err, context.Canceled):
		return err
	}
	return fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return clip(s, 200)
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}
