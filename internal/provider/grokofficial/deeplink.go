package grokofficial

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Grok Bot's documented deep link (https://docs.x.ai/grok-bot/deep-links,
// DECISIONS 182): grokbot://app/v1/prompt?id=<agent id>&text=<message>
// opens the agent's chat in the Grok Bot app with the text in its message
// box, only if the box is empty, and never sends it: the person presses Send
// there. It is the official way for another app to hand Grok Bot a message,
// so it is what "Open in Grok Bot" uses in official mode. Semper builds the link
// exactly as the page's own builder does, and always names the agent: the
// documented fallback without an id (the person's primary Bot) could reach
// the wrong one. Without text the link opens the agent's chat with nothing
// filled in. The web app builds the same links (web/src/lib/deeplinks.ts);
// testdata/deeplinks/grokbot.json holds the vectors both are tested against.

const (
	// MaxLinkText is the most text the link takes, in UTF-16 code units as
	// the documentation's builder counts them: an emoji counts as two.
	MaxLinkText = 1000
	// MaxLinkLength is the longest link the documentation's builder makes.
	MaxLinkLength = 2048

	linkRoute = "grokbot://app/v1/prompt"
)

// LinkRoute is the documented link's route, without its query: what the
// page counts each opening under in Settings, Usage (DECISIONS 183).
const LinkRoute = linkRoute

var (
	ErrLinkAgentID     = errors.New("not a Grok Bot agent id")
	ErrLinkEmptyText   = errors.New("there is nothing to fill in")
	ErrLinkTextTooLong = fmt.Errorf("longer than the %d characters Grok Bot's link takes", MaxLinkText)
	ErrLinkTooLong     = fmt.Errorf("the link would be longer than the %d characters Grok Bot's link builder allows", MaxLinkLength)
)

// agentIDPattern is the agent ids the documentation's builder takes.
var agentIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// AgentLink opens an agent's chat in the Grok Bot app with nothing filled in.
func AgentLink(agentID string) (string, error) { return PromptLink(agentID, "") }

// PromptLink is the link that opens an agent's chat in the Grok Bot app with
// text in its message box, for the person to send there. Empty text is the
// agent's chat alone. It refuses an id the documentation would not take,
// text with nothing but spaces, text longer than MaxLinkText once cleaned
// (LinkText), and a link longer than MaxLinkLength.
func PromptLink(agentID, text string) (string, error) {
	if !agentIDPattern.MatchString(agentID) {
		return "", fmt.Errorf("%q: %w", agentID, ErrLinkAgentID)
	}
	link := linkRoute + "?id=" + encodeURIComponent(agentID)
	if text == "" {
		return link, nil
	}
	t := LinkText(text)
	switch n := utf16Len(t); {
	case strings.TrimFunc(t, jsSpace) == "":
		return "", ErrLinkEmptyText
	case n > MaxLinkText:
		return "", fmt.Errorf("%d characters: %w", n, ErrLinkTextTooLong)
	}
	link += "&text=" + encodeURIComponent(t)
	if len(link) > MaxLinkLength {
		return "", fmt.Errorf("%d characters: %w", len(link), ErrLinkTooLong)
	}
	return link, nil
}

// LinkText is text as Grok Bot fills it in from a link: each control
// character (line breaks and tabs too) becomes a space, as the
// documentation's builder does, and anything that is not UTF-8 becomes U+FFFD.
func LinkText(text string) string {
	return strings.Map(func(r rune) rune {
		if r <= 0x1f || (r >= 0x7f && r <= 0x9f) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(text, "\uFFFD"))
}

// utf16Len is the length JavaScript gives a string.
func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// jsSpace is JavaScript's \s: Unicode's spaces and U+FEFF.
func jsSpace(r rune) bool { return unicode.IsSpace(r) || r == 0xFEFF }

// encodeURIComponent escapes as JavaScript's encodeURIComponent: every byte
// of the UTF-8 form but A-Z a-z 0-9 - _ . ! ~ * ' ( ), upper-case hex.
func encodeURIComponent(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < utf8.RuneSelf && (c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.IndexByte("-_.!~*'()", c) >= 0) {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}
