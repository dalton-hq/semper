package fact

import "testing"

func TestHidden(t *testing.T) {
	t.Parallel()
	for what, s := range map[string]string{
		"zero width space": "a\u200bb", "right to left override": "a\u202eb", "tag": "a\U000E0041b", "variation selector 17": "a\U000E0100b",
		"soft hyphen": "a\u00adb", "Hangul filler": "a\u3164b", "half width filler": "a\uffa0b", "carriage return": "safe\rrm -rf", "null": "a\x00b",
		"grapheme joiner": "a\u034fb", "line separator": "a\u2028b", "annotation": "a\ufff9b", "bits in joiners": "a\u200c\u200d\u200cb", "bits in selectors": "a\ufe00\ufe01\ufe02b",
		"not text": "a\xffb",
	} {
		if !Hidden(s) {
			t.Errorf("%s passes", what)
		}
	}
	for what, s := range map[string]string{
		"plain": "One\n\ttwo, café, 日本語", "an emoji in parts": "👩\u200d💻 and ❤\ufe0f\u200d🔥 and ☎\ufe0f", "Persian": "می\u200cخواهم", "a direction mark": "(שלום)\u200f!", "Hindi": "क्\u200dष",
	} {
		if Hidden(s) {
			t.Errorf("%s is refused", what)
		}
	}
}
