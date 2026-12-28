package main

import (
	"bytes"
	"context"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/lab"
	"github.com/dalton-hq/semper/internal/suggest"
)

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestTheLabToolSaysHowToUseIt(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(context.Background(), nil, envOf(nil), &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "usage: semper-lab up|test|show|down") {
		t.Errorf("no command = %d %q", code, errOut.String())
	}
	errOut.Reset()
	home := t.TempDir()
	if code := run(context.Background(), []string{"sideways", "-home", filepath.Join(home, "lab")}, envOf(map[string]string{"HOME": home}), &out, &errOut); code != 1 ||
		!strings.Contains(errOut.String(), "unknown command sideways") {
		t.Errorf("an unknown command = %d %q", code, errOut.String())
	}
}

// TestTheLabNeverTouchesTheRealHome: up, test and down all refuse the real
// Semper's home, and anything inside it, before they do anything.
func TestTheLabNeverTouchesTheRealHome(t *testing.T) {
	user := t.TempDir()
	real := filepath.Join(user, ".semper")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(real, "semper.db")
	if err := os.WriteFile(keep, []byte("the owner's data"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"up", "test", "down"} {
		for _, home := range []string{real, filepath.Join(real, "lab"), user, filepath.Join(user, ".orus")} {
			var out, errOut bytes.Buffer
			code := run(context.Background(), []string{cmd, "-home", home, "-semper", "/nonexistent"}, envOf(map[string]string{"HOME": user}), &out, &errOut)
			if code == 0 {
				t.Errorf("%s -home %s went ahead", cmd, home)
			}
			if cmd != "test" && !strings.Contains(errOut.String(), "SEMPER_HOME") {
				t.Errorf("%s -home %s = %q, want the home guard", cmd, home, errOut.String())
			}
		}
	}
	if b, err := os.ReadFile(keep); err != nil || string(b) != "the owner's data" {
		t.Fatalf("the real home was touched: %q %v", b, err)
	}
}

func TestTheLabLeavesAForeignFolderAlone(t *testing.T) {
	user := t.TempDir()
	home := filepath.Join(user, "notes")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(home, "todo.txt")
	if err := os.WriteFile(keep, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"up", "down"} {
		var out, errOut bytes.Buffer
		if code := run(context.Background(), []string{cmd, "-home", home, "-semper", "/nonexistent"}, envOf(map[string]string{"HOME": user}), &out, &errOut); code == 0 ||
			!strings.Contains(errOut.String(), "not a lab") {
			t.Errorf("%s on a folder with files = %d %q", cmd, code, errOut.String())
		}
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("the folder's file is gone: %v", err)
	}
}

func TestTheLabTestNeedsALab(t *testing.T) {
	user := t.TempDir()
	var out, errOut bytes.Buffer
	code := run(context.Background(), []string{"test", "-home", filepath.Join(user, ".semper-lab")}, envOf(map[string]string{"HOME": user}), &out, &errOut)
	if code != 1 || !strings.Contains(errOut.String(), "Run make lab first") {
		t.Errorf("test with no lab = %d %q", code, errOut.String())
	}
}

// TestDownDeletesOnlyTheLabsKeychainService: never the real Semper's
// service, nor a former name, nor anything not semper@<home>.
func TestDownDeletesOnlyTheLabsKeychainService(t *testing.T) {
	for _, svc := range []string{"semper", "orus", "", "semper-lab", "other@/x", "semperx@/x"} { // rename:keep
		called := false
		_, err := deleteKeychain(context.Background(), svc, "darwin", func(context.Context, string, ...string) error {
			called = true
			return nil
		})
		if err == nil || called {
			t.Errorf("deleteKeychain(%q) = %v, called %v; want refused before any call", svc, err, called)
		}
	}

	var calls [][]string
	left := 3
	n, err := deleteKeychain(context.Background(), "semper@/Users/a/.semper-lab", "darwin", func(_ context.Context, name string, args ...string) error {
		calls = append(calls, append([]string{name}, args...))
		if left == 0 {
			return errors.New("not found")
		}
		left--
		return nil
	})
	if err != nil || n != 3 || len(calls) != 4 {
		t.Fatalf("darwin = %d %v after %d calls", n, err, len(calls))
	}
	want := []string{"security", "delete-generic-password", "-s", "semper@/Users/a/.semper-lab"}
	if !slices.Equal(calls[0], want) {
		t.Errorf("call = %v, want %v", calls[0], want)
	}

	calls = nil
	if _, err := deleteKeychain(context.Background(), "semper@/home/a/.semper-lab", "linux", func(_ context.Context, name string, args ...string) error {
		calls = append(calls, append([]string{name}, args...))
		return nil
	}); err != nil || len(calls) != 1 || !slices.Equal(calls[0], []string{"secret-tool", "clear", "service", "semper@/home/a/.semper-lab"}) {
		t.Errorf("linux = %v %v", calls, err)
	}
	if _, err := deleteKeychain(context.Background(), "semper@C:/lab", "windows", nil); err == nil {
		t.Error("windows should say to delete by hand")
	}
}

func TestDownStopsOnlyTheLabsSemper(t *testing.T) {
	for cmd, want := range map[string]bool{
		"/repo/bin/semper serve --provider mock --scenario lab --port 17724 --device-port 17726":  true,
		"/repo/bin/semper serve --provider mock --scenario show --port 17724 --device-port 17726": true,
		"/Applications/Semper.app/Contents/MacOS/semper serve":                                    false,
		"bin/semper serve --provider mock --scenario demo":                                        false,
		"vim --scenario lab": false,
	} {
		if got := isLabSemper(cmd); got != want {
			t.Errorf("isLabSemper(%q) = %v", cmd, got)
		}
	}
}

// TestTheLabSemperGetsOnlyTheLabsSwitches: no send switch from the shell
// reaches the lab's Semper, and its home and lab switch are the lab's.
func TestTheLabSemperGetsOnlyTheLabsSwitches(t *testing.T) {
	t.Setenv("SEMPER_ALLOW_SEND", "1")
	t.Setenv("SEMPER_DEV_SEND_BOTS", "grokbot:x")
	t.Setenv("SEMPER_HOME", "/Users/a/.semper")
	t.Setenv("SEMPER_LAB", "/elsewhere")
	l := &labRun{home: "/Users/a/.semper-lab"}
	env := l.semperEnv()
	got := map[string][]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		got[k] = append(got[k], v)
	}
	for _, k := range []string{"SEMPER_ALLOW_SEND", "SEMPER_DEV_SEND_BOTS"} {
		if len(got[k]) > 0 {
			t.Errorf("%s reached the lab's Semper", k)
		}
	}
	if !slices.Equal(got["SEMPER_HOME"], []string{l.home}) || !slices.Equal(got["SEMPER_LAB"], []string{l.home}) {
		t.Errorf("home %v, lab %v", got["SEMPER_HOME"], got["SEMPER_LAB"])
	}
	if np := got["NO_PROXY"]; len(np) != 1 || !strings.Contains(np[0], "."+relayDomain) {
		t.Errorf("NO_PROXY = %v", np)
	}
}

func TestTheLabNeverUsesTheRealPorts(t *testing.T) {
	for _, p := range []int{appPort, doorPort, devicePort, hooksPort} {
		if p >= 7724 && p <= 7727 {
			t.Errorf("port %d is the real Semper's", p)
		}
	}
}

func TestPebbleChecksOnTheChallengePortsARealAuthorityUses(t *testing.T) {
	c := pebbleConfig().(map[string]any)["pebble"].(map[string]any)
	if c["tlsPort"] != 443 || c["httpPort"] != 80 {
		t.Errorf("ports = %v %v", c["tlsPort"], c["httpPort"])
	}
	if c["certificate"] != "/lab/pebble/cert.pem" || c["privateKey"] != "/lab/pebble/key.pem" {
		t.Errorf("certificate = %v %v", c["certificate"], c["privateKey"])
	}
}

func TestAReportLineAStep(t *testing.T) {
	var out bytes.Buffer
	r := &report{out: &out}
	if !r.check("one", func() (string, error) { return "it went", nil }) {
		t.Error("a passing step said it failed")
	}
	if r.check("two", func() (string, error) { return "", errors.New("it did not") }) {
		t.Error("a failing step said it passed")
	}
	r.skipped("three", "not local")
	want := "pass  one: it went\nfail  two: it did not\nskip  three: not local\n"
	if out.String() != want || r.pass != 1 || r.fail != 1 || r.skip != 1 {
		t.Errorf("report = %q %d %d %d", out.String(), r.pass, r.fail, r.skip)
	}
}

// TestTheMailServerKeepsOnlyAHash: the account file holds a salted SHA-512
// that checks against the password, never the password itself.
func TestTheMailServerKeepsOnlyAHash(t *testing.T) {
	home := t.TempDir()
	for _, d := range []string{"config", "tls"} {
		if err := os.MkdirAll(filepath.Join(home, "mail", d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	ca, err := lab.NewCA("test root", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	l := &labRun{home: home}
	const pw = "a-lab-password-0123456789"
	if err := l.writeMail(time.Now(), ca, labSecrets{MailPassword: pw}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(home, "mail", "config", "postfix-accounts.cf"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), pw) {
		t.Fatal("the account file holds the password")
	}
	login, hash, ok := strings.Cut(strings.TrimSpace(string(b)), "|")
	if !ok || login != mailAddress || !strings.HasPrefix(hash, "{SSHA512}") {
		t.Fatalf("account = %q", b)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(hash, "{SSHA512}"))
	if err != nil || len(raw) != sha512.Size+16 {
		t.Fatalf("hash = %d bytes, %v", len(raw), err)
	}
	sum := sha512.Sum512(append([]byte(pw), raw[sha512.Size:]...))
	if !bytes.Equal(sum[:], raw[:sha512.Size]) {
		t.Error("the hash does not check against the password")
	}
	if other, _ := ssha512(pw); other == hash {
		t.Error("two hashes of one password are the same: no salt")
	}
	certPEM, err := os.ReadFile(filepath.Join(home, "mail", "tls", "cert.pem"))
	if err != nil {
		t.Fatal(err)
	}
	blk, _ := pem.Decode(certPEM)
	cert, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca.Cert())
	if _, err := cert.Verify(x509.VerifyOptions{Roots: pool, DNSName: imapHost}); err != nil {
		t.Errorf("the mail certificate does not check for %s: %v", imapHost, err)
	}
}

// TestTheLabsSuggestionsFitTheTool: planner's tasks are what semper_suggest
// keeps, and the step finds a suggestion by its agent and title.
func TestTheLabsSuggestionsFitTheTool(t *testing.T) {
	if len(labTasks) == 0 || len(labTasks) > suggest.MaxTasks {
		t.Fatalf("%d tasks, want 1 to %d", len(labTasks), suggest.MaxTasks)
	}
	for _, task := range labTasks {
		if task["title"] == "" || len([]rune(task["title"])) > suggest.MaxTitle || len([]rune(task["why"])) > suggest.MaxWhy {
			t.Errorf("task %v does not fit semper_suggest", task)
		}
	}
	list := []*semperv1.Suggestion{{BotKey: "hermes:planner", Title: "Book the review room"}, {BotKey: labBotKey, Title: "Book the review room", Id: "sug_1"}}
	if s := suggestionOf(list, labBotKey, "Book the review room"); s == nil || s.Id != "sug_1" {
		t.Errorf("suggestionOf = %v, want planner's own", s)
	}
	if s := suggestionOf(list, labBotKey, "Nothing"); s != nil {
		t.Errorf("suggestionOf = %v, want none", s)
	}
}
