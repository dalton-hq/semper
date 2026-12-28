package secrets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

const token = "gw-tok-4f9a2c1b7e3d5a6b8c9d0e1f2a3b4c5d"

// tokenValuer hides the token behind slog.LogValuer.
type tokenValuer struct{}

func (tokenValuer) LogValue() slog.Value { return slog.StringValue("lazy " + token) }

func newJSONLogger(reg *Registry) (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	inner := slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})
	return slog.New(Redact(inner, reg)), &buf
}

func newTextLogger(reg *Registry) (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	inner := slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})
	return slog.New(Redact(inner, reg)), &buf
}

// TestSecurityRedactNeverLeaksAKnownToken is the T0.2 acceptance test: a request
// carrying a registered token is logged at every level, in every shape we use,
// and the token never reaches the output.
func TestSecurityRedactNeverLeaksAKnownToken(t *testing.T) {
	loggers := map[string]func(*Registry) (*slog.Logger, *bytes.Buffer){
		"json": newJSONLogger,
		"text": newTextLogger,
	}
	levels := []slog.Level{slog.LevelDebug, slog.LevelInfo, slog.LevelWarn, slog.LevelError}

	for name, newLogger := range loggers {
		t.Run(name, func(t *testing.T) {
			reg := NewRegistry()
			reg.Add(token)
			log, buf := newLogger(reg)

			req, err := http.NewRequest(http.MethodPost, "https://gateway.example.com/v1/agents?token="+token, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Cookie", "session="+token)

			withToken := log.With("pre", "attached "+token).WithGroup("call").With("again", token)

			for _, lvl := range levels {
				ctx := context.Background()
				log.Log(ctx, lvl, "calling with "+token)
				log.Log(ctx, lvl, "request", "req", req)
				log.Log(ctx, lvl, "headers", "headers", req.Header)
				log.Log(ctx, lvl, "url", "url", req.URL, "raw", req.URL.String())
				log.Log(ctx, lvl, "error", "err", fmt.Errorf("gateway said no: %w", errors.New("bad token "+token)))
				log.Log(ctx, lvl, "group", slog.Group("auth", slog.String("value", token)))
				log.Log(ctx, lvl, "valuer", "v", tokenValuer{})
				log.Log(ctx, lvl, "bytes", "body", []byte(`{"token":"`+token+`"}`))
				withToken.Log(ctx, lvl, "with attrs", "more", token)
			}

			out := buf.String()
			if strings.Contains(out, token) {
				t.Fatalf("token leaked into %s logs:\n%s", name, out)
			}
			if !strings.Contains(out, Redacted) {
				t.Fatalf("expected %q in the output, got:\n%s", Redacted, out)
			}
			if got := strings.Count(out, "\n"); got != 9*len(levels) {
				t.Errorf("got %d log lines, want %d: records were dropped", got, 9*len(levels))
			}
		})
	}
}

func TestSecurityRedactAttrsAttachedBeforeTheTokenWasKnown(t *testing.T) {
	reg := NewRegistry()
	log, buf := newJSONLogger(reg)

	early := log.With("cred", token).WithGroup("g").With("nested", token)
	reg.Add(token) // learned after the logger was built

	early.Info("later")
	if strings.Contains(buf.String(), token) {
		t.Fatalf("token leaked through an attr attached before it was registered:\n%s", buf)
	}
}

func TestSecurityRedactSensitiveKeysWithoutRegistration(t *testing.T) {
	keys := []string{"authorization", "Authorization", "cookie", "Set-Cookie"}
	for _, key := range keys {
		t.Run(key, func(t *testing.T) {
			log, buf := newJSONLogger(NewRegistry())
			log.Info("m", key, "unregistered-secret-value")

			got := decodeLine(t, buf.Bytes())[key]
			if got != Redacted {
				t.Errorf("%s = %v, want %q", key, got, Redacted)
			}
		})
	}
}

func TestSecurityRedactSensitiveHeadersInHeaderMaps(t *testing.T) {
	h := http.Header{}
	h.Set("Authorization", "Bearer unregistered-1")
	h.Set("Set-Cookie", "s=unregistered-2")
	h.Set("Content-Type", "application/json")

	log, buf := newJSONLogger(NewRegistry())
	log.Info("m", "headers", h)

	out := buf.String()
	for _, leak := range []string{"unregistered-1", "unregistered-2"} {
		if strings.Contains(out, leak) {
			t.Errorf("%s leaked: %s", leak, out)
		}
	}
	if !strings.Contains(out, "application/json") {
		t.Errorf("non-sensitive header was hidden: %s", out)
	}
}

func TestSecurityRedactBearerTokensInFreeText(t *testing.T) {
	tests := []struct{ in, want string }{
		{"Authorization: Bearer abc.DEF-123_x~y+z/=", "Authorization: Bearer " + Redacted},
		{"sent bearer xyz then stopped", "sent bearer " + Redacted + " then stopped"},
		{"no secret here", "no secret here"},
	}
	for _, tt := range tests {
		log, buf := newJSONLogger(NewRegistry())
		log.Info(tt.in)
		if got := decodeLine(t, buf.Bytes())["msg"]; got != tt.want {
			t.Errorf("msg = %q, want %q", got, tt.want)
		}
	}
}

func TestRedactKeepsOrdinaryValues(t *testing.T) {
	reg := NewRegistry()
	reg.Add(token)
	log, buf := newJSONLogger(reg)

	log.Info("polled", "bot", "a1b2c3", "entries", 42, "gap", false)

	line := decodeLine(t, buf.Bytes())
	want := map[string]any{"msg": "polled", "bot": "a1b2c3", "entries": float64(42), "gap": false}
	for k, v := range want {
		if line[k] != v {
			t.Errorf("%s = %#v, want %#v", k, line[k], v)
		}
	}
}

func TestRegistryIgnoresEmptyValues(t *testing.T) {
	reg := NewRegistry()
	reg.Add("")
	if got := reg.Scrub("abc"); got != "abc" {
		t.Errorf("Scrub(%q) = %q after adding an empty secret, want it unchanged", "abc", got)
	}
}

func TestRegistryScrubsEveryRegisteredValue(t *testing.T) {
	reg := NewRegistry()
	reg.Add("first-secret", "second-secret")
	got := reg.Scrub("a first-secret b second-secret c first-secret")
	want := "a [redacted] b [redacted] c [redacted]"
	if got != want {
		t.Errorf("Scrub = %q, want %q", got, want)
	}
}

func decodeLine(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(b), &m); err != nil {
		t.Fatalf("decode %q: %v", b, err)
	}
	return m
}
