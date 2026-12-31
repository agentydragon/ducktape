package identitystore

import (
	"database/sql"
	"slices"
	"testing"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

// seedBeforeReferenceRepair migrates a database to just before migration 50 and writes records there, as a
// PolicyService without the PolicySet delete refusal could have left them.
func seedBeforeReferenceRepair(t *testing.T, records ...*PolicyRecord) *sql.DB {
	t.Helper()
	db := postgres.Open(t, integrationDatabase.Clone(t))
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 49); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := policyTransaction(t.Context(), tx, func(p *PolicyTx) error {
		for _, record := range records {
			if err := p.Insert(record); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return db
}

func everyoneBinding(name string, sets ...uuid.UUID) *PolicyRecord {
	binding := &recordspb.PolicyBinding{Generation: 1, Spec: &resourcepb.PolicyBindingSpec{
		Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}},
	}}
	for _, set := range sets {
		binding.Spec.PolicySetRefs = append(binding.Spec.PolicySetRefs, &resourcepb.SetReference{Uid: set.String()})
	}
	return &PolicyRecord{Kind: Binding, Name: name, UID: uuid.New(), Proto: binding}
}

func TestMigrationDropsReferencesToDeletedPolicySets(t *testing.T) {
	live := &PolicyRecord{Kind: Set, Name: "test-live", UID: uuid.New(), Proto: &recordspb.PolicySet{Generation: 1, Spec: &resourcepb.PolicySetSpec{
		Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"test.example.org"}}}}},
	}}}
	deleted := uuid.New()
	db := seedBeforeReferenceRepair(t, live, everyoneBinding("test-dangling", deleted, live.UID, deleted), everyoneBinding("test-intact", live.UID))
	seeded := int64(postgres.Count(t, db, "SELECT revision FROM policy_revision"))

	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	bindings, err := policies(t.Context(), db, Binding)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]struct {
		generation, revision int64
	}{"test-dangling": {2, seeded + 1}, "test-intact": {1, seeded}}
	for _, record := range bindings {
		binding := record.Proto.(*recordspb.PolicyBinding)
		var refs []string
		for _, ref := range binding.GetSpec().GetPolicySetRefs() {
			refs = append(refs, ref.GetUid())
		}
		if !slices.Equal(refs, []string{live.UID.String()}) || binding.GetGeneration() != want[record.Name].generation ||
			record.Revision != want[record.Name].revision {
			t.Errorf("%s: refs %v, generation %d, revision %d; want only the live set, %+v", record.Name, refs,
				binding.GetGeneration(), record.Revision, want[record.Name])
		}
	}
	if got := postgres.Count(t, db, "SELECT count(*) FROM policy_binding_set WHERE set_uid <> $1", live.UID); got != 0 {
		t.Errorf("%d table references to deleted sets remain", got)
	}
}

func TestMigrationRefusesToLeaveABindingWithoutSets(t *testing.T) {
	db := seedBeforeReferenceRepair(t, everyoneBinding("test-orphaned", uuid.New()))
	if err := Up(t.Context(), db); err == nil {
		t.Fatal("migrated a binding that names only deleted sets")
	}
	if got := postgres.Count(t, db, "SELECT count(*) FROM policy_controller_goose_version WHERE version_id = 50"); got != 0 {
		t.Fatal("recorded the failed migration as applied")
	}
}
