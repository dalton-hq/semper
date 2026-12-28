package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/acme/autocert"
)

func TestParse(t *testing.T) {
	none := func(string) string { return "" }
	s, err := parse([]string{"-domain", "Relay.Example.", "-abuse", "abuse@relay.example"}, none, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if s.Domain != "relay.example" || s.Listen != ":443" || s.HTTP != ":80" || s.ACME != autocert.DefaultACMEDirectory || s.Denylist == "" || s.Certs == "" {
		t.Errorf("settings %+v", s)
	}
	env := map[string]string{"SEMPER_RELAY_DOMAIN": "relay.example.org", "SEMPER_RELAY_ABUSE": "abuse@example.org", "SEMPER_RELAY_LISTEN": ":8443"}
	s, err = parse(nil, func(k string) string { return env[k] }, io.Discard)
	if err != nil || s.Domain != "relay.example.org" || s.Listen != ":8443" {
		t.Errorf("from the environment: %+v %v", s, err)
	}
	for _, args := range [][]string{
		{"-abuse", "abuse@relay.example"},
		{"-domain", "relay.example"},
		{"-domain", "relay.example", "-abuse", "nobody"},
		{"-domain", "not a domain", "-abuse", "abuse@relay.example"},
		{"-domain", "relay.example", "-abuse", "abuse@relay.example", "-acme", "http://acme.test/"},
	} {
		if _, err := parse(args, none, io.Discard); err == nil {
			t.Errorf("%s: no error", strings.Join(args, " "))
		}
	}
}

// The deploy kit runs this command as the code says: go.mod's Go, the
// flags' own environment variables, the default folders, and docker
// compose, never docker-compose.
func TestTheDeployKitMatchesTheCode(t *testing.T) {
	read := func(name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("..", "..", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	gomod := read("go.mod")
	goVersion := ""
	for _, l := range strings.Split(gomod, "\n") {
		if v, ok := strings.CutPrefix(l, "go "); ok {
			goVersion = strings.TrimSpace(v)
		}
	}
	docker := read("deploy/relay/Dockerfile")
	if !strings.Contains(docker, "FROM golang:"+goVersion+" ") {
		t.Errorf("the Dockerfile does not build with go.mod's Go %s", goVersion)
	}
	compose := read("deploy/relay/compose.yaml")
	readme := read("deploy/relay/README.md")
	env := read("deploy/relay/.env.example")
	s, err := parse([]string{"-domain", "relay.example", "-abuse", "abuse@relay.example"}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"SEMPER_RELAY_DOMAIN", "SEMPER_RELAY_ABUSE", "SEMPER_RELAY_ACME"} {
		if !strings.Contains(compose, v+":") || !strings.Contains(env, v+"=") {
			t.Errorf("%s is not set by compose.yaml and .env.example", v)
		}
	}
	for _, v := range []string{"SEMPER_RELAY_DOMAIN", "SEMPER_RELAY_ABUSE", "SEMPER_RELAY_ACME", "SEMPER_RELAY_LISTEN", "SEMPER_RELAY_HTTP", "SEMPER_RELAY_CERTS", "SEMPER_RELAY_DENYLIST"} {
		if !strings.Contains(readme, "`"+v+"`") {
			t.Errorf("the README's table does not name %s", v)
		}
		probe := map[string]string{"SEMPER_RELAY_DOMAIN": "relay.example.org", "SEMPER_RELAY_ABUSE": "abuse@example.org", v: map[string]string{
			"SEMPER_RELAY_DOMAIN": "relay.example.org", "SEMPER_RELAY_ABUSE": "abuse@example.org", "SEMPER_RELAY_ACME": "https://acme.example.org/dir",
			"SEMPER_RELAY_LISTEN": ":1", "SEMPER_RELAY_HTTP": ":2", "SEMPER_RELAY_CERTS": "/c", "SEMPER_RELAY_DENYLIST": "/d"}[v]}
		got, err := parse(nil, func(k string) string { return probe[k] }, io.Discard)
		if err != nil {
			t.Fatalf("%s: %v", v, err)
		}
		if !strings.Contains(fmt.Sprintf("%+v", got), probe[v]) {
			t.Errorf("the command does not read %s", v)
		}
	}
	// The folders compose.yaml mounts are the command's defaults.
	if !strings.Contains(compose, ":"+s.Certs) || !strings.Contains(compose, ":"+filepath.Dir(s.Denylist)+":ro") ||
		!strings.Contains(docker, s.Certs[1:]) || !strings.Contains(docker, filepath.Dir(s.Denylist)[1:]) {
		t.Errorf("compose.yaml and the Dockerfile do not mount %s and %s", s.Certs, s.Denylist)
	}
	if _, err := os.Stat(filepath.Join("..", "..", "deploy", "relay", "conf", filepath.Base(s.Denylist))); err != nil {
		t.Errorf("conf/ has no %s: %v", filepath.Base(s.Denylist), err)
	}
	for name, text := range map[string]string{"compose.yaml": compose, "README.md": readme, "Dockerfile": docker} {
		if strings.Contains(text, "docker-compose") {
			t.Errorf("%s says docker-compose: use docker compose", name)
		}
	}
	if !strings.Contains(env, "acme-staging-v02") {
		t.Error(".env.example does not start on Let's Encrypt's staging directory")
	}
}
