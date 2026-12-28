package provider

import (
	"strings"
	"testing"

	"github.com/dalton-hq/semper/internal/attach"
	"github.com/dalton-hq/semper/internal/fact"
)

func TestAttachLimitsCheck(t *testing.T) {
	claude := AttachLimits{Name: "Claude", Types: []string{attach.PNG, attach.JPEG, attach.GIF, attach.WebP, attach.PDF, attach.Text},
		MaxFiles: 10, MaxImageBytes: 3_932_160, MaxFileBytes: 10 << 20, MaxTotalBytes: 20 << 20}
	hermes := AttachLimits{Name: "Hermes", WhyNot: "Hermes takes text only through its API."}
	small := AttachLimits{Name: "small:4b", Types: []string{attach.PNG, attach.Text}, MaxTextBytes: 100 << 10, MaxImageSide: 8000, WhyNot: "Paste the words."}
	png := func(name string, size int64) fact.Attachment {
		return fact.Attachment{ID: "x", Name: name, MIME: attach.PNG, Size: size}
	}
	cases := []struct {
		name   string
		l      AttachLimits
		files  []fact.Attachment
		refuse string
	}{
		{name: "none is always fine", l: hermes},
		{name: "text only", l: hermes, files: []fact.Attachment{png("a.png", 10)}, refuse: "Hermes takes text only through its API."},
		{name: "fits", l: claude, files: []fact.Attachment{png("a.png", 1000), {Name: "r.pdf", MIME: attach.PDF, Size: 9 << 20}}},
		{name: "too many", l: claude, files: make11(), refuse: "Claude takes at most 10 files with one message."},
		{name: "type", l: claude, files: []fact.Attachment{{Name: "plan.md", MIME: attach.Markdown, Size: 3}}, refuse: "Claude cannot take plan.md. It takes images, PDFs and text files (.txt)."},
		{name: "image too large", l: claude, files: []fact.Attachment{png("big.png", 5<<20)}, refuse: "big.png is 5 MB; Claude takes images up to 3.8 MB."},
		{name: "pasted image too large", l: claude, files: []fact.Attachment{png("", 5<<20)}, refuse: "This image is 5 MB; Claude takes images up to 3.8 MB."},
		{name: "file too large", l: claude, files: []fact.Attachment{{Name: "r.pdf", MIME: attach.PDF, Size: 11 << 20}}, refuse: "r.pdf is 11 MB; Claude takes files up to 10 MB."},
		{name: "keeps a name as it is", l: claude, files: []fact.Attachment{{Name: "Plan.md", MIME: attach.Markdown, Size: 3}}, refuse: "Claude cannot take Plan.md. It takes images, PDFs and text files (.txt)."},
		{name: "type, with what works", l: small, files: []fact.Attachment{{Name: "r.pdf", MIME: attach.PDF, Size: 3}}, refuse: "small:4b cannot take r.pdf. Paste the words."},
		{name: "text too large", l: small, files: []fact.Attachment{{Name: "a.log", MIME: attach.Text, Size: 200 << 10}}, refuse: "a.log is 200 KB; small:4b takes text files up to 100 KB."},
		{name: "image too wide", l: small, files: []fact.Attachment{{Name: "a.png", MIME: attach.PNG, Size: 9, Width: 9000, Height: 20}}, refuse: "a.png is 9000 by 20 pixels; small:4b takes images up to 8000 on a side."},
		{name: "total", l: claude, files: []fact.Attachment{{Name: "a.pdf", MIME: attach.PDF, Size: 9 << 20}, {Name: "b.pdf", MIME: attach.PDF, Size: 9 << 20},
			{Name: "c.pdf", MIME: attach.PDF, Size: 9 << 20}}, refuse: "These files add up to 27 MB; Claude takes up to 20 MB with one message."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.l.Check(c.files)
			if c.refuse == "" {
				if err != nil {
					t.Fatalf("Check: %v", err)
				}
				return
			}
			if err == nil || err.Error() != c.refuse {
				t.Fatalf("Check = %v, want %q", err, c.refuse)
			}
		})
	}
}

func make11() []fact.Attachment {
	out := make([]fact.Attachment, 11)
	for i := range out {
		out[i] = fact.Attachment{MIME: attach.PNG, Size: 1}
	}
	return out
}

func TestAttachLimitsTakes(t *testing.T) {
	l := AttachLimits{Types: []string{attach.PNG}}
	if !l.Images() || l.Files() || !l.Takes(attach.PNG) || l.Takes(attach.PDF) {
		t.Fatalf("%+v: images %v files %v", l, l.Images(), l.Files())
	}
	if (AttachLimits{}).Images() {
		t.Fatal("zero limits take images")
	}
}

func TestAttachmentNeverPrintsItsBytes(t *testing.T) {
	a := Attachment{Attachment: fact.Attachment{ID: "abc", MIME: attach.Text}, Data: []byte("secret words in a file")}
	if s := a.String(); strings.Contains(s, "secret") {
		t.Fatalf("String = %q", s)
	}
}
