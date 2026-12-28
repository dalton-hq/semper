package fact

import "testing"

func TestPlainLine(t *testing.T) {
	for in, want := range map[string]string{
		"**Got it.** You wrote:":               "Got it. You wrote:",
		"## Done, see [the plan](https://a.b)": "Done, see the plan",
		"- ran `make test`":                    "ran make test",
		"3 * 4 = 12 and snake_case_name":       "3 * 4 = 12 and snake_case_name",
		"plain words":                          "plain words",
	} {
		if got := PlainLine(in); got != want {
			t.Errorf("PlainLine(%q) = %q, want %q", in, got, want)
		}
	}
}
