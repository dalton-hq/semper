package fact

import (
	"reflect"
	"strings"
	"testing"
)

func TestLinks(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []Link
	}{
		{
			name: "bare links, once each, without trailing punctuation",
			in:   "see https://a.example/x, and http://b.example/y. again https://a.example/x",
			want: []Link{
				{URL: "https://a.example/x", Context: "see a.example/x, and b.example/y. again a.example/x"},
				{URL: "http://b.example/y", Context: "see a.example/x, and b.example/y. again a.example/x"},
			},
		},
		{
			name: "a markdown link's words are its title, and its line is its context",
			in: "**Needs your reply**\n" +
				"1. **P1 Acme Ventures:** Dana asked [whether Thursday at 11:00 works](https://mail.google.com/mail/u/0/#all/1a03) and waits.",
			want: []Link{{
				URL:     "https://mail.google.com/mail/u/0/#all/1a03",
				Title:   "whether Thursday at 11:00 works",
				Context: "P1 Acme Ventures: Dana asked whether Thursday at 11:00 works and waits.",
			}},
		},
		{
			name: "formatting in the words goes",
			in:   "Opened [**`OOMKilled` triage**](https://github.com/org/site/pull/142)",
			want: []Link{{URL: "https://github.com/org/site/pull/142", Title: "OOMKilled triage", Context: "Opened OOMKilled triage"}},
		},
		{
			name: "words that are only the address are no title",
			in:   "[https://github.com/org/site](https://github.com/org/site) and [github.com/org/x](https://github.com/org/x)",
			want: []Link{
				{URL: "https://github.com/org/site", Context: "github.com/org/site and github.com/org/x"},
				{URL: "https://github.com/org/x", Context: "github.com/org/site and github.com/org/x"},
			},
		},
		{
			name: "an autolink and a link with a title attribute",
			in:   "<https://a.example/x> and [the doc](https://b.example/d \"Doc\")",
			want: []Link{
				{URL: "https://a.example/x", Context: "a.example/x and the doc"},
				{URL: "https://b.example/d", Title: "the doc", Context: "a.example/x and the doc"},
			},
		},
		{
			name: "parentheses inside an address",
			in:   "[Rust](https://en.wikipedia.org/wiki/Rust_(programming_language)) is it",
			want: []Link{{URL: "https://en.wikipedia.org/wiki/Rust_(programming_language)", Title: "Rust", Context: "Rust is it"}},
		},
		{
			name: "a backtick or emphasis after a bare address is not part of it",
			in:   "Set `http://localhost:3000/callback` and **https://a.example/b**",
			want: []Link{
				{URL: "http://localhost:3000/callback", Context: "Set localhost:3000/callback and a.example/b"},
				{URL: "https://a.example/b", Context: "Set localhost:3000/callback and a.example/b"},
			},
		},
		{
			name: "the same address bare first and with words later takes the words",
			in:   "https://linear.app/t/issue/SEM-41\n- [SEM-41](https://linear.app/t/issue/SEM-41) moved to Done",
			want: []Link{{URL: "https://linear.app/t/issue/SEM-41", Title: "SEM-41", Context: "SEM-41 moved to Done"}},
		},
		{
			name: "a line that looks like it holds a secret is no context",
			in:   "Use token: ghp_abcdefghijklmnopqrstuvwxyz0123 at [the settings](https://github.com/settings/tokens)",
			want: []Link{{URL: "https://github.com/settings/tokens", Title: "the settings"}},
		},
		{
			name: "no links",
			in:   "Nothing here. [not a link](ftp://a.example/x)",
			want: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Links(tt.in); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Links(%q)\n got %+v\nwant %+v", tt.in, got, tt.want)
			}
		})
	}
}

// TestLinksContextIsShortAroundTheLink: a long paragraph keeps the words
// around its link, cut at words, so a search on them finds it.
func TestLinksContextIsShortAroundTheLink(t *testing.T) {
	long := strings.Repeat("filler words go here ", 30)
	got := Links(long + "then [the issue](https://linear.app/t/issue/A-1) about pricing. " + long)
	if len(got) != 1 {
		t.Fatalf("links = %+v", got)
	}
	c := got[0].Context
	if n := len([]rune(c)); n > MaxLinkContext+2 {
		t.Errorf("context is %d runes, want at most %d and the two ellipses", n, MaxLinkContext)
	}
	if !strings.Contains(c, "then the issue about pricing.") || !strings.HasPrefix(c, "…") || !strings.HasSuffix(c, "…") {
		t.Errorf("context = %q, want the words around the link, cut at both ends", c)
	}
}

func TestLinkTitleIsShort(t *testing.T) {
	got := Links("[" + strings.Repeat("word ", 100) + "](https://a.example/x)")
	if len(got) != 1 || len([]rune(got[0].Title)) > MaxLinkTitle+1 || !strings.HasSuffix(got[0].Title, "…") {
		t.Errorf("title = %q, want at most %d runes and an ellipsis", got[0].Title, MaxLinkTitle)
	}
}

func TestLinkURLs(t *testing.T) {
	if got := LinkURLs([]Link{{URL: "https://a"}, {URL: "https://b"}}); !reflect.DeepEqual(got, []string{"https://a", "https://b"}) {
		t.Errorf("LinkURLs = %v", got)
	}
}
