package botconn

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/botconn/connmock"
	"github.com/dalton-hq/semper/internal/store"
)

func openDB(t *testing.T) SQLStore {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "semper.db"), store.Options{NormalizeVersion: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return SQLStore{Writer: db.Writer(), Reader: db.Reader()}
}

func TestStoresKeepTheSameContract(t *testing.T) {
	t0 := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	for name, s := range map[string]Store{"memory": NewMemStore(), "sqlite": openDB(t)} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			tools := []Tool{{Name: "a", Title: "A", Description: "does", Schema: json.RawMessage(`{"type":"object"}`), Reads: true}}
			b := Row{ID: "b", Name: "Second", URL: "https://b.example.com", Auth: AuthOAuth, CreatedAt: t0.Add(time.Second)}
			a := Row{ID: "a", Name: "First", URL: "https://a.example.com", Auth: AuthNone, AskAll: true, Tools: tools, CheckedAt: t0, CreatedAt: t0}
			for _, r := range []Row{b, a} {
				if ok, err := s.Add(ctx, r, 2); !ok || err != nil {
					t.Fatal(ok, err)
				}
			}
			if ok, err := s.Add(ctx, Row{ID: "c", Auth: AuthNone, CreatedAt: t0}, 2); ok || err != nil {
				t.Errorf("past the most: %v %v", ok, err)
			}
			all, err := s.All(ctx)
			if err != nil || len(all) != 2 || all[0].ID != "a" || !reflect.DeepEqual(all[0], a) || len(all[1].Tools) != 0 || !all[1].CheckedAt.IsZero() {
				t.Fatalf("all %+v %v", all, err)
			}
			nn, no, how, later := "Renamed", false, AuthToken, t0.Add(time.Hour)
			if ok, err := s.Change(ctx, "a", Change{Name: &nn}); !ok || err != nil {
				t.Fatal(ok, err)
			}
			got, ok, err := s.One(ctx, "a")
			a.Name = nn
			if !ok || err != nil || !reflect.DeepEqual(got, a) {
				t.Errorf("only the name changes: %+v %v", got, err)
			}
			none := []Tool{}
			if _, err := s.Change(ctx, "a", Change{AskAll: &no, Auth: &how, Tools: &none, CheckedAt: &later}); err != nil {
				t.Fatal(err)
			}
			if got, _, _ = s.One(ctx, "a"); got.Name != nn || got.AskAll || got.Auth != AuthToken || len(got.Tools) != 0 || !got.CheckedAt.Equal(later) {
				t.Errorf("%+v", got)
			}
			for want, id := range map[bool]string{true: "a", false: "none"} {
				if ok, err := s.Remove(ctx, id); ok != want || err != nil {
					t.Errorf("remove %s: %v %v", id, ok, err)
				}
				if ok, err := s.Change(ctx, id, Change{Name: &nn}); ok || err != nil {
					t.Errorf("change %s: %v %v", id, ok, err)
				}
			}
			if _, ok, err := s.One(ctx, "a"); ok || err != nil {
				t.Error("still there", err)
			}
		})
	}
}

// The real table, through a whole sign-in: it holds no secret.
func TestTheDatabaseHoldsNoSecret(t *testing.T) {
	r := newRig(t)
	db := openDB(t)
	r.Close()
	r.store = db
	r.start()
	s, c := signedIn(t, r, connmock.Options{ClientSecret: true})
	s.ExpireTokens()
	if _, err := r.Call(ctx(t), c.ID, "list_issues", nil); err != nil {
		t.Fatal(err)
	}
	token := mock(t, connmock.Options{Mode: connmock.Token})
	r.add(token.URL(), connmock.FakeToken)

	rows, err := db.Reader.Query(`SELECT * FROM semper_bot_connectors`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	all, n := "", 0
	for rows.Next() {
		vals := make([]any, len(cols))
		for i := range vals {
			vals[i] = new(any)
		}
		if err := rows.Scan(vals...); err != nil {
			t.Fatal(err)
		}
		for _, v := range vals {
			all += fmt.Sprintf("%s|", *v.(*any))
		}
		n++
	}
	if n != 2 || !strings.Contains(all, "list_issues") {
		t.Fatalf("%d rows: %s", n, all)
	}
	for _, v := range append(s.Secrets(), connmock.FakeToken) {
		if strings.Contains(all, v) {
			t.Errorf("the database has %s", v)
		}
	}
}
