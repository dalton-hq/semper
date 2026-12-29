package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"google.golang.org/protobuf/encoding/protojson"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/usage"
)

// The spellchecker's line is true of the desktop app as it is: its window
// turns the spellchecker on, and nothing points the download elsewhere. When
// either changes, this fails until Spellcheck says what the app does.
func TestSpellcheckIsTheDesktopApps(t *testing.T) {
	main, err := os.ReadFile("../../apps/desktop/src/main.ts")
	if err != nil {
		t.Fatal(err)
	}
	src := string(main)
	if !strings.Contains(src, "spellcheck: true") {
		t.Error("the desktop app no longer turns the spellchecker on: change Spellcheck")
	}
	if strings.Contains(src, "setSpellCheckerDictionaryDownloadURL") || strings.Contains(src, "setSpellCheckerEnabled") {
		t.Error("the desktop app changes the spellchecker's download: change Spellcheck")
	}
	tool := Spellcheck()
	if err := tool.Check(); err != nil {
		t.Fatal(err)
	}
	if !tool.DesktopOnly || len(tool.OS) != 2 {
		t.Errorf("the spellchecker downloads on Windows and Linux, in the desktop app only: %+v", tool)
	}
	for _, c := range tool.Reads {
		if !c.Uncounted {
			t.Errorf("%s: Electron's request is not counted by Semper", c.Key)
		}
	}
}

// The app's update is true of the desktop app as it is (DECISIONS 406): where
// it may ask, what it says of itself, and that nothing installs without a
// click. When one of them changes, this fails until AppUpdate says so.
func TestAppUpdateIsTheDesktopApps(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile("../../apps/desktop/src/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	rules, engine := read("update.ts"), read("updater.ts")
	for _, want := range []string{`"/dalton-hq/semper/releases"`, `u.hostname === "github.com"`, `".githubusercontent.com"`, "\"User-Agent\": `semper/${version}`"} {
		if !strings.Contains(rules, want) {
			t.Errorf("update.ts no longer has %s: change AppUpdate", want)
		}
	}
	for _, want := range []string{"autoInstallOnAppQuit = false", "autoDownload = false"} {
		if !strings.Contains(engine, want) {
			t.Errorf("updater.ts no longer has %s: change AppUpdate", want)
		}
	}
	for goos, cache := range map[string]string{"darwin": "~/Library/Caches/", "windows": "~/AppData/Local/", "linux": "~/.cache/"} {
		tool := AppUpdate(goos, "0.1.0")
		if err := tool.Check(); err != nil {
			t.Fatal(err)
		}
		if !tool.DesktopOnly || len(tool.Hosts) != 2 || tool.Identity[0].Value != "semper/0.1.0" || !strings.HasPrefix(tool.Files[0].Path, cache) {
			t.Errorf("%s: %+v", goos, tool)
		}
		for _, c := range tool.Reads {
			if !c.Uncounted {
				t.Errorf("%s: the app's request is not counted by the daemon", c.Key)
			}
		}
	}
}

func TestThisComputerNamesTheServerAndTheSocket(t *testing.T) {
	tool := ThisComputer(7724)
	if err := tool.Check(); err != nil {
		t.Fatal(err)
	}
	if len(tool.Inbound) != 2 || tool.Inbound[0].Address != "127.0.0.1:7724" || !strings.HasSuffix(tool.Inbound[1].Address, ".sock") {
		t.Errorf("inbound %+v", tool.Inbound)
	}
	for _, f := range tool.Files {
		if !strings.HasPrefix(f.Path, "~/.semper") || !f.Kept {
			t.Errorf("%+v is not in Semper's folder", f)
		}
	}
}

// The mock daemon reads Hermes and Claude through the same clients
// as the real one. Every call they make must be one the page describes: a
// call that lands in "Not described yet" here is a declaration to write.
func TestEveryCallTheDemoMakesIsDescribed(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h, hm, err := NewHermesMock(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(hm.Close)
	r := start(t, shortDir(t), func(o *Options) {
		o.Demo = true
		o.Providers = append(o.Providers, ProviderSpec{Provider: h, CredentialSource: "mock", Address: hm.URL()})
	})
	client := apiClient(r, signIn(t, r))
	deadline := time.Now().Add(20 * time.Second)
	for {
		res, err := client.GetUsage(context.Background(), connect.NewRequest(&semperv1.GetUsageRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		u := res.Msg
		if !u.Demo || len(u.Tools) != len(UsageTools("darwin", "arm64", "dev", 7724, 0, "")) {
			t.Fatalf("demo %v, %d tools", u.Demo, len(u.Tools))
		}
		for _, c := range u.Undescribed {
			if c.Tool == "hermes" || c.Tool == "claude" || c.Tool == usage.Unnamed {
				t.Fatalf("%s made %s, which no declaration names", c.Tool, c.Key)
			}
		}
		read := map[string]bool{}
		for _, tool := range u.Tools {
			read[tool.Id] = tool.Active && tool.Calls > 0
		}
		if read["hermes"] && read["claude"] {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("after 20 s: read %v, want Hermes and Claude active and counted", read)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

var update = flag.Bool("update", false, "rewrite golden files")

// TestUsageListsPlatformsInConnectionsOrder: the agent platforms come in
// Connections' order (DECISIONS 280): Grok Bot, Hermes, Claude Duet and OpenAI dots first, then the platforms the page
// folds under More platforms while they are not in use.
func TestUsageListsPlatformsInConnectionsOrder(t *testing.T) {
	var got []string
	for _, tool := range UsageTools("darwin", "arm64", "0.1.0", DefaultPort, 0, "") {
		if tool.Section == usage.Platform {
			got = append(got, tool.ID)
		}
	}
	want := "grokbot-official hermes claude-duet openai-dots meta-muse rakazo claude claude-routines claude-desktop mcp-agent"
	if strings.Join(got, " ") != want {
		t.Errorf("platforms = %s, want %s", strings.Join(got, " "), want)
	}
}

// testdata/golden/usage/demo.json is every declaration as the page gets it,
// for the web app's in-page demo, which has no daemon. It must match the code:
// go test ./internal/daemon -run TestUsageGolden -update rewrites it.
func TestUsageGolden(t *testing.T) {
	msg := api.UsageDeclarations(UsageTools("darwin", "arm64", "0.1.0", DefaultPort, 0, ""), "darwin")
	raw, err := protojson.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, raw, "", "  "); err != nil { // protojson's spacing is not stable
		t.Fatal(err)
	}
	buf.WriteByte('\n')
	path := filepath.Join("..", "..", "testdata", "golden", "usage", "demo.json")
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v: run go test ./internal/daemon -run TestUsageGolden -update", err)
	}
	if !bytes.Equal(buf.Bytes(), want) {
		t.Errorf("%s is stale: run go test ./internal/daemon -run TestUsageGolden -update", path)
	}
}
