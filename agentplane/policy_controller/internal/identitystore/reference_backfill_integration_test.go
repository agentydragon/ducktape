package identitystore

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

func TestReferenceBackfillPreservesOpaqueContentAndExistingPins(t *testing.T) {
	ctx := t.Context()
	url := integrationDatabase.Clone(t)
	db := postgres.Open(t, url)
	migratetest.UpTo(t, db, schema, 19)
	store := &Store{db: db, databaseURL: url}
	identityUID := uuid.New()
	if err := insertIdentity(t, db, identityUID.String(), "test-member", nil); err != nil {
		t.Fatal(err)
	}
	setUID, roleSetUID, credentialUID, danglingUID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	const opaqueSchema = `{ "enum" : ["<a\u0000\ud800>&", 1.00], "x": {"q":1,"q":2} }`
	const opaqueStatus = `{ "conditions": [{"type":"EnvironmentReady","message":"before\u0000\ud800after"}] }`
	fixedSet := fmt.Sprintf(`{ "spec": {"rules":[{"credentialRef":{"name":"test-cred","uid":%q}}]} }`, danglingUID)
	records := []PolicyRecord{
		{Kind: RoleSet, Name: "test-role", UID: roleSetUID, Object: json.RawMessage(`{"spec":{"rules":[]}}`)},
		{Kind: Credential, Name: "test-cred", UID: credentialUID, Object: json.RawMessage(`{"spec":{}}`)},
		{Kind: Set, Name: "test-fixed", UID: uuid.New(), Object: json.RawMessage(fixedSet)},
		{Kind: Set, Name: "test-set", UID: setUID, Object: json.RawMessage(fmt.Sprintf(`{
			"spec": {"rules":[
				{"credentialRef":{"name":"test-cred"}},
				{"credentialRef":{"name":"test-missing"}},
				{"credentialRef":{"name":"test-cred","uid":%q}},
				{"policy":{"argumentSchema":%s}}
			]}}`, danglingUID, opaqueSchema))},
		{
			Kind: Binding, Name: "test-binding", UID: uuid.New(), IdentityUID: uuid.NullUUID{UUID: identityUID, Valid: true},
			Object: json.RawMessage(fmt.Sprintf(`{"spec":{
				"policySets":["test-set","test-missing","test-fixed"],
				"policySetUids":{"test-fixed":%q},
				"subject":{"identity":{"name":"test-member"}},
				"expiresAt":"2026-12-12T00:00:00Z"
			},"status":%s}`, danglingUID, opaqueStatus)),
		},
		{Kind: Binding, Name: "test-unresolved", UID: uuid.New(), Object: json.RawMessage(`{"spec":{"subject":{"identity":{"name":"test-absent"}}}}`)},
		{Kind: Grant, Name: "test-grant", UID: uuid.New(), Object: json.RawMessage(fmt.Sprintf(`{"spec":{
			"roleSets":["test-role","test-missing","test-old"], "roleSetUids":{"test-old":%q}
		}}`, danglingUID))},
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
	before, err := store.PolicyRevision(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Listen(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	changed, stop, err := store.SubscribePolicies()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if err := throughSetBackfill(t).Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("the migration did not notify policy watches")
	}

	type document struct {
		Spec struct {
			PolicySetRefs []map[string]string `json:"policySetRefs"`
			RoleSetRefs   []map[string]string `json:"roleSetRefs"`
			PolicySetUIDs map[string]string   `json:"policySetUids"`
			RoleSetUIDs   map[string]string   `json:"roleSetUids"`
			Subject       struct {
				Identity struct{ UID string }
			}
			Rules []struct {
				CredentialRef struct{ UID string }
			}
		}
	}
	read := func(kind PolicyKind, name string, revision int64) (PolicyRecord, document) {
		t.Helper()
		record, err := store.Policy(ctx, kind, name)
		if err != nil {
			t.Fatal(err)
		}
		if record.Revision != revision {
			t.Fatalf("%s %s revision = %d, want %d", kind, name, record.Revision, revision)
		}
		var decoded document
		if err := json.Unmarshal(record.Object, &decoded); err != nil {
			t.Fatal(err)
		}
		return record, decoded
	}
	zero := uuid.Nil.String()
	record, set := read(Set, "test-set", before+1)
	if got := set.Spec.Rules; len(got) != 4 || got[0].CredentialRef.UID != credentialUID.String() ||
		got[1].CredentialRef.UID != zero || got[2].CredentialRef.UID != danglingUID.String() {
		t.Fatalf("migrated credential pins = %+v", got)
	}
	if !strings.Contains(string(record.Object), opaqueSchema) {
		t.Fatalf("migration rewrote the opaque schema: %s", record.Object)
	}
	record, binding := read(Binding, "test-binding", before+2)
	if want := map[string]string{"test-set": setUID.String(), "test-missing": zero, "test-fixed": danglingUID.String()}; !reflect.DeepEqual(binding.Spec.PolicySetUIDs, want) {
		t.Fatalf("binding pins = %v, want %v", binding.Spec.PolicySetUIDs, want)
	}
	if binding.Spec.Subject.Identity.UID != identityUID.String() || !strings.Contains(string(record.Object), opaqueStatus) {
		t.Fatalf("migration changed the binding subject or opaque status: %s", record.Object)
	}
	var expiryPreserved bool
	if err := db.QueryRowContext(ctx, `SELECT binding_expires_at = '2026-12-12T00:00:00Z'::timestamptz
		FROM policy_object WHERE uid=$1`, record.UID).Scan(&expiryPreserved); err != nil || !expiryPreserved {
		t.Fatalf("binding expiry changed: %t, %v", expiryPreserved, err)
	}
	_, unresolved := read(Binding, "test-unresolved", before+1)
	if unresolved.Spec.Subject.Identity.UID != zero {
		t.Fatalf("unresolved subject gained a pin: %q", unresolved.Spec.Subject.Identity.UID)
	}
	_, grant := read(Grant, "test-grant", before+2)
	if want := map[string]string{"test-role": roleSetUID.String(), "test-missing": zero, "test-old": danglingUID.String()}; !reflect.DeepEqual(grant.Spec.RoleSetUIDs, want) {
		t.Fatalf("grant pins = %v, want %v", grant.Spec.RoleSetUIDs, want)
	}
	for kind, refs := range map[PolicyKind][]map[string]string{Binding: binding.Spec.PolicySetRefs, Grant: grant.Spec.RoleSetRefs} {
		first, uid, last := "test-set", setUID, "test-fixed"
		if kind == Grant {
			first, uid, last = "test-role", roleSetUID, "test-old"
		}
		want := []map[string]string{{"name": first, "uid": uid.String()}, {"name": "test-missing", "uid": zero}, {"name": last, "uid": danglingUID.String()}}
		if !reflect.DeepEqual(refs, want) {
			t.Fatalf("%s references = %v, want %v", kind, refs, want)
		}
	}
	fixed, _ := read(Set, "test-fixed", before)
	if string(fixed.Object) != fixedSet {
		t.Fatalf("an already pinned set was rewritten: %s", fixed.Object)
	}
	read(Credential, "test-cred", before)
	read(RoleSet, "test-role", before)

	// Both a restart and a provider without the Go migrations must leave pins intact.
	older := throughSetBackfill(t)
	older.GoMigrations = nil
	if err := older.Up(ctx, db); err != nil {
		t.Fatalf("preceding migration provider could not open the expanded schema: %v", err)
	}
	if err := throughSetBackfill(t).Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	if after, err := store.PolicyRevision(ctx); err != nil || after != before+2 {
		t.Fatalf("catalog revision after restart = %d, %v, want %d", after, err, before+2)
	}
	reopened, _ := read(Binding, "test-binding", before+2)
	if string(reopened.Object) != string(record.Object) {
		t.Fatalf("restart changed pinned binding: %s", reopened.Object)
	}
}

func TestSetReferencesNeverFillMissingPinsByName(t *testing.T) {
	for _, obj := range []string{
		`{"spec":{"policySets":["live"]}}`,
		`{"spec":{"policySets":["live"],"policySetUids":{"live":""}}}`,
	} {
		if _, err := addSetReferences(PolicyRecord{Kind: Binding, Object: json.RawMessage(obj)}); err == nil {
			t.Fatalf("accepted missing pin in %s", obj)
		}
	}
	obj := `{"spec":{"policySets":["old"],"policySetRefs":[{"name":"old","uid":"prior"}]}}`
	if changed, err := addSetReferences(PolicyRecord{Kind: Binding, Object: json.RawMessage(obj)}); err != nil || changed != nil {
		t.Fatalf("rewrote direct references: %s, %v", changed, err)
	}
}
