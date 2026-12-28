package quietlog

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestARepeatedLineIsWrittenAFewTimesAndThenCounted(t *testing.T) {
	var out bytes.Buffer
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	l := New(slog.New(slog.NewTextHandler(&out, nil)), func() time.Time { return now }).With("server", "mcp")
	for range 1000 {
		l.Info("refused", "status", 404)
		l.Debug("below the level: neither written nor counted")
	}
	l.Info("another line")
	if n := strings.Count(out.String(), "msg=refused"); n != PerMinute {
		t.Errorf("wrote the line %d times, want %d", n, PerMinute)
	}
	if !strings.Contains(out.String(), `msg="another line" server=mcp`) {
		t.Errorf("another message has its own count: %s", out.String())
	}
	out.Reset()
	now = now.Add(time.Minute)
	l.Info("refused")
	l.Info("refused")
	want := `msg="the same line came too often, so some were left out" line=refused left_out=980`
	if got := out.String(); strings.Count(got, want) != 1 || strings.Count(got, "msg=refused") != 2 || strings.Count(got, "\n") != 3 {
		t.Errorf("the next minute wrote:\n%s", got)
	}
}

func TestClip(t *testing.T) {
	if Clip("short", 5) != "short" || Clip("longer", 4) != "long..." {
		t.Error("clip")
	}
}
