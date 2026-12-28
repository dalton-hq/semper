package cli

import (
	"reflect"
	"testing"
)

func TestBrowserCommandPerOS(t *testing.T) {
	const link = "http://127.0.0.1:7724/auth?code=abc&next=%2F"
	tests := []struct {
		goos, name string
		args       []string
	}{
		{"darwin", "open", []string{link}},
		{"linux", "xdg-open", []string{link}},
		// Not cmd /c start: cmd would cut the link at the &.
		{"windows", "rundll32", []string{"url.dll,FileProtocolHandler", link}},
	}
	for _, tt := range tests {
		t.Run(tt.goos, func(t *testing.T) {
			name, args := browserCommand(tt.goos, link)
			if name != tt.name || !reflect.DeepEqual(args, tt.args) {
				t.Errorf("browserCommand(%q) = %q %q, want %q %q", tt.goos, name, args, tt.name, tt.args)
			}
		})
	}
}
