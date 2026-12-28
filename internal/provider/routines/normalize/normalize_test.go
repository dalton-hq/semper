package normalize

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
)

var update = flag.Bool("update", false, "rewrite golden files")

const (
	fixtures = "../../../../testdata/fixtures/claude-routines/fires.jsonl"
	golden   = "../../../../testdata/golden/claude-routines-normalize/fires.json"
)

var seen = time.Date(2026, 11, 15, 9, 30, 0, 0, time.UTC)

func facts(t *testing.T) map[string]fact.Fact {
	t.Helper()
	out := map[string]fact.Fact{}
	for _, line := range readLines(t, fixtures) {
		f := Entry(json.RawMessage(line), seen)
		out[f.EntryID] = f
	}
	return out
}

func TestFires(t *testing.T) {
	fs := facts(t)
	prompt := fs["n1:prompt"]
	if prompt.Kind != fact.UserMessage || prompt.Role != fact.RoleUser || prompt.Trigger != fact.TriggerUser ||
		prompt.Text != "Sentry alert SEN-4521 fired in prod." || prompt.AtSource != fact.AtEntry || !prompt.At.Equal(time.UnixMilli(1794730500250).UTC()) {
		t.Errorf("prompt = %+v", prompt)
	}
	fired := fs["n1:fired"]
	url := "https://claude.ai/code/session_01HJKLMNOPQRSTUVWXYZ"
	if fired.Kind != fact.BotMessage || fired.Role != fact.RoleBot || len(fired.Links) != 1 || fired.Links[0] != (fact.Link{URL: url, Title: "Claude Code session"}) {
		t.Errorf("fired = %+v", fired)
	}
	for _, want := range []string{"Started a Claude Code session.", "Semper cannot read its output", "[Open in Claude](" + url + ")"} {
		if !strings.Contains(fired.Text, want) {
			t.Errorf("fired text %q lacks %q", fired.Text, want)
		}
	}
	// The prompt is Semper's own record of a start: its id carries the send's
	// nonce, so the run it opens takes the nonce's id (DECISIONS 034).
	if prompt.ClientNonce != "n1" {
		t.Errorf("prompt nonce = %q, want n1", prompt.ClientNonce)
	}
	if fired.ClientNonce != "" {
		t.Errorf("fired nonce = %q, want none: only the prompt is the send", fired.ClientNonce)
	}
	if p := fs["n2:prompt"]; p.Kind != fact.UserMessage || p.Text != "Started the routine with no text." {
		t.Errorf("empty prompt = %+v", p)
	}
	// A session URL that is not on claude.ai is never offered as a link.
	if f := fs["n2:fired"]; len(f.Links) != 0 || strings.Contains(f.Text, "evil.example") || !strings.Contains(f.Text, "session_02") {
		t.Errorf("foreign URL = %+v", f)
	}
	if f := fs["n3:fired"]; f.Kind != fact.BotMessage || !strings.Contains(f.Text, "Claude did not say which session") {
		t.Errorf("no session = %+v", f)
	}
	if f := fs["n4:prompt"]; f.AtSource != fact.AtSeen || f.Text != "old clock" {
		t.Errorf("old clock = %+v", f)
	}
	if f := fs["x1"]; f.Kind != fact.KindUnknown || f.Role != fact.RoleOther {
		t.Errorf("unknown = %+v", f)
	}
	for _, raw := range []string{``, `null`, `[]`, `{"kind":"fired"}`, `{"kind":"prompt","text":42}`} {
		if f := Entry(json.RawMessage(raw), seen); f.Role == "" {
			t.Errorf("%q = %+v", raw, f)
		}
	}
}

// TestGolden compares every fixture's fact with testdata/golden. After an
// intended change, run with -update and read the diff.
func TestGolden(t *testing.T) {
	var out bytes.Buffer
	for _, line := range readLines(t, fixtures) {
		b, err := json.MarshalIndent(Entry(json.RawMessage(line), seen), "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		out.Write(b)
		out.WriteByte('\n')
	}
	if *update {
		if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, out.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden (run with -update to create it): %v", err)
	}
	if !bytes.Equal(out.Bytes(), want) {
		t.Errorf("facts differ from %s; run with -update and read the diff", golden)
	}
}

func FuzzEntry(f *testing.F) {
	data, _ := os.ReadFile(fixtures)
	for _, line := range bytes.Split(data, []byte("\n")) {
		if len(line) > 0 {
			f.Add(line)
		}
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		if fa := Entry(json.RawMessage(raw), seen); fa.Role == "" {
			t.Errorf("empty role for %q", raw)
		}
	})
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" {
			out = append(out, line)
		}
	}
	return out
}
