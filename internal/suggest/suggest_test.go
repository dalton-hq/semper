package suggest

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func TestReadFindsTasksInOddReplies(t *testing.T) {
	long := strings.Repeat("a", 130)
	longWhy := strings.Repeat("b", 300)
	tests := []struct {
		name  string
		reply string
		want  []Task
	}{
		{"plain lines", "Suggested: Write the launch post - The draft is half done\nSuggested: Fix the flaky test - It failed twice today",
			[]Task{{"Write the launch post", "The draft is half done"}, {"Fix the flaky test", "It failed twice today"}}},
		{"bullets", "Here are a few:\n- Suggested: Update the docs - They still say v0.1\n* Suggested: Reply to Dana - She asked yesterday\n• Suggested: Close old issues - 12 are stale\n+ Suggested: Tag a release - main is green",
			[]Task{{"Update the docs", "They still say v0.1"}, {"Reply to Dana", "She asked yesterday"}, {"Close old issues", "12 are stale"}, {"Tag a release", "main is green"}}},
		{"numbering", "1. Suggested: First - one\n2) Suggested: Second - two\n(3) Suggested: Third - three",
			[]Task{{"First", "one"}, {"Second", "two"}, {"Third", "three"}}},
		{"markdown", "**Suggested:** Write tests - **coverage** dropped\n__Suggested__: Rename the flag - it confuses people\n> Suggested: `semper lab` docs - nobody wrote them\n### Suggested: Plan Q1 - it is December",
			[]Task{{"Write tests", "coverage dropped"}, {"Rename the flag", "it confuses people"}, {"semper lab docs", "nobody wrote them"}, {"Plan Q1", "it is December"}}},
		{"dashes and no why", "Suggested: Ship it – en dash\nSuggested: Ship more — em dash\nSuggested: Just a title\nSuggested: Re-run the e2e-tests - flaky",
			[]Task{{"Ship it", "en dash"}, {"Ship more", "em dash"}, {"Just a title", ""}, {"Re-run the e2e-tests", "flaky"}}},
		{"label case and spaces", "  suggested:   lower case   -   fine  \nSUGGESTED: Upper - fine too",
			[]Task{{"lower case", "fine"}, {"Upper", "fine too"}}},
		{"other languages", "Suggested: לכתוב את הפוסט - הטיוטה מוכנה\nSuggested: Escribir las pruebas - faltan muchas\nSuggested: テストを書く - 足りない",
			[]Task{{"לכתוב את הפוסט", "הטיוטה מוכנה"}, {"Escribir las pruebas", "faltan muchas"}, {"テストを書く", "足りない"}}},
		{"a reply in another language without the label", "Sugerido: Escribir las pruebas - faltan muchas\nהצעה: לכתוב פוסט", nil},
		{"extra text around", "Sure! I looked at the channel.\n\nSuggested: Triage inbox - 40 unread\n\nLet me know which one you want. I suggested: nothing else.",
			[]Task{{"Triage inbox", "40 unread"}}},
		{"more than five", "Suggested: One - 1\nSuggested: Two - 2\nSuggested: Three - 3\nSuggested: Four - 4\nSuggested: Five - 5\nSuggested: Six - 6\nSuggested: Seven - 7",
			[]Task{{"One", "1"}, {"Two", "2"}, {"Three", "3"}, {"Four", "4"}, {"Five", "5"}}},
		{"the same title twice", "Suggested: Fix CI - red\nSuggested:  fix  ci. - still red\nSuggested: Other - x",
			[]Task{{"Fix CI", "red"}, {"Other", "x"}}},
		{"code blocks are skipped", "```\nSuggested: <title> - <why>\n```\n~~~text\nSuggested: Not this - no\n~~~\nSuggested: This one - yes",
			[]Task{{"This one", "yes"}}},
		{"empty titles are skipped", "Suggested:\nSuggested:  - only a why\nSuggested: ** ** - bold nothing\nSuggested: Real - yes",
			[]Task{{"Real", "yes"}}},
		{"long words are cut", "Suggested: " + long + " - " + longWhy,
			[]Task{{strings.Repeat("a", MaxTitle-1) + "…", strings.Repeat("b", MaxWhy-1) + "…"}}},
		{"control characters and escapes are removed", "Suggested: Clean\x1b[31m up\x07 - now\x00",
			[]Task{{"Clean up", "now"}}},
		{"the prompt's own placeholder is not a task", "Suggested: <title> - <why>", nil},
		{"windows line ends", "Suggested: A - a\r\nSuggested: B - b\r\n", []Task{{"A", "a"}, {"B", "b"}}},
		{"nothing", "I would rather not say.", nil},
		{"empty", "", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Read(tc.reply)
			if len(got) == 0 && len(tc.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Read(%q)\n got %q\nwant %q", tc.reply, got, tc.want)
			}
		})
	}
}

func TestKeyIgnoresCaseSpacesAndAFinalStop(t *testing.T) {
	for _, pair := range [][2]string{{"Fix CI", " fix  ci. "}, {"Write the post", "WRITE THE POST"}, {"Ship it!", "ship it!"}} {
		if Key(pair[0]) != Key(pair[1]) {
			t.Errorf("Key(%q) = %q, Key(%q) = %q: want the same", pair[0], Key(pair[0]), pair[1], Key(pair[1]))
		}
	}
	if Key("Fix CI") == Key("Fix CD") {
		t.Error("different titles have the same key")
	}
}

func TestPromptForEachKindEndsWithItsLine(t *testing.T) {
	if !strings.HasPrefix(Prompt(true), Ask) || !strings.HasSuffix(Prompt(true), ToolLine) {
		t.Errorf("Prompt(true) = %q", Prompt(true))
	}
	if !strings.HasPrefix(Prompt(false), Ask) || !strings.HasSuffix(Prompt(false), FormatLine) {
		t.Errorf("Prompt(false) = %q", Prompt(false))
	}
	// The format line the prompt asks for is one the reader reads.
	if got := Read("Suggested: Write the post - it is due"); len(got) != 1 {
		t.Fatalf("the reader does not read the prompt's own format: %v", got)
	}
}

func TestStartText(t *testing.T) {
	if got, want := StartText("Write the post", "The draft is half done"), "Go ahead with this task: Write the post. The draft is half done"; got != want {
		t.Errorf("StartText = %q, want %q", got, want)
	}
	if got, want := StartText("Write the post.", ""), "Go ahead with this task: Write the post."; got != want {
		t.Errorf("StartText with no why = %q, want %q", got, want)
	}
}

// The web app builds the same words (web/src/lib/suggest.ts); its test reads
// this file, so the two never drift apart.
func TestWordsGolden(t *testing.T) {
	got, err := json.MarshalIndent(map[string]string{
		"ask": Ask, "toolLine": ToolLine, "formatLine": FormatLine, "promptTool": Prompt(true), "promptFormat": Prompt(false),
		"startPrefix": StartPrefix, "startExample": StartText("Write the post", "The draft is half done"),
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("..", "..", "testdata", "golden", "suggest", "words.json")
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update)", err)
	}
	if string(got) != string(want) {
		t.Errorf("words changed: run go test ./internal/suggest -update, then update web/src/lib/suggest.ts\n got %s\nwant %s", got, want)
	}
}
