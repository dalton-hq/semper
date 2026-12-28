package attach

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 200, A: 255})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func jpegBytes(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, 7, 5)), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func gifBytes(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := gif.Encode(&b, image.NewPaletted(image.Rect(0, 0, 3, 2), []color.Color{color.Black, color.White}), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// webpVP8X is the smallest header a WebP with the extended format has: the
// canvas size sits in the VP8X chunk, one less than the real width and height.
func webpVP8X(w, h int) []byte {
	b := []byte("RIFF\x00\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x00\x00\x00\x00")
	b = append(b, byte(w-1), byte((w-1)>>8), byte((w-1)>>16), byte(h-1), byte((h-1)>>8), byte((h-1)>>16))
	return b
}

func TestDetect(t *testing.T) {
	pdf := []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n")
	cases := []struct {
		name, file, claimed string
		data                []byte
		mime                string
		w, h                int
		refused             string
	}{
		{name: "png", file: "Screenshot 2026-11-16.png", claimed: "image/png", data: pngBytes(t, 12, 8), mime: "image/png", w: 12, h: 8},
		{name: "png named wrong", file: "shot.jpg", claimed: "image/jpeg", data: pngBytes(t, 3, 4), mime: "image/png", w: 3, h: 4},
		{name: "pasted, no name", file: "", claimed: "image/png", data: pngBytes(t, 2, 2), mime: "image/png", w: 2, h: 2},
		{name: "jpeg", file: "a.jpeg", data: jpegBytes(t), mime: "image/jpeg", w: 7, h: 5},
		{name: "gif", file: "a.gif", data: gifBytes(t), mime: "image/gif", w: 3, h: 2},
		{name: "webp", file: "a.webp", data: webpVP8X(640, 480), mime: "image/webp", w: 640, h: 480},
		{name: "pdf", file: "report.pdf", claimed: "application/pdf", data: pdf, mime: "application/pdf"},
		{name: "text", file: "notes.txt", data: []byte("hello\n"), mime: "text/plain"},
		{name: "markdown", file: "plan.md", data: []byte("# Plan\n"), mime: "text/markdown"},
		{name: "csv", file: "rows.csv", data: []byte("a,b\n1,2\n"), mime: "text/csv"},
		{name: "json", file: "data.json", data: []byte(`{"a":1}`), mime: "application/json"},
		{name: "text claimed, no name", file: "", claimed: "text/plain", data: []byte("plain words"), mime: "text/plain"},
		{name: "html is refused", file: "page.html", claimed: "text/html", data: []byte("<!DOCTYPE html><script>alert(1)</script>"), refused: "kind of file"},
		{name: "html named txt is refused", file: "page.txt", data: []byte("<html><script>alert(1)</script></html>"), refused: "kind of file"},
		{name: "svg is refused", file: "logo.svg", claimed: "image/svg+xml", data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`), refused: "kind of file"},
		{name: "zip is refused", file: "a.zip", data: []byte("PK\x03\x04rest"), refused: "kind of file"},
		{name: "binary named txt is refused", file: "a.txt", data: []byte{0x00, 0x01, 0xff, 0xfe}, refused: "kind of file"},
		{name: "broken json is refused", file: "data.json", data: []byte(`{"a":`), refused: "kind of file"},
		{name: "empty", file: "a.png", data: nil, refused: "empty"},
		{name: "too large", file: "huge.png", data: append(pngBytes(t, 1, 1), make([]byte, MaxBytes)...), refused: "is over 20 MB"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, err := Detect(c.file, c.claimed, c.data)
			if c.refused != "" {
				var r *Refusal
				if !errors.As(err, &r) || !strings.Contains(err.Error(), c.refused) {
					t.Fatalf("Detect = %+v, %v; want a refusal saying %q", m, err, c.refused)
				}
				return
			}
			if err != nil {
				t.Fatalf("Detect: %v", err)
			}
			if m.MIME != c.mime || m.Width != c.w || m.Height != c.h || m.Size != int64(len(c.data)) {
				t.Fatalf("Detect = %+v, want %s %dx%d", m, c.mime, c.w, c.h)
			}
			if len(m.ID) != 64 || !ValidID(m.ID) {
				t.Fatalf("id %q is not a sha256", m.ID)
			}
		})
	}
}

func TestRefusalNamesTheFile(t *testing.T) {
	_, err := Detect("Q3 deck.key", "", []byte("PK\x03\x04"))
	if err == nil || !strings.Contains(err.Error(), "Q3 deck.key") {
		t.Fatalf("err = %v, want it to name the file", err)
	}
	_, err = Detect("", "", []byte("PK\x03\x04"))
	if err == nil || !strings.HasPrefix(err.Error(), "Semper cannot send this kind of file") {
		t.Fatalf("err = %v", err)
	}
}

func TestCleanName(t *testing.T) {
	cases := map[string]string{
		"Screenshot.png":                "Screenshot.png",
		"/Users/me/secret/plan.md":      "plan.md",
		`C:\Users\me\plan.md`:           "plan.md",
		"a\x00b\nc.txt":                 "abc.txt",
		"  spaced  .png ":               "spaced  .png",
		"..":                            "",
		strings.Repeat("x", 300) + ".p": strings.Repeat("x", 200),
	}
	for in, want := range cases {
		if got := CleanName(in); got != want {
			t.Errorf("CleanName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStorePutReadAndModes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "attachments")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	data := pngBytes(t, 4, 4)
	m, err := s.Put("shot.png", "image/png", data)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.Put("other name.png", "", data)
	if err != nil || again.ID != m.ID {
		t.Fatalf("same bytes twice: %+v %v, want the same id %s", again, err, m.ID)
	}
	got, meta, err := s.Read(m.ID)
	if err != nil || !bytes.Equal(got, data) || meta != m {
		t.Fatalf("Read = %d bytes %+v %v", len(got), meta, err)
	}
	if !s.Has(m.ID) || s.Has(strings.Repeat("a", 64)) {
		t.Fatal("Has is wrong")
	}
	st, err := os.Stat(dir)
	if err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("folder mode = %v, %v; want 0700", st.Mode().Perm(), err)
	}
	for _, f := range []string{m.ID, m.ID + ".json"} {
		st, err := os.Stat(filepath.Join(dir, f))
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %v, %v; want 0600", f, st.Mode().Perm(), err)
		}
	}
	if _, _, err := s.Read("../../etc/passwd"); err == nil {
		t.Fatal("Read took a path")
	}
	if _, _, err := s.Read(strings.Repeat("b", 64)); !errors.Is(err, ErrNotKept) {
		t.Fatalf("missing id: %v, want ErrNotKept", err)
	}
}

func TestSweepKeepsWhatIsStillNeeded(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return now }
	old, _ := s.Put("old.txt", "", []byte("old"))
	queued, _ := s.Put("queued.txt", "", []byte("queued"))
	fresh, _ := s.Put("fresh.txt", "", []byte("fresh"))
	past := now.Add(-Keep - time.Hour)
	for _, id := range []string{old.ID, queued.ID} {
		for _, f := range []string{id, id + ".json"} {
			if err := os.Chtimes(filepath.Join(dir, f), past, past); err != nil {
				t.Fatal(err)
			}
		}
	}
	os.WriteFile(filepath.Join(dir, ".put-123"), []byte("half written"), 0o600)
	os.Chtimes(filepath.Join(dir, ".put-123"), past, past)

	n, err := s.Sweep(func(id string) bool { return id == queued.ID })
	if err != nil || n != 1 {
		t.Fatalf("Sweep = %d, %v; want 1 removed", n, err)
	}
	if s.Has(old.ID) || !s.Has(queued.ID) || !s.Has(fresh.ID) {
		t.Fatalf("after sweep: old %v queued %v fresh %v", s.Has(old.ID), s.Has(queued.ID), s.Has(fresh.ID))
	}
	if _, err := os.Stat(filepath.Join(dir, ".put-123")); !os.IsNotExist(err) {
		t.Fatal("a half-written file older than a day stayed")
	}
	// Touch keeps a file another Keep from now.
	s.now = func() time.Time { return now.Add(Keep) }
	s.Touch(fresh.ID)
	s.now = func() time.Time { return now.Add(2*Keep - time.Hour) }
	if n, _ := s.Sweep(nil); n != 1 || !s.Has(fresh.ID) {
		t.Fatalf("touched file swept, or queued not: n=%d", n)
	}
}

func TestSize(t *testing.T) {
	cases := map[int64]string{12: "12 bytes", 2048: "2 KB", 3_500_000: "3.3 MB", 4 << 20: "4 MB", MaxBytes: "20 MB", MaxBytes + 1: "20 MB", 31 << 20: "31 MB"}
	for n, want := range cases {
		if got := Size(n); got != want {
			t.Errorf("Size(%d) = %q, want %q", n, got, want)
		}
	}
}
