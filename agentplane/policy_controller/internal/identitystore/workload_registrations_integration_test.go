package identitystore

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func fixtureRegistration(t *testing.T, name, uid, subjectUID string, bound bool) *workloadapi.WorkloadCredential {
	t.Helper()
	id := workloadid.ID{Namespace: "workloads", Name: name, CredentialID: "0123456789abcdef0123456789abcdef"}
	uri, err := id.URI()
	if err != nil {
		t.Fatal(err)
	}
	record := &workloadapi.WorkloadCredential{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: id.Namespace, UID: types.UID(uid), Generation: 3,
			Labels: map[string]string{"declared-by": "fixture"},
		},
		Spec: workloadapi.WorkloadCredentialSpec{
			Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: "agent", UID: types.UID(subjectUID)}},
		},
		Status: workloadapi.WorkloadCredentialStatus{
			CredentialID: id.CredentialID, URI: uri, SecretName: "svid-" + name, ObservedGeneration: 3,
			Conditions: []metav1.Condition{{Type: workloadapi.ConditionReady, Status: metav1.ConditionTrue, Reason: "Issued"}},
		},
	}
	if bound {
		record.OwnerReferences = []metav1.OwnerReference{{Kind: "Sandbox", APIVersion: "example.test/v1", Name: name, UID: "owner-uid", Controller: new(true)}}
		record.Spec.Binding = &workloadapi.Binding{PodUID: firstUID}
		record.Spec.Pod = &workloadapi.PodRef{Name: name, UID: firstUID}
		record.Status.AcceptedBinding = record.Spec.Binding.DeepCopy()
	}
	return record
}

func TestWorkloadRegistrationRebindingAndRevocationAreFenced(t *testing.T) {
	store, _ := openMigrated(t)
	ctx := t.Context()
	subject, err := store.Create(ctx, "agent", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.StartPostgresWorkloadRegistrations(ctx); err != nil {
		t.Fatal(err)
	}
	old := fixtureRegistration(t, "replaced", firstUID, subject.UID.String(), true)
	issued := old.Status
	old.Generation, old.Status = 1, workloadapi.WorkloadCredentialStatus{}
	created, err := store.CreateWorkloadRegistration(ctx, 2, old)
	if err != nil {
		t.Fatal(err)
	}
	issued.ObservedGeneration = 1
	if err := store.ReportWorkloadRegistration(ctx, 2, old.Namespace, old.Name, created, issued); err != nil {
		t.Fatal(err)
	}
	read := func(name string) Registration {
		t.Helper()
		got, err := store.WorkloadRegistration(ctx, old.Namespace, name)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	before := read(old.Name)
	unbound := *old.Spec.DeepCopy()
	unbound.Binding, unbound.Pod = nil, nil
	if err := store.UpdateWorkloadRegistration(ctx, 2, old.Namespace, old.Name, before.Version, unbound); err != nil {
		t.Fatal(err)
	}
	after := read(old.Name)
	if err := store.UpdateWorkloadRegistration(ctx, 2, old.Namespace, old.Name, after.Version, old.Spec); err != nil {
		t.Fatal(err)
	}
	rebound := read(old.Name)
	if rebound.Record.Status.URI != "" || rebound.Record.Status.AcceptedBinding != nil {
		t.Fatal("restoring the spec brought the old credential back")
	}
	if err := store.ReportWorkloadRegistration(ctx, 2, old.Namespace, old.Name, before.Version, issued); !errors.Is(err, ErrRegistrationChanged) {
		t.Fatalf("stale issuer write: %v", err)
	}
	replay := *issued.DeepCopy()
	replay.ObservedGeneration = rebound.Record.Generation
	if err := store.ReportWorkloadRegistration(ctx, 2, old.Namespace, old.Name, rebound.Version, replay); !errors.Is(err, ErrRegistrationExists) {
		t.Fatalf("old URI was reissued: %v", err)
	}
	if err := store.RevokeWorkloadRegistration(ctx, 2, rebound.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := store.WorkloadRegistration(ctx, old.Namespace, old.Name); !errors.Is(err, ErrRegistrationNotFound) {
		t.Fatalf("revoked registration still served: %v", err)
	}
	unexpectedWrite := func() error {
		t.Error("a stale epoch reached the Kubernetes provisioning mutation")
		return nil
	}
	if err := store.WithPostgresWorkloadAuthority(ctx, 1, unexpectedWrite); !errors.Is(err, ErrRegistrationFenced) {
		t.Fatalf("stale epoch was permitted to provision: %v", err)
	}
}

func TestWorkloadRegistrationAndIdentityDeletionAreFencedTogether(t *testing.T) {
	store, _ := openMigrated(t)
	ctx := t.Context()
	subject, err := store.Create(ctx, "agent", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.StartPostgresWorkloadRegistrations(ctx); err != nil {
		t.Fatal(err)
	}
	record := fixtureRegistration(t, "standing", firstUID, "", false)
	record.Generation = 1
	record.Status = workloadapi.WorkloadCredentialStatus{}
	version, err := store.CreateWorkloadRegistration(ctx, 2, record)
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range []bool{false, true} {
		_, err := store.Delete(ctx, subject.Name, subject.UID, check)
		var references *WorkloadRegistrationReferencesError
		if !errors.As(err, &references) || !reflect.DeepEqual(references.Names, []string{"workloads/standing"}) {
			t.Fatalf("Identity deletion with a name-following registration = %v", err)
		}
	}
	if err := store.RevokeWorkloadRegistration(ctx, 2, version); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Delete(ctx, subject.Name, subject.UID, false); err != nil {
		t.Fatal(err)
	}
	record.UID = secondUID
	record.Spec.Subject.Identity.UID = types.UID(subject.UID.String())
	if _, err := store.CreateWorkloadRegistration(ctx, 2, record); !errors.Is(err, ErrNotFound) {
		t.Fatalf("registered a deleted subject: %v", err)
	}
	next, err := store.Create(ctx, subject.Name, "successor", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateWorkloadRegistration(ctx, 2, record); !errors.Is(err, ErrChanged) {
		t.Fatalf("successor inherited a stale pin: %v", err)
	}
	record.Spec.Subject.Identity.UID = types.UID(next.UID.String())
	if _, err := store.CreateWorkloadRegistration(ctx, 2, record); err != nil {
		t.Fatal(err)
	}
}

func TestFreshPostgresRegistrationsStartEmptyAndWakeTheProvisioner(t *testing.T) {
	store, _ := openMigrated(t)
	ctx := t.Context()
	if err := store.Listen(ctx); err != nil {
		t.Fatal(err)
	}
	changes, unsubscribe, err := store.SubscribeRegistrations()
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()
	for range 2 {
		if err := store.StartPostgresWorkloadRegistrations(ctx); err != nil {
			t.Fatal(err)
		}
		if state, err := store.RegistrationAuthority(ctx); err != nil || state != (RegistrationAuthority{Phase: "postgres", Epoch: 2}) {
			t.Fatalf("fresh start selected %+v, %v", state, err)
		}
	}
	subject, err := store.Create(ctx, "agent", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	record := fixtureRegistration(t, "fresh", firstUID, subject.UID.String(), false)
	record.Generation, record.Status = 1, workloadapi.WorkloadCredentialStatus{}
	// Drop a wakeup from the LISTEN connection being established.
	select {
	case <-changes:
	default:
	}
	if _, err := store.CreateWorkloadRegistration(ctx, 2, record); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changes:
	case <-time.After(30 * time.Second):
		t.Fatal("a new registration did not wake the provisioner")
	}
}

func TestWorkloadRegistrationSubjectMigrationKeepsDeletionGuardDuringRoll(t *testing.T) {
	ctx := t.Context()
	db := postgres.Open(t, integrationDatabase.Clone(t))
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 14); err != nil {
		t.Fatal(err)
	}
	store := &Store{db: db}
	subject, err := store.Create(ctx, "agent", "live Identity", nil)
	if err != nil {
		t.Fatal(err)
	}
	const otherUID = "00000000-0000-4000-8000-000000000003"
	const pinnedUID = "00000000-0000-4000-8000-000000000004"
	const insertLegacy = `INSERT INTO workload_registration (namespace,name,uid,object)
		VALUES ('workloads',$1,$2,$3::jsonb)`
	const followsName = `{"spec":{"subject":{"identity":{"name":"agent"}}}}`
	const oldPin = `{"spec":{"subject":{"identity":{"name":"agent","uid":"00000000-0000-4000-8000-000000000003"}}}}`
	postgres.Exec(t, db, insertLegacy, "following", firstUID, followsName)
	postgres.Exec(t, db, insertLegacy, "stale-pin", secondUID, oldPin)

	if _, err := provider.UpTo(ctx, 17); err != nil {
		t.Fatal(err)
	}
	if count := postgres.Count(t, db, `SELECT count(*) FROM workload_registration
		WHERE uid=$1 AND subject_identity_name='agent' AND subject_identity_uid IS NULL
		AND object_json::text=object::text`, firstUID); count != 1 {
		t.Fatal("backfill did not preserve the name-following subject and its document")
	}

	checkGuard := func(want ...string) {
		t.Helper()
		_, err := store.Delete(ctx, subject.Name, subject.UID, true)
		var refs *WorkloadRegistrationReferencesError
		if !errors.As(err, &refs) || !reflect.DeepEqual(refs.Names, want) {
			t.Fatalf("Identity deletion guard refs = %v, want %v", err, want)
		}
	}
	checkGuard("workloads/following")
	// Simulate an old writer: only object is set on insert and update.
	postgres.Exec(t, db, `INSERT INTO workload_registration (namespace,name,uid,object)
		VALUES ('workloads','pinned',$1,
			jsonb_build_object('spec',jsonb_build_object('subject',
				jsonb_build_object('identity',jsonb_build_object('name','agent','uid',$2::text)))))`,
		pinnedUID, subject.UID)
	checkGuard("workloads/following", "workloads/pinned")
	postgres.Exec(t, db, `UPDATE workload_registration SET object=$2::jsonb WHERE uid=$1`, firstUID, oldPin)
	checkGuard("workloads/pinned")
	if count := postgres.Count(t, db, `SELECT count(*) FROM workload_registration
		WHERE uid=$1 AND subject_identity_uid=$2 AND object_json::text=object::text`,
		firstUID, uuid.MustParse(otherUID)); count != 1 {
		t.Fatal("legacy update left a stale projection")
	}
	postgres.Exec(t, db, `UPDATE workload_registration SET revoked=true WHERE uid=$1`, pinnedUID)
	if _, err := store.Delete(ctx, subject.Name, subject.UID, false); err != nil {
		t.Fatalf("revoked registration or old pin blocked deletion: %v", err)
	}
}

func TestWorkloadRegistrationJSONCutoverRetainsDataAndAcceptsOpaqueStatus(t *testing.T) {
	ctx := t.Context()
	db := postgres.Open(t, integrationDatabase.Clone(t))
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 17); err != nil {
		t.Fatal(err)
	}
	store := &Store{db: db}
	subject, err := store.Create(ctx, "agent", "live Identity", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.StartPostgresWorkloadRegistrations(ctx); err != nil {
		t.Fatal(err)
	}
	record := fixtureRegistration(t, "pinned", firstUID, subject.UID.String(), true)
	issued := record.Status
	record.Generation, record.Status = 1, workloadapi.WorkloadCredentialStatus{}
	registered, err := store.CreateWorkloadRegistration(ctx, 2, record)
	if err != nil {
		t.Fatal(err)
	}
	before, err := store.WorkloadRegistration(ctx, record.Namespace, record.Name)
	if err != nil {
		t.Fatal(err)
	}

	postgres.Exec(t, db, `ALTER TABLE workload_registration DISABLE TRIGGER workload_registration_mirror_object`)
	postgres.Exec(t, db, `UPDATE workload_registration SET object_json='{}' WHERE uid=$1`, registered.UID)
	postgres.Exec(t, db, `ALTER TABLE workload_registration ENABLE TRIGGER workload_registration_mirror_object`)
	if err := Up(ctx, db); err == nil || !strings.Contains(err.Error(), "workload registration projections disagree") {
		t.Fatalf("cutover failed to report mismatched projections: %v", err)
	}
	postgres.Exec(t, db, `UPDATE workload_registration SET object=object WHERE uid=$1`, registered.UID)
	if err := Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	after, err := store.WorkloadRegistration(ctx, record.Namespace, record.Name)
	if err != nil || !reflect.DeepEqual(after, before) {
		t.Fatalf("cutover changed the stored registration: %v", err)
	}

	issued.ObservedGeneration = 1
	issued.Conditions[0].Message = "before\x00after"
	if err := store.ReportWorkloadRegistration(ctx, 2, record.Namespace, record.Name, registered, issued); err != nil {
		t.Fatal(err)
	}
	got, err := store.WorkloadRegistration(ctx, record.Namespace, record.Name)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Record.Status, issued) {
		t.Fatalf("readback lost the issuer status: %+v", got.Record.Status)
	}
	_, err = store.Delete(ctx, subject.Name, subject.UID, true)
	var refs *WorkloadRegistrationReferencesError
	if !errors.As(err, &refs) || !reflect.DeepEqual(refs.Names, []string{"workloads/pinned"}) {
		t.Fatalf("Identity deletion guard missed the live registration: %v", err)
	}
}
