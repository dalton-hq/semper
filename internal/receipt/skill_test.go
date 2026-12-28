package receipt

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"
)

// skillSHA256 pins skill.md. Changing the skill changes what every bot is
// taught and the hash InstallReceiptSkill checks: update this on purpose.
const skillSHA256 = "06f9bf2b3b7189943adbe8c1bd325d44a81810408a8637f33b91abda97e03715"

func TestSkillIsTheDesignText(t *testing.T) {
	s := Skill()
	if !strings.HasPrefix(s, "# Run receipt\n\nAt the end of every run,") {
		t.Errorf("skill starts with %q, want the DESIGN 6.2 heading", s[:min(len(s), 40)])
	}
	if !strings.HasSuffix(s, "- One receipt per run.\n") {
		t.Errorf("skill does not end with the last DESIGN 6.2 rule")
	}
	if got := SkillSHA256(); got != skillSHA256 {
		t.Errorf("SkillSHA256 = %s, want %s", got, skillSHA256)
	}
	sum := sha256.Sum256([]byte(s))
	if got := hex.EncodeToString(sum[:]); got != SkillSHA256() {
		t.Errorf("SkillSHA256 = %s, but the skill text hashes to %s", SkillSHA256(), got)
	}
}

// TestSkillExampleParses fills the skill's template the way a bot would and
// checks the parser reads it: the skill and the parser teach the same format.
func TestSkillExampleParses(t *testing.T) {
	kinds := []string{"github_pr", "linkedin_post", "doc", "issue", "email", "other"}
	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			filled := strings.NewReplacer(
				`"<duty id>"`, `"blog-daily"`,
				`<one sentence, under 280 characters>`, `Wrote a post`,
				`<github_pr|linkedin_post|doc|issue|email|other>`, kind,
				`<https url>`, `https://github.com/org/site/pull/142`,
				`<short title>`, `A post`,
			).Replace(Skill())

			got := Parse(filled)
			want := &Receipt{
				V: 1, Status: StatusOK, Summary: "Wrote a post", Duty: ptr("blog-daily"),
				Artifacts: []Artifact{{Kind: kind, URL: "https://github.com/org/site/pull/142", Title: "A post"}},
			}
			if !reflect.DeepEqual(got.Receipt, want) {
				t.Fatalf("receipt = %s, error %q; want %s", show(got.Receipt), got.ParseError, show(want))
			}
			if strings.Contains(got.Text, "semper-receipt\n") || !strings.Contains(got.Text, "Rules:") {
				t.Errorf("text should keep the skill but drop its example block:\n%s", got.Text)
			}
		})
	}

	t.Run("duty null", func(t *testing.T) {
		filled := strings.NewReplacer(
			`"<duty id>"`, `null`,
			`<one sentence, under 280 characters>`, `Wrote a post`,
			`<github_pr|linkedin_post|doc|issue|email|other>`, `doc`,
			`<https url>`, `https://docs.example.com/d/1`,
			`<short title>`, `Notes`,
		).Replace(Skill())
		got := Parse(filled)
		if got.Receipt == nil || got.Receipt.Duty != nil {
			t.Errorf("receipt = %s, error %q; want a receipt with no duty", show(got.Receipt), got.ParseError)
		}
	})
}

func TestInstructionLine(t *testing.T) {
	tests := []struct {
		duty string
		want string
	}{
		{"blog-daily", "End every run with the Run receipt skill. Your duty id is blog-daily."},
		{"<duty-id>", "End every run with the Run receipt skill. Your duty id is <duty-id>."},
		{"", "End every run with the Run receipt skill."},
	}
	for _, tt := range tests {
		if got := InstructionLine(tt.duty); got != tt.want {
			t.Errorf("InstructionLine(%q) = %q, want %q", tt.duty, got, tt.want)
		}
	}
}
