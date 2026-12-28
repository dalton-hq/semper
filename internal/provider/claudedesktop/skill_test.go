package claudedesktop

import "testing"

func TestParseSkill(t *testing.T) {
	for _, tt := range []struct {
		name, in                 string
		wantName, wantDesc, body string
	}{
		{"plain", "---\nname: daily-review\ndescription: Review yesterday's commits\n---\nLook at every commit since yesterday.\n",
			"daily-review", "Review yesterday's commits", "Look at every commit since yesterday."},
		{"quoted values and extra keys", "---\nname: \"Morning brief\"\ndescription: 'Calendar: and inbox'\nmodel: opus\n---\n\nSummarize my day.\n",
			"Morning brief", "Calendar: and inbox", "Summarize my day."},
		{"a folded description", "---\nname: audit\ndescription: >\n  Check the\n  dependencies\n---\nRun npm audit.",
			"audit", "Check the dependencies", "Run npm audit."},
		{"no frontmatter", "Just a prompt.", "", "", "Just a prompt."},
		{"an unclosed frontmatter is all body", "---\nname: x\nRun it.", "", "", "---\nname: x\nRun it."},
		{"windows line ends", "---\r\nname: w\r\n---\r\nDo it.\r\n", "w", "", "Do it."},
	} {
		s := parseSkill([]byte(tt.in))
		if s.Name != tt.wantName || s.Description != tt.wantDesc || s.Prompt != tt.body {
			t.Errorf("%s: got %+v", tt.name, s)
		}
	}
}
