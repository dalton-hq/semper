package fact

import (
	"unicode"
	"unicode/utf8"
)

// Hidden reports characters nobody sees on screen, so that what the person
// approves is what is sent: control characters, a carriage return, zero-width
// and format characters, blanks that are no space, tags and rare variation
// selectors. What real text needs stays: the joiners and the selector inside
// emoji and some scripts, and direction marks, but one at a time. In a row
// they could spell something out.
func Hidden(s string) bool {
	if !utf8.ValidString(s) {
		return true
	}
	var last rune // the character before, when it is one of those that may stay
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
			last = 0
		case r >= 0x200C && r <= 0x200F, r == 0x061C, r >= 0xFE00 && r <= 0xFE0F:
			if last != 0 && (last != 0xFE0F || r != 0x200D) { // a heart, its color, a joiner: one emoji
				return true
			}
			last = r
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r) && !unicode.Is(unicode.Prepended_Concatenation_Mark, r),
			unicode.Is(unicode.Zl, r), unicode.Is(unicode.Zp, r), unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r),
			unicode.Is(unicode.Variation_Selector, r), r == 0x2800:
			return true
		default:
			last = 0
		}
	}
	return false
}
