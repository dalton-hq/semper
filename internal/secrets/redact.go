package secrets

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// sensitiveKeys are attribute keys and header names whose values are always
// hidden, registered or not. Compared in lower case.
var sensitiveKeys = map[string]bool{
	"authorization": true,
	"cookie":        true,
	"set-cookie":    true,
}

// Redact wraps a slog handler so that no registered secret, bearer credential
// or sensitive header value reaches it. Redaction happens when a record is
// handled, so a secret registered after a logger was built is still hidden.
func Redact(inner slog.Handler, reg *Registry) slog.Handler {
	return &redactHandler{inner: inner, reg: reg}
}

type redactHandler struct {
	inner slog.Handler
	reg   *Registry
	// ops are the WithAttrs and WithGroup calls, in order. They are kept raw
	// and redacted at Handle time.
	ops []op
}

type op struct {
	group string      // set for WithGroup
	attrs []slog.Attr // set for WithAttrs
}

func (h *redactHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return h.inner.Enabled(ctx, l)
}

func (h *redactHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	return h.with(op{attrs: append([]slog.Attr(nil), attrs...)})
}

func (h *redactHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	return h.with(op{group: name})
}

func (h *redactHandler) with(o op) *redactHandler {
	ops := make([]op, len(h.ops), len(h.ops)+1)
	copy(ops, h.ops)
	return &redactHandler{inner: h.inner, reg: h.reg, ops: append(ops, o)}
}

func (h *redactHandler) Handle(ctx context.Context, r slog.Record) error {
	attrs := make([]slog.Attr, 0, r.NumAttrs())
	r.Attrs(func(a slog.Attr) bool {
		attrs = append(attrs, h.attr(a))
		return true
	})
	// Rebuild the WithAttrs and WithGroup chain around the record's attrs,
	// from the innermost group out.
	for i := len(h.ops) - 1; i >= 0; i-- {
		o := h.ops[i]
		if o.group != "" {
			if len(attrs) == 0 {
				continue // slog drops empty groups
			}
			attrs = []slog.Attr{{Key: h.reg.Scrub(o.group), Value: slog.GroupValue(attrs...)}}
			continue
		}
		outer := make([]slog.Attr, 0, len(o.attrs)+len(attrs))
		for _, a := range o.attrs {
			outer = append(outer, h.attr(a))
		}
		attrs = append(outer, attrs...)
	}
	out := slog.NewRecord(r.Time, r.Level, h.reg.Scrub(r.Message), r.PC)
	out.AddAttrs(attrs...)
	return h.inner.Handle(ctx, out)
}

func (h *redactHandler) attr(a slog.Attr) slog.Attr {
	a.Value = a.Value.Resolve()
	if sensitiveKeys[strings.ToLower(a.Key)] && !a.Value.Equal(slog.Value{}) {
		return slog.String(h.reg.Scrub(a.Key), Redacted)
	}
	a.Key = h.reg.Scrub(a.Key)
	switch a.Value.Kind() {
	case slog.KindString:
		a.Value = slog.StringValue(h.reg.Scrub(a.Value.String()))
	case slog.KindGroup:
		group := a.Value.Group()
		out := make([]slog.Attr, len(group))
		for i, g := range group {
			out[i] = h.attr(g)
		}
		a.Value = slog.GroupValue(out...)
	case slog.KindAny:
		a.Value = h.any(a.Value.Any())
	}
	return a
}

// any turns values that can carry secrets into safe, scrubbed values.
func (h *redactHandler) any(v any) slog.Value {
	switch x := v.(type) {
	case nil:
		return slog.AnyValue(nil)
	case http.Header:
		return slog.GroupValue(h.headers(x)...)
	case *http.Request:
		if x == nil {
			return slog.StringValue("<nil>")
		}
		u := ""
		if x.URL != nil {
			u = h.reg.Scrub(x.URL.Redacted())
		}
		return slog.GroupValue(
			slog.String("method", x.Method),
			slog.String("url", u),
			slog.Attr{Key: "header", Value: slog.GroupValue(h.headers(x.Header)...)},
		)
	case *url.URL:
		if x == nil {
			return slog.StringValue("<nil>")
		}
		return slog.StringValue(h.reg.Scrub(x.Redacted()))
	case error:
		return slog.StringValue(h.reg.Scrub(x.Error()))
	case []byte:
		return slog.StringValue(h.reg.Scrub(string(x)))
	case fmt.Stringer:
		return slog.StringValue(h.reg.Scrub(x.String()))
	}
	// Anything else: render it, scrub the text. Keep JSON shape when we can.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err == nil {
		return slog.AnyValue(json.RawMessage(h.reg.Scrub(strings.TrimSpace(buf.String()))))
	}
	return slog.StringValue(h.reg.Scrub(fmt.Sprintf("%+v", v)))
}

func (h *redactHandler) headers(hd http.Header) []slog.Attr {
	names := make([]string, 0, len(hd))
	for name := range hd {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]slog.Attr, 0, len(names))
	for _, name := range names {
		if sensitiveKeys[strings.ToLower(name)] {
			out = append(out, slog.String(name, Redacted))
			continue
		}
		out = append(out, slog.String(h.reg.Scrub(name), h.reg.Scrub(strings.Join(hd[name], ", "))))
	}
	return out
}
