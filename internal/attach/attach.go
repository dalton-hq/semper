// Package attach keeps the files a person attaches to a message, such as a
// screenshot, until a send carries them (DECISIONS 133).
//
// The bytes live in one folder of the Semper home (attachments/, mode 0700),
// one file per content, named by its SHA-256 (mode 0600), with a small JSON
// sidecar that says its type, size and, for an image, its width and height.
// Nothing else names a file: the send command input, the outbox row and the
// projections carry the id, the name as attached and the type, never the
// bytes, so a replay needs neither the network nor these files.
//
// Only types Semper can show safely from its own origin are kept, checked
// against the bytes, not the name: PNG, JPEG, GIF and WebP images, PDFs, and
// UTF-8 text (.txt, .md, .csv, .json). SVG and HTML never are: they can carry
// scripts. A file is kept for Keep after its last use, then swept, unless a
// send still waiting for delivery names it.
package attach

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"  // DecodeConfig for GIF
	_ "image/jpeg" // DecodeConfig for JPEG
	_ "image/png"  // DecodeConfig for PNG
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Limits every provider shares. A provider can take less (its
// provider.AttachLimits), never more.
const (
	MaxBytes      = 20 << 20 // one file
	MaxFiles      = 10       // one message
	MaxTotalBytes = 25 << 20 // one message
	MaxNameRunes  = 200
	// Keep is how long a file stays after it was last attached or sent, so the
	// thread can still show it.
	Keep = 30 * 24 * time.Hour
)

// The types Semper keeps.
const (
	PNG      = "image/png"
	JPEG     = "image/jpeg"
	GIF      = "image/gif"
	WebP     = "image/webp"
	PDF      = "application/pdf"
	Text     = "text/plain"
	Markdown = "text/markdown"
	CSV      = "text/csv"
	JSON     = "application/json"
)

// Images are the image types; Types every type, images first.
var (
	Images = []string{PNG, JPEG, GIF, WebP}
	Types  = []string{PNG, JPEG, GIF, WebP, PDF, Text, Markdown, CSV, JSON}
)

// IsImage reports whether mime is one of Images.
func IsImage(mime string) bool {
	for _, m := range Images {
		if m == mime {
			return true
		}
	}
	return false
}

// ErrNotKept means Semper does not have the file (never had it, or swept it).
var ErrNotKept = errors.New("the file is no longer kept")

// Refusal is a file Semper will not keep, in one plain sentence.
type Refusal struct{ Words string }

func (r *Refusal) Error() string { return r.Words }

const typesWords = "It takes images (PNG, JPEG, GIF, WebP), PDFs and text files (.txt, .md, .csv, .json)."

// Meta is what Semper knows about a kept file. The name is not here: the
// same bytes can be attached under several names.
type Meta struct {
	ID     string `json:"id"` // SHA-256, lower-case hex
	MIME   string `json:"mime"`
	Size   int64  `json:"size"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

// ValidID reports whether id is a lower-case hex SHA-256, so it can name a
// file in the folder and nothing else.
func ValidID(id string) bool {
	if len(id) != 64 {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// CleanName keeps the last part of a path, without control characters,
// trimmed, at most MaxNameRunes long. "." and ".." become "".
func CleanName(name string) string {
	name = strings.ReplaceAll(name, `\`, "/")
	name = path.Base(name)
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "." || name == ".." || name == "/" {
		return ""
	}
	if r := []rune(name); len(r) > MaxNameRunes {
		name = string(r[:MaxNameRunes])
	}
	return name
}

// Detect decides what a file is from its bytes, with its name and the type
// the browser claimed only to tell text files apart. Anything Semper does not
// keep is a *Refusal.
func Detect(name, claimed string, data []byte) (Meta, error) {
	name = CleanName(name)
	called := "This file"
	if name != "" {
		called = name
	}
	if len(data) == 0 {
		return Meta{}, &Refusal{called + " is empty."}
	}
	if len(data) > MaxBytes {
		return Meta{}, &Refusal{fmt.Sprintf("%s is over %s, the most Semper takes for one file.", called, Size(MaxBytes))}
	}
	sum := sha256.Sum256(data)
	m := Meta{ID: hex.EncodeToString(sum[:]), Size: int64(len(data))}
	sniffed, _, _ := strings.Cut(http.DetectContentType(data), ";")
	switch sniffed {
	case PNG, JPEG, GIF:
		m.MIME = sniffed
		if c, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
			m.Width, m.Height = c.Width, c.Height
		}
		return m, nil
	case WebP:
		m.MIME = WebP
		m.Width, m.Height = webpSize(data)
		return m, nil
	case PDF:
		m.MIME = PDF
		return m, nil
	case "text/plain":
		if t := textType(name, claimed, data); t != "" {
			m.MIME = t
			return m, nil
		}
	}
	if name == "" {
		return Meta{}, &Refusal{"Semper cannot send this kind of file. " + typesWords}
	}
	return Meta{}, &Refusal{"Semper cannot send " + name + ": it is not a kind of file Semper takes. " + typesWords}
}

// textType is the text type a file is, or "" when it is not one Semper
// keeps: UTF-8 with no NUL, named or claimed as one of the text types.
func textType(name, claimed string, data []byte) string {
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return ""
	}
	ext := strings.ToLower(filepath.Ext(name))
	claimed, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(claimed)), ";")
	switch {
	case ext == ".md" || ext == ".markdown" || (ext == "" && claimed == Markdown):
		return Markdown
	case ext == ".csv" || (ext == "" && claimed == CSV):
		return CSV
	case ext == ".json" || (ext == "" && claimed == JSON):
		if !json.Valid(data) {
			return ""
		}
		return JSON
	case ext == ".txt" || ext == ".log" || (ext == "" && (claimed == Text || claimed == "")):
		return Text
	}
	return ""
}

// webpSize reads a WebP's canvas size from its first chunk, or 0, 0.
func webpSize(b []byte) (int, int) {
	if len(b) < 30 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WEBP" {
		return 0, 0
	}
	u24 := func(p []byte) int { return int(p[0]) | int(p[1])<<8 | int(p[2])<<16 }
	switch string(b[12:16]) {
	case "VP8X":
		return u24(b[24:27]) + 1, u24(b[27:30]) + 1
	case "VP8 ":
		if b[23] == 0x9d && b[24] == 0x01 && b[25] == 0x2a {
			return int(binary.LittleEndian.Uint16(b[26:28]) & 0x3fff), int(binary.LittleEndian.Uint16(b[28:30]) & 0x3fff)
		}
	case "VP8L":
		if b[20] == 0x2f {
			v := binary.LittleEndian.Uint32(b[21:25])
			return int(v&0x3fff) + 1, int(v>>14&0x3fff) + 1
		}
	}
	return 0, 0
}

// Size says a byte count the way the app does, in binary units so the caps
// read whole: "820 KB", "3.4 MB", "20 MB".
func Size(n int64) string {
	const kb, mb = 1 << 10, 1 << 20
	switch {
	case n < kb:
		return fmt.Sprintf("%d bytes", n)
	case n < mb:
		return fmt.Sprintf("%d KB", (n+kb/2)/kb)
	case n < 10*mb:
		return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/mb), ".0") + " MB"
	}
	return fmt.Sprintf("%d MB", (n+mb/2)/mb)
}

// Store is the folder of kept files.
type Store struct {
	dir string
	now func() time.Time
}

// Open makes the folder (0700) when it is missing and returns the store.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("make the attachments folder: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("protect the attachments folder: %w", err)
	}
	return &Store{dir: dir, now: time.Now}, nil
}

// Dir is the folder.
func (s *Store) Dir() string { return s.dir }

// Put checks a file and keeps it. The same bytes twice are one file, kept
// for another Keep.
func (s *Store) Put(name, claimed string, data []byte) (Meta, error) {
	m, err := Detect(name, claimed, data)
	if err != nil {
		return Meta{}, err
	}
	if s.Has(m.ID) {
		s.Touch(m.ID)
		return s.meta(m.ID)
	}
	side, err := json.Marshal(m)
	if err != nil {
		return Meta{}, err
	}
	if err := s.write(m.ID, data); err != nil {
		return Meta{}, err
	}
	// The sidecar goes last: a file without one is not kept yet.
	if err := s.write(m.ID+".json", side); err != nil {
		return Meta{}, err
	}
	return m, nil
}

func (s *Store) write(name string, data []byte) error {
	f, err := os.CreateTemp(s.dir, ".put-*")
	if err != nil {
		return fmt.Errorf("keep the file: %w", err)
	}
	tmp := f.Name()
	defer os.Remove(tmp) // gone after the rename; cleans up on a failure
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return fmt.Errorf("keep the file: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return fmt.Errorf("keep the file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("keep the file: %w", err)
	}
	if err := os.Rename(tmp, filepath.Join(s.dir, name)); err != nil {
		return fmt.Errorf("keep the file: %w", err)
	}
	return nil
}

// Has reports whether the file is kept.
func (s *Store) Has(id string) bool {
	if !ValidID(id) {
		return false
	}
	_, err := os.Stat(filepath.Join(s.dir, id+".json"))
	return err == nil
}

// Meta reads what Semper knows about a kept file.
func (s *Store) Meta(id string) (Meta, error) {
	if !ValidID(id) {
		return Meta{}, ErrNotKept
	}
	return s.meta(id)
}

func (s *Store) meta(id string) (Meta, error) {
	b, err := os.ReadFile(filepath.Join(s.dir, id+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return Meta{}, ErrNotKept
	}
	if err != nil {
		return Meta{}, fmt.Errorf("read the file's record: %w", err)
	}
	var m Meta
	if err := json.Unmarshal(b, &m); err != nil || m.ID != id {
		return Meta{}, fmt.Errorf("read the file's record: %w", ErrNotKept)
	}
	return m, nil
}

// Read returns a kept file's bytes and what it is.
func (s *Store) Read(id string) ([]byte, Meta, error) {
	f, m, err := s.Open(id)
	if err != nil {
		return nil, Meta{}, err
	}
	defer f.Close()
	b := make([]byte, m.Size)
	if _, err := f.ReadAt(b, 0); err != nil {
		return nil, Meta{}, fmt.Errorf("read the file: %w", err)
	}
	if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != id {
		return nil, Meta{}, fmt.Errorf("read the file: it changed on disk: %w", ErrNotKept)
	}
	return b, m, nil
}

// Open opens a kept file for reading. The caller closes it.
func (s *Store) Open(id string) (*os.File, Meta, error) {
	m, err := s.Meta(id)
	if err != nil {
		return nil, Meta{}, err
	}
	f, err := os.Open(filepath.Join(s.dir, id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, Meta{}, ErrNotKept
	}
	if err != nil {
		return nil, Meta{}, fmt.Errorf("open the file: %w", err)
	}
	return f, m, nil
}

// Touch keeps a file for another Keep from now.
func (s *Store) Touch(id string) {
	if !ValidID(id) {
		return
	}
	now := s.now()
	for _, f := range []string{id, id + ".json"} {
		_ = os.Chtimes(filepath.Join(s.dir, f), now, now)
	}
}

// Sweep removes files last used more than Keep ago, unless keep says a
// send still needs one, and half-written files older than a day. It returns
// how many kept files it removed.
func (s *Store) Sweep(keep func(id string) bool) (int, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return 0, fmt.Errorf("read the attachments folder: %w", err)
	}
	now := s.now()
	n := 0
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		name := e.Name()
		age := now.Sub(info.ModTime())
		if strings.HasPrefix(name, ".put-") {
			if age > 24*time.Hour {
				_ = os.Remove(filepath.Join(s.dir, name))
			}
			continue
		}
		id, side := strings.CutSuffix(name, ".json")
		if !side || !ValidID(id) || age <= Keep || (keep != nil && keep(id)) {
			continue
		}
		_ = os.Remove(filepath.Join(s.dir, id+".json"))
		_ = os.Remove(filepath.Join(s.dir, id))
		n++
	}
	return n, nil
}
