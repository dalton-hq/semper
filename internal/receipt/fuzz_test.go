package receipt

import (
	"bytes"
	"encoding/json"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

// The DESIGN 6.1 rules, written again as regexps so the fuzz check does not
// reuse the parser's own code.
var (
	slugRule = regexp.MustCompile(`^[a-z0-9-]{1,48}$`)
	kindRule = regexp.MustCompile(`^[a-z_]{1,32}$`)
)

func FuzzParse(f *testing.F) {
	seeds := []string{
		"",
		"Done.",
		block(designExample),
		block(okJSON),
		"Done.\n\n" + block(okJSON) + "\n",
		"SEMPER-RECEIPT " + okJSON,
		"A\r\nSEMPER-RECEIPT " + okJSON + "\r\nB",
		block(okJSON) + "\n" + block(withSummary("partial", "Second")),
		"````markdown\n" + block(okJSON) + "\n````",
		"~~~semper-receipt\n" + okJSON,
		"   ```semper-receipt json\n" + okJSON + "\n   ````",
		block(`{"v":1,"status":"blocked","summary":"Stuck","needs":"Which one?","duty":"a-1"}`),
		block(`{"v":1,"status":"ok","summary":"Done","artifacts":[{"kind":"doc","url":"javascript:alert(1)"}]}`),
		block(`{"v":1,"status":"ok","summary":"Done","artifacts":[{"kind":"doc","url":"https://x.io","title":"<b>"}]}`),
		block(`{"v":1.0}`),
		block("{\"v\":1,\"status\":\"ok\",\"summary\":\"\xff\"}"),
		block(paddedJSON(8193)),
		"```semper-receipt",
		"SEMPER-RECEIPT ",
		"\x00\xff```semper-receipt\n\n```\n\n\n",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, text string) {
		r := Parse(text)

		switch {
		case !r.Found:
			if r.Receipt != nil || r.ParseError != "" {
				t.Fatalf("nothing found, but receipt %s and error %q", show(r.Receipt), r.ParseError)
			}
			if r.Text != text {
				t.Fatalf("nothing found, but the text changed: %q -> %q", text, r.Text)
			}
		case r.Receipt != nil:
			if r.ParseError != "" {
				t.Fatalf("both a receipt and an error %q", r.ParseError)
			}
			if problem := breaksARule(r.Receipt); problem != "" {
				t.Fatalf("receipt %s breaks a rule: %s", show(r.Receipt), problem)
			}
			checkRoundTrip(t, r.Receipt)
		default:
			if !strings.HasPrefix(r.ParseError, "receipt unreadable: ") {
				t.Fatalf("found a block with no receipt, error = %q", r.ParseError)
			}
		}

		if again := Parse(r.Text); again.Found {
			t.Fatalf("the display text still holds a receipt: %q", r.Text)
		}
	})
}

// breaksARule checks a parsed receipt against DESIGN 6.1 and returns the
// first rule it breaks, or "".
func breaksARule(r *Receipt) string {
	switch {
	case r.V != 1:
		return "v"
	case r.Status != "ok" && r.Status != "partial" && r.Status != "failed" && r.Status != "blocked":
		return "status"
	case !utf8.ValidString(r.Summary) || utf8.RuneCountInString(r.Summary) < 1 || utf8.RuneCountInString(r.Summary) > 280:
		return "summary"
	case r.Duty != nil && !slugRule.MatchString(*r.Duty):
		return "duty"
	case len(r.Artifacts) > 20:
		return "artifacts"
	case r.Needs != nil && (!utf8.ValidString(*r.Needs) || utf8.RuneCountInString(*r.Needs) > 500):
		return "needs"
	}
	for _, a := range r.Artifacts {
		if !kindRule.MatchString(a.Kind) {
			return "kind"
		}
		u, err := url.Parse(a.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "url"
		}
	}
	return ""
}

// checkRoundTrip encodes a receipt and parses it again: the JSON form of
// Receipt is the wire format.
func checkRoundTrip(t *testing.T, r *Receipt) {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(r); err != nil {
		t.Fatalf("encode: %v", err)
	}
	if buf.Len() > 8192 {
		return // re-encoding can grow it (nulls, U+FFFD); the cap is on what the bot sent
	}
	again := Parse(block(buf.String()))
	if !reflect.DeepEqual(again.Receipt, r) {
		t.Fatalf("round trip: %s -> %s (error %q)", show(r), show(again.Receipt), again.ParseError)
	}
}
