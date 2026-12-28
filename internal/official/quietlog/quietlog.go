// Package quietlog keeps the public door from filling the disk (DECISIONS
// 312). Anyone who knows Semper's address can make it write a line, and
// Semper's log is not rotated, so each message is written a few times a
// minute. The rest are counted, and the count is written once the minute ends.
package quietlog

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// PerMinute is how many lines one message may write in a minute.
const PerMinute = 20

// New returns a logger over l that writes each message at most PerMinute
// times a minute.
func New(l *slog.Logger, now func() time.Time) *slog.Logger {
	return slog.New(handler{next: l.Handler(), c: &counts{now: now, out: l.Handler(), seen: map[line]int{}}})
}

type line struct {
	level slog.Level
	msg   string
}

// counts is one minute's lines, shared by every logger made from the first.
type counts struct {
	now func() time.Time
	out slog.Handler

	mu    sync.Mutex
	start time.Time
	seen  map[line]int
}

// take reports whether a line may be written. When a new minute starts it
// returns the lines the last one left out.
func (c *counts) take(k line) (bool, map[line]int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var left map[line]int
	if now := c.now(); now.Sub(c.start) >= time.Minute || now.Before(c.start) {
		for k, n := range c.seen {
			if n > PerMinute {
				if left == nil {
					left = map[line]int{}
				}
				left[k] = n - PerMinute
			}
		}
		c.start = now
		clear(c.seen)
	}
	c.seen[k]++
	return c.seen[k] <= PerMinute, left
}

type handler struct {
	next slog.Handler
	c    *counts
}

func (h handler) Enabled(ctx context.Context, l slog.Level) bool { return h.next.Enabled(ctx, l) }

func (h handler) Handle(ctx context.Context, r slog.Record) error {
	ok, left := h.c.take(line{r.Level, r.Message})
	for k, n := range left {
		s := slog.NewRecord(r.Time, k.level, "the same line came too often, so some were left out", r.PC)
		s.AddAttrs(slog.String("line", k.msg), slog.Int("left_out", n))
		if err := h.c.out.Handle(ctx, s); err != nil {
			return err
		}
	}
	if !ok {
		return nil
	}
	return h.next.Handle(ctx, r)
}

func (h handler) WithAttrs(as []slog.Attr) slog.Handler { return handler{h.next.WithAttrs(as), h.c} }
func (h handler) WithGroup(name string) slog.Handler    { return handler{h.next.WithGroup(name), h.c} }

// Clip is s as a log line may hold it, when s is a stranger's text: at most n bytes.
func Clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
