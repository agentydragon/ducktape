package identitystore

import (
	"encoding/json"
	"fmt"
	"strings"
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
	missing := uuid.New()
	records := []PolicyRecord{
		set,
		grant("mixed", "agent", "deleted", missing),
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
	migratetest.UpTo(t, db, schema, 25)
	before, err := store.Policy(ctx, Binding, "mixed")
	if err != nil || before.Revision != records[1].Revision {
		t.Fatalf("migration 25 changed mixed grant: %+v, %v", before, err)
	}
	migratetest.UpTo(t, db, schema, 26)
	for _, original := range records {
		got, err := store.Policy(ctx, original.Kind, original.Name)
		if err != nil {
			t.Fatal(err)
		}
		want := string(original.Object)
		rev := original.Revision
		switch original.Name {
		case "mixed":
			rev += 2 // The fully verified grant advanced the catalog in migration 25.
			want = fmt.Sprintf(`{"metadata":{"labels":{"agentplane.allegedly.works/identity-uid":%[1]q}},"spec":{"expiresAt":"2030-12-01T00:00:00Z","policySetRefs":[{"uid":%[2]q},{"name":"deleted","uid":%[3]q}],"subject":{"identity":{"uid":%[1]q}}},"status":{"opaque":1.00}}`, owner.UID, set.UID, missing)
		case "valid":
			rev++
			want = fmt.Sprintf(`{"metadata":{"labels":{"agentplane.allegedly.works/identity-uid":%[1]q}},"spec":{"expiresAt":"2030-12-01T00:00:00Z","policySetRefs":[{"uid":%[2]q},{"uid":%[2]q}],"subject":{"identity":{"uid":%[1]q}}},"status":{"opaque":1.00}}`, owner.UID, set.UID)
		}
		if got.Revision != rev || got.IdentityUID != original.IdentityUID || got.IdentityOwned != original.IdentityOwned {
			t.Fatalf("unexpected revision or ownership: %+v", got)
		}
		if string(got.Object) != want {
			t.Fatalf("%s: got %s, want %s", original.Name, got.Object, want)
		}
	}
	if err := Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	pruned, err := store.Policy(ctx, Binding, "mixed")
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf(`{"metadata":{"labels":{"agentplane.allegedly.works/identity-uid":%[1]q}},"spec":{"expiresAt":"2030-12-01T00:00:00Z","policySetRefs":[{"uid":%[2]q}],"subject":{"identity":{"uid":%[1]q}}},"status":{"opaque":1.00}}`, owner.UID, set.UID)
	if string(pruned.Object) != want || pruned.Revision != before.Revision+3 {
		t.Fatalf("unexpected pruned grant: %+v, %s", pruned, pruned.Object)
	}
}

func TestRetireSessionTargetNames(t *testing.T) {
	ctx := t.Context()
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 27)
	store := &Store{db: db}
	owner, err := store.Create(ctx, "agent", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	makeSet := func(name string, pin uuid.UUID) PolicyRecord {
		obj := fmt.Sprintf(`{"spec":{"rules":[{"targetIdentity":{"name":"agent","uid":%q},"type":"session_access"}]},"status":{"opaque":1.00}}`, pin)
		return PolicyRecord{Kind: Set, Name: name, UID: uuid.New(), Object: json.RawMessage(obj)}
	}
	valid, stale := makeSet("current", owner.UID), makeSet("stale", uuid.New())
	if err := store.PolicyTransaction(ctx, func(tx *PolicyTx) error {
		if err := tx.Insert(&valid); err != nil {
			return err
		}
		return tx.Insert(&stale)
	}); err != nil {
		t.Fatal(err)
	}
	migratetest.UpTo(t, db, schema, 28)
	got, err := store.Policy(ctx, Set, valid.Name)
	want := fmt.Sprintf(`{"spec":{"rules":[{"targetIdentity":{"uid":%q},"type":"session_access"}]},"status":{"opaque":1.00}}`, owner.UID)
	if err != nil || string(got.Object) != want || got.Revision <= valid.Revision {
		t.Fatalf("verified target: %s, %v", got.Object, err)
	}
	got, err = store.Policy(ctx, Set, stale.Name)
	if err != nil || string(got.Object) != string(stale.Object) || got.Revision != stale.Revision {
		t.Fatalf("stale target: %s, %v", got.Object, err)
	}
}

func TestRetireRoleSetNames(t *testing.T) {
	ctx := t.Context()
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 28)
	store := &Store{db: db}
	set := PolicyRecord{Kind: RoleSet, Name: "read", UID: uuid.New(), Object: json.RawMessage(`{}`)}
	doc := func(first string) string {
		return fmt.Sprintf(`{"spec":{"roleSetRefs":[{%s"uid":%q},{"name":"wrong","uid":%q},{"name":"deleted","uid":%q}]},"status":{"opaque":1.00}}`, first, set.UID, set.UID, firstUID)
	}
	grant := PolicyRecord{Kind: Grant, Name: "grant", UID: uuid.New(), Object: json.RawMessage(doc(`"name":"read",`))}
	if err := store.PolicyTransaction(ctx, func(tx *PolicyTx) error {
		if err := tx.Insert(&set); err != nil {
			return err
		}
		return tx.Insert(&grant)
	}); err != nil {
		t.Fatal(err)
	}
	migratetest.UpTo(t, db, schema, 30)
	got, err := store.Policy(ctx, Grant, grant.Name)
	if err != nil || got.Revision <= grant.Revision || string(got.Object) != doc("") {
		t.Fatalf("role grant: %s, %v", got.Object, err)
	}
	migratetest.UpTo(t, db, schema, 31)
	const update = `UPDATE policy_object SET object=$2 WHERE uid=$1`
	statusUpdate := strings.Replace(doc(""), `"opaque":1.00`, `"revoked":true`, 1)
	postgres.Exec(t, db, update, grant.UID, strings.Replace(statusUpdate, `"roleSetRefs":`, `"roleSetRefs": `, 1))
	const insert = `INSERT INTO policy_object (kind, name, uid, revision, object)
		VALUES ('ServiceAccountGrant', 'new', $1, 1, $2)`
	constraintViolation(t, exec(t, db, insert, uuid.New(), doc("")), "23514")
	constraintViolation(t, exec(t, db, update, grant.UID, doc(`"name":"read",`)), "23514")
	for _, refs := range []string{
		`[]`, `null`, `[{}]`, `[{"name":"read"}]`, `[{"uid":"00000000-0000-0000-0000-000000000000"}]`,
		fmt.Sprintf(`[{"uid":%q},{"name":"read","uid":%q}]`, set.UID, set.UID),
	} {
		raw := fmt.Sprintf(`{"spec":{"roleSetRefs":%s}}`, refs)
		constraintViolation(t, exec(t, db, insert, uuid.New(), raw), "23514")
		constraintViolation(t, exec(t, db, update, grant.UID, raw), "23514")
	}
	postgres.Exec(t, db, update, grant.UID, fmt.Sprintf(`{"spec":{"roleSetRefs":[{"uid":%q}]}}`, set.UID))
}
