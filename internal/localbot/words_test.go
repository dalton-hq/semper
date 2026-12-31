package localbot

import (
	"fmt"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/official"
)

func TestAnAnswerReadsAsItWasSaid(t *testing.T) {
	long := strings.Repeat("word ", 40) + "ends here. " + strings.Repeat("more ", 40) + "and stops."
	for _, c := range []struct{ name, said, summary, details string }{
		{"one line", "All good.", "All good.", ""},
		{"a first line and the rest", "Here is the plan:\n\n1. Sleep\n2. Ship", "Here is the plan:", "1. Sleep\n2. Ship"},
		{"a long first line is cut at a sentence", long + "\nend", strings.Repeat("word ", 40) + "ends here.", strings.Repeat("more ", 40) + "and stops.\n\nend"},
		{"one with no sentence is whole below", strings.Repeat("a", 300), strings.Repeat("a", 279) + "…", strings.Repeat("a", 300)},
	} {
		if s, d := answerParts(c.said); s != c.summary || d != c.details {
			t.Errorf("%s: %q, %q", c.name, s, d)
		}
	}
	if _, d := answerParts("Plan:\n" + strings.Repeat("line\n", 3000)); runes(d) != 6000 {
		t.Errorf("details of %d characters", runes(d))
	}
}

func TestOutputIsTheEndAndWholeLines(t *testing.T) {
	if got := tailOf("one\ntwo\nthree", 100); got != "one\ntwo\nthree" {
		t.Errorf("%q", got)
	}
	if got := tailOf("first line\nsecond line\nthird", 14); got != "…\nthird" {
		t.Errorf("%q", got)
	}
	for in, want := range map[string]string{"a\nb\n\n": "b", "done\n------\n": "done", "": "", "\n \n": ""} {
		if got := lastLine(in); got != want {
			t.Errorf("lastLine(%q) = %q", in, got)
		}
	}
	tl := &tail{max: 10}
	for range 100 {
		_, _ = tl.Write([]byte("0123456"))
	}
	if got := tl.String(); got != "4560123456" {
		t.Errorf("tail = %q", got)
	}
	// A line that is cut could be a secret with its name cut off.
	tl = &tail{max: 24}
	_, _ = tl.Write([]byte("copied\nDB_PASSWORD=hunter2\nshipped it all\n"))
	if got := tl.String(); got != "shipped it all\n" {
		t.Errorf("tail = %q", got)
	}
}

func TestTimesInWords(t *testing.T) {
	for d, want := range map[time.Duration]string{0: "less than a second", time.Second: "1 second", 59 * time.Second: "59 seconds",
		time.Minute: "1 minute", 59 * time.Minute: "59 minutes", time.Hour: "1 hour", 125 * time.Minute: "2 h 5 min", 24 * time.Hour: "24 hours"} {
		if got := took(d); got != want {
			t.Errorf("took(%v) = %q, want %q", d, got, want)
		}
	}
	for cmd, want := range map[string]string{"./backup.sh": "backup", "/usr/bin/rsync -a x y": "rsync", ".hidden": ".hidden",
		"python3 -u /srv/daily-report.py --all": "daily-report", "/bin/bash ./tidy.sh": "tidy", "node jobs/mail.js": "mail",
		"sh -c x.sh": "", "python3.12 -c print": "", "node": "",
		// No word of a command that can hold a password (DECISIONS 357).
		"env DB_PASSWORD=hunter2 ./backup.sh": "backup", "/usr/bin/env -i -u HOME A=b python3 daily.py": "daily", "env A=b": "",
		"bash -lc PGPASSWORD=hunter2": "", "bash -ec hunter2": "", "bash -s hunter2": "", "perl -E hunter2": "", "perl -w -l tidy.pl": "tidy", "ruby -I hunter2 a.rb": "", "python3 -I -E daily.py": "daily", "bash -eu -o pipefail ./tidy.sh": "tidy",
		"node --eval hunter2": "", "node --env-file=.env app.js": "app", "php -r hunter2": "", "perl -pe hunter2": "", "ruby -e hunter2": "",
		"python3 -m http.server 8000": "http-server", "python3 - hunter2": "", "PGPASSWORD=hunter2": "", "powershell -File weekly.ps1": "weekly",
		"bash A=hunter2": "", "curl": "curl"} {
		if got := commandName(strings.Fields(cmd)); got != want {
			t.Errorf("commandName(%q) = %q", cmd, got)
		}
	}
}

func TestACommandReadsTheWordsAndTheChat(t *testing.T) {
	msg := Item{Item: official.Item{Kind: "message", Text: "And now?"}}
	ans := Item{Item: official.Item{Kind: "answer", Question: "Ship it?", Text: "Yes"}}
	if got := input([]Item{msg}, nil); got != "And now?\n" {
		t.Errorf("%q", got)
	}
	if got := input([]Item{ans, msg}, nil); got != "Your question: Ship it?\nMy answer: Yes\n\nAnd now?\n" {
		t.Errorf("%q", got)
	}
	if got := input([]Item{msg}, []official.Line{{From: "you", Text: "Hi"}, {From: "bot", Text: "Hello"}}); got != "Our chat so far:\n\nMe: Hi\n\nYou: Hello\n\nMy new message:\n\nAnd now?\n" {
		t.Errorf("%q", got)
	}
}

// A command that starts for a yes reads what the yes was for, whole, with
// what the bot put there as a quote.
func TestACommandReadsWhatWasApproved(t *testing.T) {
	yes := Item{Item: official.Item{Kind: "answer", Decision: "approved", Question: "Send the invoice", Details: "To: dana@example.com\n\nHi Dana", Text: "I approved this in Semper: “Send the invoice”. Do exactly that, as written in details, once."}}
	want := "Your question: Send the invoice\nMy answer: I approved this in Semper: “Send the invoice”. Do exactly that, as written in details, once.\nDetails:\n> To: dana@example.com\n> \n> Hi Dana\n"
	if got := input([]Item{yes}, nil); got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestAWholeLineAsOneWordHasNoName(t *testing.T) {
	for _, c := range [][]string{{"PGPASSWORD=hunter2 pg_dump"}, {"mysqldump -phunter2"}, {"./backup.sh --password hunter2"}, {"bash", "-c", "PGPASSWORD=hunter2 pg_dump"}, {"bash", "backup hunter2"}, nil} {
		if got := commandName(c); got != "" && got != "backup" || strings.Contains(got, "hunter2") {
			t.Errorf("commandName(%q) = %q", c, got)
		}
	}
	if got := startWhy(fmt.Errorf("fork/exec PGPASSWORD=hunter2: %w", syscall.ENOENT)); got != "no such file or directory." {
		t.Errorf("why = %q", got)
	}
}
