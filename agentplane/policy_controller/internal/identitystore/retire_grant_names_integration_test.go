package identitystore

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

func TestRetireGrantNames(t *testing.T) {
	ctx := t.Context()
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 24)
	store := &Store{db: db}
	owner, err := store.Create(ctx, "agent", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	set := PolicyRecord{Kind: Set, Name: "base", UID: uuid.New(), Object: json.RawMessage(`{}`)}
	grant := func(name, subject, target string, pin uuid.UUID) PolicyRecord {
		obj := fmt.Sprintf(`{"metadata":{"labels":{"agentplane.allegedly.works/identity-uid":%[1]q}},"spec":{"subject":{"identity":{"name":%[2]q,"uid":%[1]q}},"policySetRefs":[{"name":"base","uid":%[3]q},{"name":%[4]q,"uid":%[5]q}],"expiresAt":"2030-12-01T00:00:00Z"},"status":{"opaque":1.00}}`, owner.UID, subject, set.UID, target, pin)
		return PolicyRecord{
			Kind: Binding, Name: name, UID: uuid.New(), IdentityOwned: true,
			IdentityUID: uuid.NullUUID{UUID: owner.UID, Valid: true}, Object: json.RawMessage(obj),
		}
	}
	records := []PolicyRecord{
		set,
		grant("valid", "agent", "base", set.UID),
		grant("wrong-subject", "other", "base", set.UID),
		grant("wrong-set", "agent", "other", set.UID),
		grant("replaced", "agent", "base", uuid.New()),
		grant("unresolved", "agent", "base", uuid.Nil),
		grant("external", "agent", "base", set.UID),
	}
	records[len(records)-1].IdentityOwned = false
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
	if err := Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	for _, original := range records {
		got, err := store.Policy(ctx, original.Kind, original.Name)
		if err != nil {
			t.Fatal(err)
		}
		want := string(original.Object)
		rev := original.Revision
		if original.Name == "valid" {
			rev++
		}
		if got.Revision != rev || got.IdentityUID != original.IdentityUID || got.IdentityOwned != original.IdentityOwned {
			t.Fatalf("unexpected revision or ownership: %+v", got)
		}
		if original.Name == "valid" {
			want = fmt.Sprintf(`{"metadata":{"labels":{"agentplane.allegedly.works/identity-uid":%[1]q}},"spec":{"expiresAt":"2030-12-01T00:00:00Z","policySetRefs":[{"uid":%[2]q},{"uid":%[2]q}],"subject":{"identity":{"uid":%[1]q}}},"status":{"opaque":1.00}}`, owner.UID, set.UID)
		}
		if string(got.Object) != want {
			t.Fatalf("%s: got %s, want %s", original.Name, got.Object, want)
		}
	}
}
