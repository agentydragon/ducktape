package identitystore

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

func throughSetBackfill(t *testing.T) migrate.Schema {
	older := migratetest.Through(t, schema, 22)
	older.GoMigrations = older.GoMigrations[:2] // Versions 20 and 22.
	return older
}

func TestRetireSetProjections(t *testing.T) {
	for _, bad := range []bool{false, true} {
		t.Run(fmt.Sprintf("inconsistentGrant=%v", bad), func(t *testing.T) {
			ctx := t.Context()
			url := integrationDatabase.Clone(t)
			db := postgres.Open(t, url)
			migratetest.UpTo(t, db, schema, 22)
			store := &Store{db: db, databaseURL: url}
			stale := uuid.NewString()
			refs := fmt.Sprintf(`[{"name":"old","uid":%q}, {"name":"missing","uid":%q}, {"name":"old","uid":%q}]`, stale, uuid.Nil, stale)
			const opaque = `{ "message": "before\u0000\ud800after", "n": 1.00 }`
			projected := func(prefix, pin string) json.RawMessage {
				return json.RawMessage(fmt.Sprintf(`{"spec":{"%[1]ss":["old","missing","old"],"%[1]sUids":{"old":%[2]q,"missing":%[3]q},"%[1]sRefs":%[4]s,"expiresAt":"2026-12-12T00:00:00Z"},"status":%[5]s}`, prefix, pin, uuid.Nil, refs, opaque))
			}
			pin := stale
			if bad {
				pin = uuid.NewString()
			}
			records := []PolicyRecord{
				{Kind: Binding, Name: "binding", UID: uuid.New(), Object: projected("policySet", stale)},
				{Kind: Grant, Name: "grant", UID: uuid.New(), Object: projected("roleSet", pin)},
				{Kind: Binding, Name: "direct", UID: uuid.New(), Object: json.RawMessage(`{"spec":{"policySetRefs":` + refs + `}}`)},
			}
			if err := store.PolicyTransaction(ctx, func(tx *PolicyTx) error {
				for i := range records {
					if err := tx.Insert(&records[i]); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			before := records[0].Revision
			if err := store.Listen(ctx); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			changed, stop, err := store.SubscribePolicies()
			if err != nil {
				t.Fatal(err)
			}
			defer stop()
			err = Up(ctx, db)
			want := before
			if bad {
				if err == nil || !strings.Contains(err.Error(), "projection differs") {
					t.Fatalf("expected projection mismatch, got %v", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				want++
				select {
				case <-changed:
				case <-time.After(5 * time.Second):
					t.Fatal("no catalog watch notification")
				}
				if err := throughSetBackfill(t).Up(ctx, db); err != nil {
					t.Fatal(err)
				}
				if err := Up(ctx, db); err != nil {
					t.Fatal(err)
				}
			}
			if rev, err := store.PolicyRevision(ctx); err != nil || rev != want {
				t.Fatalf("catalog revision = %d, %v, want %d", rev, err, want)
			}
			for _, orig := range records {
				got, err := store.Policy(ctx, orig.Kind, orig.Name)
				if err != nil {
					t.Fatal(err)
				}
				if bad || orig.Name == "direct" {
					if got.Revision != before || string(got.Object) != string(orig.Object) {
						t.Fatalf("unexpected rewrite: %+v", got)
					}
					continue
				}
				raw := string(got.Object)
				if got.Revision != want || got.UID != orig.UID || strings.Contains(raw, "SetUids") || strings.Contains(raw, "Sets\"") || !strings.Contains(raw, refs) || !strings.Contains(raw, opaque) || !strings.Contains(raw, `"expiresAt":"2026-12-12T00:00:00Z"`) {
					t.Fatalf("unexpected migrated %s: %s", orig.Name, raw)
				}
			}
		})
	}
}

func TestRetirementRejectsInvalidReferences(t *testing.T) {
	for _, spec := range []string{
		`{}`, `{"policySetRefs":[]}`, `{"policySetRefs":[{"name":"old"}]}`,
		`{"policySetRefs":[{"name":"old","uid":"invalid"}]}`,
		`{"policySetRefs":[{"name":"old","uid":"00000000-0000-0000-0000-000000000000"}],"policySets":["other"]}`,
	} {
		if _, err := withoutSetProjections(PolicyRecord{Kind: Binding, Object: json.RawMessage(`{"spec":` + spec + `}`)}); err == nil {
			t.Fatalf("accepted %s", spec)
		}
	}
}
