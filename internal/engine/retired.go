package engine

import (
	"encoding/json"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/receipt"
)

// RetiredGrokBot is a provider this version of Semper no longer has. What an
// older version recorded for it may still be in the database, and is kept as
// it was: Semper shows it as plain messages. Nothing in it can be answered,
// nothing is read for it and nothing is sent to it.
const RetiredGrokBot provider.ID = "grokbot"

// Retired reports whether p is a provider Semper only keeps the history of.
func Retired(p provider.ID) bool { return p == RetiredGrokBot }

// retired reads an entry of a retired provider without knowing its shape: an
// id, a time, who wrote it, and its words. Its version is above every version
// the provider's own normalizer had, so a database it wrote is rebuilt once.
var retired = fact.Normalizer{Version: 12, Entry: retiredEntry}

func retiredEntry(raw json.RawMessage, seenAt time.Time) fact.Fact {
	f := fact.Fact{Kind: fact.KindUnknown, Role: fact.RoleOther, At: seenAt.UTC(), AtSource: fact.AtSeen}
	var entry map[string]any
	if json.Unmarshal(raw, &entry) != nil {
		return f
	}
	f.EntryID, _ = entry["id"].(string)
	if at, ok := retiredTime(entry); ok {
		f.At, f.AtSource = at, fact.AtEntry
	}
	text := strings.TrimSpace(fact.Sanitize(retiredWords(entry)))
	if text == "" {
		return f
	}
	if role, _ := entry["role"].(string); role == fact.RoleUser {
		f.Kind, f.Role, f.Text, f.Trigger = fact.UserMessage, fact.RoleUser, text, fact.TriggerUser
		f.FromSemper = true // one Semper sent then joins its send by its words
		return f
	}
	f.Kind, f.Role = fact.BotMessage, fact.RoleBot
	res := receipt.Parse(text)
	f.Text, f.Receipt, f.ReceiptError = res.Text, res.Receipt, res.ParseError
	f.Links = fact.Links(f.Text)
	return f
}

// retiredTime is the entry's own time: the first of its numbers, by key, that
// reads as milliseconds since 1970 in this century.
func retiredTime(entry map[string]any) (time.Time, bool) {
	from, to := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, k := range sortedKeys(entry) {
		n, ok := entry[k].(float64)
		if !ok || n != math.Trunc(n) {
			continue
		}
		if at := time.UnixMilli(int64(n)).UTC(); at.After(from) && at.Before(to) {
			return at, true
		}
	}
	return time.Time{}, false
}

// wordKeys are where an entry's words usually are, the likeliest first.
var wordKeys = []string{"text", "content", "prompt", "question", "title", "summary"}

// retiredWords is the first words found in v: its own, else those inside it.
func retiredWords(v any) string {
	switch x := v.(type) {
	case map[string]any:
		for _, k := range wordKeys {
			if s, ok := x[k].(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if s := retiredWords(x[k]); s != "" {
				return s
			}
		}
	case []any:
		for _, e := range x {
			if s := retiredWords(e); s != "" {
				return s
			}
		}
	}
	return ""
}
