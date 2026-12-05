package identitystore

import (
	"errors"
	"reflect"
	"testing"
	"time"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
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

func TestWorkloadRegistrationImportPreservesLiveRecordsAndRejectsPartialSnapshot(t *testing.T) {
	store, _ := openMigrated(t)
	ctx := t.Context()
	bound := fixtureRegistration(t, "bound", firstUID, secondUID, true)
	standing := fixtureRegistration(t, "standing", secondUID, "", false)
	deleting := fixtureRegistration(t, "deleted", "00000000-0000-0000-0000-000000000003", secondUID, true)
	now := metav1.Now()
	deleting.DeletionTimestamp = &now
	if _, err := store.WorkloadRegistration(ctx, bound.Namespace, bound.Name); !errors.Is(err, ErrRegistrationFenced) {
		t.Fatalf("schema install selected PostgreSQL: %v", err)
	}
	if err := store.ImportFrozenWorkloadRegistrations(ctx, 1, "snapshot", []*workloadapi.WorkloadCredential{bound, bound}); !errors.Is(err, ErrRegistrationExists) {
		t.Fatalf("duplicate import = %v", err)
	}
	state, err := store.RegistrationAuthority(ctx)
	if err != nil || state != (RegistrationAuthority{Phase: "kubernetes", Epoch: 1}) {
		t.Fatalf("failed import advanced authority: %+v, %v", state, err)
	}
	if err := store.ImportFrozenWorkloadRegistrations(ctx, 1, "snapshot", []*workloadapi.WorkloadCredential{bound, standing, deleting}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []*workloadapi.WorkloadCredential{bound, standing} {
		got, err := store.WorkloadRegistration(ctx, want.Namespace, want.Name)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(want, got.Record) {
			t.Errorf("changed registration on import: want %+v, got %+v", want, got.Record)
		}
	}
	if _, err := store.WorkloadRegistration(ctx, deleting.Namespace, deleting.Name); !errors.Is(err, ErrRegistrationNotFound) {
		t.Fatalf("deleting credential survived import: %v", err)
	}
}

func TestWorkloadRegistrationRevocationAndRollbackStayFenced(t *testing.T) {
	store, _ := openMigrated(t)
	ctx := t.Context()
	subject, err := store.Create(ctx, "agent", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	old := fixtureRegistration(t, "replaced", firstUID, subject.UID.String(), true)
	kept := fixtureRegistration(t, "kept", secondUID, "", false)
	if err := store.ImportFrozenWorkloadRegistrations(ctx, 1, "snapshot", []*workloadapi.WorkloadCredential{old, kept}); err != nil {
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
	if err := store.ReportWorkloadRegistration(ctx, 2, old.Namespace, old.Name, before.Version, old.Status); !errors.Is(err, ErrRegistrationChanged) {
		t.Fatalf("stale issuer write: %v", err)
	}
	replay := *old.Status.DeepCopy()
	replay.ObservedGeneration = rebound.Record.Generation
	if err := store.ReportWorkloadRegistration(ctx, 2, old.Namespace, old.Name, rebound.Version, replay); !errors.Is(err, ErrRegistrationExists) {
		t.Fatalf("old URI was reissued: %v", err)
	}
	if err := store.RevokeWorkloadRegistration(ctx, 2, rebound.Version); err != nil {
		t.Fatal(err)
	}
	export, err := store.FreezeWorkloadRegistrations(ctx, 2)
	if err != nil || len(export) != 1 || export[0].Record.Status.URI != kept.Status.URI {
		t.Fatalf("rollback exported anything but the live credential: %v, %v", export, err)
	}
	if _, err := store.WorkloadRegistration(ctx, kept.Namespace, kept.Name); !errors.Is(err, ErrRegistrationFenced) {
		t.Fatalf("frozen registration still served: %v", err)
	}
	unexpectedWrite := func() error {
		t.Error("fenced epoch reached the Kubernetes provisioning mutation")
		return nil
	}
	if err := store.WithPostgresWorkloadAuthority(ctx, 2, unexpectedWrite); !errors.Is(err, ErrRegistrationFenced) {
		t.Fatalf("frozen epoch was permitted to provision: %v", err)
	}
	if err := store.ResumeWorkloadRegistrations(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if err := store.WithPostgresWorkloadAuthority(ctx, 2, unexpectedWrite); !errors.Is(err, ErrRegistrationFenced) {
		t.Fatalf("stale epoch was permitted to provision: %v", err)
	}
	wrote := false
	if err := store.WithPostgresWorkloadAuthority(ctx, 4, func() error { wrote = true; return nil }); err != nil || !wrote {
		t.Fatalf("resumed epoch could not provision: wrote=%v, error=%v", wrote, err)
	}
	if err := store.RevokeWorkloadRegistration(ctx, 2, read(kept.Name).Version); !errors.Is(err, ErrRegistrationFenced) {
		t.Fatalf("old epoch changed restored authority: %v", err)
	}
	if err := store.ImportFrozenWorkloadRegistrations(ctx, 4, "old-snapshot", []*workloadapi.WorkloadCredential{old}); !errors.Is(err, ErrRegistrationFenced) {
		t.Fatalf("old Kubernetes snapshot was replayed: %v", err)
	}
	if _, err := store.WorkloadRegistration(ctx, old.Namespace, old.Name); !errors.Is(err, ErrRegistrationNotFound) {
		t.Fatalf("rollback resurrected the revoked credential: %v", err)
	}
}

func TestWorkloadRegistrationAndIdentityDeletionAreFencedTogether(t *testing.T) {
	store, _ := openMigrated(t)
	ctx := t.Context()
	subject, err := store.Create(ctx, "agent", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ImportFrozenWorkloadRegistrations(ctx, 1, "snapshot", nil); err != nil {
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

func TestFreshPostgresRegistrationsRefuseAFrozenStore(t *testing.T) {
	store, _ := openMigrated(t)
	ctx := t.Context()
	if err := store.ImportFrozenWorkloadRegistrations(ctx, 1, "snapshot", []*workloadapi.WorkloadCredential{
		fixtureRegistration(t, "standing", firstUID, "", false),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.FreezeWorkloadRegistrations(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if err := store.StartPostgresWorkloadRegistrations(ctx); !errors.Is(err, ErrRegistrationFenced) {
		t.Fatalf("fresh start over a frozen store = %v", err)
	}
}
