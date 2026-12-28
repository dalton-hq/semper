package normalize

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
)

// A session is a chat, a scheduled job one chat for all its runs, and a job
// Hermes has not named yet a chat of its own until it is (DECISIONS 334).
func TestSessionsAreChats(t *testing.T) {
	for name, c := range map[string]struct {
		session string // the rest of the entry with it
		want    fact.Chat
	}{
		"a conversation":       {`{"id":"s1","source":"telegram","title":"Morning chat"}`, fact.Chat{ID: "s1", Title: "Morning chat"}},
		"a job":                {`{"id":"s2","source":"cron","title":"Daily Report · Nov 16 08:20"}`, fact.Chat{ID: "job:daily report", Title: "Daily Report", Job: true}},
		"a job with no name":   {`{"id":"s3","source":"cron"}`, fact.Chat{ID: "s3", Job: true}},
		"Semper's own session": {`{"id":"semper-1a2b3c4d","source":"api_server"},"via":"api"`, fact.Chat{ID: "semper-1a2b3c4d", Writable: true}},
	} {
		f := Entry(json.RawMessage(`{"kind":"message","id":"m1","seq":1,"session":`+c.session+`,"message":{"id":1,"role":"assistant","content":"Hi."}}`), time.Now())
		if f.Chat == nil || *f.Chat != c.want {
			t.Errorf("%s: chat = %+v, want %+v (%s)", name, f.Chat, c.want, f.Kind)
		}
	}
}
