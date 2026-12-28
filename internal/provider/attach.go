package provider

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dalton-hq/semper/internal/attach"
	"github.com/dalton-hq/semper/internal/fact"
)

// AttachLimits says what a provider's agents take with a message beyond text
// (DECISIONS 133): which of Semper's types, how many and how large. The zero
// value is text only. A provider never takes more than Semper keeps
// (internal/attach).
type AttachLimits struct {
	Name          string   // the provider, in the sentences: "Hermes", "Claude"
	Types         []string // MIME types it takes, from attach.Types
	MaxFiles      int      // per message
	MaxImageBytes int64    // per image
	MaxFileBytes  int64    // per other file
	MaxTextBytes  int64    // per text file, when that is less than MaxFileBytes
	MaxImageSide  int      // the longest side of an image, in pixels; 0: no limit
	MaxTotalBytes int64    // per message
	// WhyNot says why it takes nothing, or not every type, and what works instead.
	WhyNot string
}

// Takes reports whether a type is one it takes.
func (l AttachLimits) Takes(mime string) bool { return slices.Contains(l.Types, mime) }

// Images reports whether it takes any image.
func (l AttachLimits) Images() bool { return slices.ContainsFunc(l.Types, attach.IsImage) }

// Files reports whether it takes anything that is not an image.
func (l AttachLimits) Files() bool {
	return slices.ContainsFunc(l.Types, func(m string) bool { return !attach.IsImage(m) })
}

// Check refuses files the provider cannot take, in one plain sentence.
func (l AttachLimits) Check(files []fact.Attachment) error {
	if len(files) == 0 {
		return nil
	}
	if len(l.Types) == 0 {
		if l.WhyNot != "" {
			return refusal(l.WhyNot)
		}
		return refusal(l.Name + " takes text only.")
	}
	if l.MaxFiles > 0 && len(files) > l.MaxFiles {
		return refusal(fmt.Sprintf("%s takes at most %d files with one message.", l.Name, l.MaxFiles))
	}
	var total int64
	for _, f := range files {
		image := attach.IsImage(f.MIME)
		called := f.Name
		if called == "" {
			called = "This file"
			if image {
				called = "This image"
			}
		}
		if !l.Takes(f.MIME) {
			if f.Name == "" {
				called = strings.ToLower(called[:1]) + called[1:]
			}
			instead := l.WhyNot
			if instead == "" {
				instead = "It takes " + kinds(l.Types) + "."
			}
			return refusal(fmt.Sprintf("%s cannot take %s. %s", l.Name, called, instead))
		}
		switch {
		case image && l.MaxImageBytes > 0 && f.Size > l.MaxImageBytes:
			return refusal(fmt.Sprintf("%s is %s; %s takes images up to %s.", called, attach.Size(f.Size), l.Name, attach.Size(l.MaxImageBytes)))
		case image && l.MaxImageSide > 0 && max(f.Width, f.Height) > l.MaxImageSide:
			return refusal(fmt.Sprintf("%s is %d by %d pixels; %s takes images up to %d on a side.", called, f.Width, f.Height, l.Name, l.MaxImageSide))
		case !image && f.MIME != attach.PDF && l.MaxTextBytes > 0 && f.Size > l.MaxTextBytes:
			return refusal(fmt.Sprintf("%s is %s; %s takes text files up to %s.", called, attach.Size(f.Size), l.Name, attach.Size(l.MaxTextBytes)))
		case !image && l.MaxFileBytes > 0 && f.Size > l.MaxFileBytes:
			return refusal(fmt.Sprintf("%s is %s; %s takes files up to %s.", called, attach.Size(f.Size), l.Name, attach.Size(l.MaxFileBytes)))
		}
		total += f.Size
	}
	if l.MaxTotalBytes > 0 && total > l.MaxTotalBytes {
		return refusal(fmt.Sprintf("These files add up to %s; %s takes up to %s with one message.", attach.Size(total), l.Name, attach.Size(l.MaxTotalBytes)))
	}
	return nil
}

// kinds says a list of types in words: "images, PDFs and text files (.txt, .md)".
func kinds(types []string) string {
	var words, ext []string
	if slices.ContainsFunc(types, attach.IsImage) {
		words = append(words, "images")
	}
	if slices.Contains(types, attach.PDF) {
		words = append(words, "PDFs")
	}
	for _, t := range []struct{ mime, ext string }{{attach.Text, ".txt"}, {attach.Markdown, ".md"}, {attach.CSV, ".csv"}, {attach.JSON, ".json"}} {
		if slices.Contains(types, t.mime) {
			ext = append(ext, t.ext)
		}
	}
	if len(ext) > 0 {
		words = append(words, "text files ("+strings.Join(ext, ", ")+")")
	}
	switch len(words) {
	case 0:
		return "no files"
	case 1:
		return words[0]
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// Words is an error whose text is what the person reads, as written: a
// sentence or a short reason, capitalized as words are. The outbox shows a
// refused send's reason after "Not sent:".
type Words string

func (w Words) Error() string { return string(w) }

func refusal(s string) error { return Words(s) }
