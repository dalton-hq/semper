package daemon

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/engine/enginetest"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// What the person types in the leak test. None of it may land anywhere
// Semper writes, logs or answers.
const (
	leakEmail    = "typed-user-7f3a@example.com"
	leakPassword = "correct-horse-battery-91c2"
	leakSecret   = "sk-test-5d8e0b1a2c3f"
)

// signInBot is one agent waiting on a sign-in and a secret.
func signInBot() *testbot {
	return newTestbot(
		enginetest.Prompt("t1u", "Pull the invoices"),
		enginetest.Ask("t1s1", fact.Ask{Kind: fact.AskSignIn, Open: true, Resolvable: true, Title: "Sign in to Billing", Form: &fact.Form{
			Title: "Sign in to Billing", Instruction: "The billing site wants you to sign in.", Site: "billing.example.com", SaveAvailable: true,
			Fields: []fact.FormField{
				{ID: "username", Label: "Email", Type: "text", Required: true, Default: "owner@example.com"},
				{ID: "password", Label: "Password", Type: "password", Required: true, Secret: true}}}}),
		enginetest.Ask("t1s2", fact.Ask{Kind: fact.AskSecret, Open: true, Resolvable: true, Title: "Billing API key", Form: &fact.Form{
			Title: "Billing API key", Instruction: "For the monthly export.", Target: "the agent's environment, as BILLING_API_KEY",
			Fields: []fact.FormField{{ID: fact.SecretFieldID, Label: "Billing API key", Type: "password", Required: true, Secret: true}}}}))
}

// lockedBuffer collects every log line.
type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// TestSecuritySigningInKeepsNoCopyOfWhatWasTyped: a sign-in and a secret
// answered end to end through the daemon, the first try refused by a provider
// that repeats every value. What was typed reaches the provider, and appears
// in none of: the database files, any other file in the home, config.toml,
// a log line at any level, an API answer, an event, an error, the inputs or
// the outbox rows.
func TestSecuritySigningInKeepsNoCopyOfWhatWasTyped(t *testing.T) {
	dir := shortDir(t)
	logs := &lockedBuffer{}
	bot := signInBot()
	r := start(t, dir, func(o *Options) {
		bot.only(o)
		o.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	client := apiClient(r, signIn(t, r))
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	var mu sync.Mutex
	var seen []string // every answer, event and error, as text
	keep := func(m proto.Message, err error) {
		text := ""
		if err != nil {
			text = err.Error()
		} else {
			text = protojson.Format(m)
		}
		mu.Lock()
		seen = append(seen, text)
		mu.Unlock()
	}
	asks := map[string]*semperv1.Interrupt{}
	var seq uint64
	for len(asks) < 2 {
		snap, err := client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		keep(snap.Msg, nil)
		seq = snap.Msg.Seq
		for _, in := range snap.Msg.Interrupts {
			a := in.GetAsk()
			if slices.Contains(a.GetActions(), semperv1.AskAction_ASK_ACTION_SIGN_IN) || slices.Contains(a.GetActions(), semperv1.AskAction_ASK_ACTION_GIVE_SECRET) {
				asks[a.Kind] = in
			}
		}
		if len(asks) < 2 {
			select {
			case <-ctx.Done():
				t.Fatalf("the sign-in and the secret never showed with their actions: %v", asks)
			case <-time.After(200 * time.Millisecond):
			}
		}
	}
	stream, err := client.WatchEvents(ctx, connect.NewRequest(&semperv1.WatchEventsRequest{AfterSeq: seq}))
	if err != nil {
		t.Fatal(err)
	}
	resolved := make(chan string, 4)
	go func() {
		for stream.Receive() {
			m := stream.Msg()
			keep(m, nil)
			if in := m.GetInterrupt(); in != nil && in.State == semperv1.InterruptState_INTERRUPT_STATE_RESOLVED {
				resolved <- in.Id + " " + in.Resolution
			}
			if a := m.GetAction(); a != nil && a.State == semperv1.ActionState_ACTION_STATE_REJECTED {
				resolved <- "rejected " + a.Error
			}
		}
	}()
	wait := func(what string) string {
		select {
		case got := <-resolved:
			return got
		case <-ctx.Done():
			t.Fatalf("%s never came", what)
			return ""
		}
	}
	signInReq := func(id string) *semperv1.AnswerAskRequest {
		in := asks["sign_in"]
		return &semperv1.AnswerAskRequest{InterruptId: in.Id, EntryHash: in.Ask.EntryHash, Action: semperv1.AskAction_ASK_ACTION_SIGN_IN,
			ClientRequestId: id, SaveInProvider: true,
			FormValues: []*semperv1.AskFormValue{{FieldId: "username", Value: leakEmail}, {FieldId: "password", Value: leakPassword}}}
	}

	// 1. The provider refuses and repeats every value: the reason is shown without them.
	bot.mu.Lock()
	bot.refuse = provider.Refused(fmt.Sprintf("wrong values: %s and %s", leakEmail, leakPassword))
	bot.mu.Unlock()
	res, err := client.AnswerAsk(ctx, connect.NewRequest(signInReq("req-1")))
	keep(res.Msg, err)
	if err != nil {
		t.Fatal(err)
	}
	if got := wait("the refusal"); !strings.HasPrefix(got, "rejected ") {
		t.Fatalf("first try: %s, want a refusal", got)
	}

	// 2. The same request again: the first result, nothing sent again.
	res, err = client.AnswerAsk(ctx, connect.NewRequest(signInReq("req-1")))
	keep(res.Msg, err)

	// 3. A new try lands, and the read closes the ask as answered.
	res, err = client.AnswerAsk(ctx, connect.NewRequest(signInReq("req-2")))
	keep(res.Msg, err)
	if err != nil {
		t.Fatal(err)
	}
	if got := wait("the sign-in"); got != asks["sign_in"].Id+" answered" {
		t.Errorf("sign-in: %s, want answered", got)
	}

	// 4. The secret.
	sec := asks["secret"]
	res, err = client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: sec.Id, EntryHash: sec.Ask.EntryHash,
		Action: semperv1.AskAction_ASK_ACTION_GIVE_SECRET, ClientRequestId: "req-3", FormValues: []*semperv1.AskFormValue{{FieldId: "secret", Value: leakSecret}}}))
	keep(res.Msg, err)
	if err != nil {
		t.Fatal(err)
	}
	if got := wait("the secret"); got != sec.Id+" answered" {
		t.Errorf("secret: %s, want answered", got)
	}

	// 5. A refused request: the error never repeats a value.
	_, err = client.AnswerAsk(ctx, connect.NewRequest(&semperv1.AnswerAskRequest{InterruptId: sec.Id, EntryHash: "old",
		Action: semperv1.AskAction_ASK_ACTION_GIVE_SECRET, FormValues: []*semperv1.AskFormValue{{FieldId: "secret", Value: leakSecret}}}))
	keep(nil, err)
	if err == nil {
		t.Error("an answer to a closed secret was taken")
	}
	snap, err := client.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
	keep(snap.Msg, err)

	// The provider got exactly what was typed, so the scans below prove something.
	got := bot.got()
	if len(got) != 3 || got[0].Form["username"] != leakEmail || got[1].Form["password"] != leakPassword || !got[1].SaveInProvider ||
		got[2].Form[fact.SecretFieldID] != leakSecret {
		t.Fatalf("the provider got %+v", got)
	}

	// Stop the daemon so every write is in the files.
	r.cancel()
	stopErr := <-r.errc
	r.errc <- stopErr

	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "semper.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rowsText := func(query string) string {
		rows, err := db.Query(query)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out strings.Builder
		for rows.Next() {
			var a, b string
			if err := rows.Scan(&a, &b); err != nil {
				t.Fatal(err)
			}
			out.WriteString(a + " " + b + "\n")
		}
		return out.String()
	}
	outbox := rowsText(`SELECT body, COALESCE(last_error, '') FROM outbox`)
	inputs := rowsText(`SELECT kind, payload FROM inputs`)
	if !strings.Contains(inputs, `"fields":["password","username"]`) || !strings.Contains(outbox, "wrong values") {
		t.Fatalf("the inputs or the outbox hold no sign-in, so the scan proves nothing:\n%s\n%s", inputs, outbox)
	}
	files := ""
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Type()&fs.ModeSocket != 0 {
			return err
		}
		b, err := os.ReadFile(path)
		files += string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(files, "Sign in to Billing") {
		t.Fatal("the files hold no sign-in: the scan proves nothing")
	}
	cfg, _ := os.ReadFile(config.File(dir))
	cancel() // the event stream ends
	mu.Lock()
	all := strings.Join(seen, "\n")
	mu.Unlock()
	for what, text := range map[string]string{
		"API answers, events and errors": all,
		"log lines":                      logs.String(),
		"files in the home":              files,
		"config.toml":                    string(cfg),
		"the outbox rows":                outbox,
		"the inputs":                     inputs,
	} {
		for _, v := range []string{leakEmail, leakPassword, leakSecret} {
			if strings.Contains(text, v) {
				t.Errorf("%s hold a typed value (%.8s...)", what, v)
			}
		}
	}
}
