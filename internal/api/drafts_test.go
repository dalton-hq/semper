package api

import (
	"strings"
	"testing"
)

// Addresses in an edited draft are checked before it is sent.
func TestIsEmailAddress(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"dana.lee@example.org", true},
		{"a+tag@sub.example.co.uk", true},
		{"ríobhín@example.ie", true},
		{"user@bücher.de", true},
		{"user@xn--bcher-kva.de", true},
		{"user@example.xn--p1ai", true},
		{"dana@", false},
		{"@example.com", false},
		{"dana", false},
		{"dana@example", false},                       // one label
		{"dana@example.c", false},                     // a one-letter ending
		{"dana@example.123", false},                   // a number for an ending
		{"dana@-example.com", false},                  // a label starts with a hyphen
		{"dana@example-.com", false},                  // or ends with one
		{"dana@exa mple.com", false},                  // a space
		{"da na@example.com", false},                  // a space before the @
		{"Dana <dana@example.com>", false},            // a name with it
		{"dana@@example.com", false},                  // two @
		{"dana@example..com", false},                  // an empty label
		{"dana\u200e@example.com", false},             // a direction mark
		{"dana\u0007@example.com", false},             // a control character
		{"\u00a0dana@example.com", false},             // a no-break space
		{strings.Repeat("a", 250) + "@ab.com", false}, // longer than 254
	}
	for _, tt := range tests {
		if got := isEmailAddress(tt.in); got != tt.want {
			t.Errorf("isEmailAddress(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}
