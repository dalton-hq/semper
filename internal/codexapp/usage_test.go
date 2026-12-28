package codexapp_test

import (
	"os"
	"regexp"
	"testing"

	"github.com/dalton-hq/semper/internal/codexapp"
)

// Every request in the code is declared for Settings, Usage, and the other way
// round (DECISIONS 183).
func TestEveryRequestIsDeclared(t *testing.T) {
	declared := map[string]bool{}
	for _, c := range codexapp.Calls {
		declared[c.Key] = false
	}
	for _, file := range []string{"client.go", "session.go"} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`c\.Call\(ctx, "([^"]+)"`).FindAllStringSubmatch(string(b), -1) {
			if _, ok := declared[m[1]]; !ok {
				t.Errorf("%s is not declared", m[1])
			}
			declared[m[1]] = true
		}
	}
	for k, used := range declared {
		if !used {
			t.Errorf("%s is declared and never made", k)
		}
	}
}
