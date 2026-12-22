package identitystore

import (
	"database/sql"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/reference"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"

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
			Labels: map[string]string{requester.UnownedLabel: "true", StandingWorkloadLabel: "test-declaration-uid"},
		},
		Spec: workloadapi.WorkloadCredentialSpec{
			Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: "agent", UID: types.UID(subjectUID)}},
		},
		Status: workloadapi.WorkloadCredentialStatus{
			CredentialID: id.CredentialID, URI: uri, SecretName: "svid-" + name, ObservedGeneration: 3,
			Conditions: []metav1.Condition{{Type: workloadapi.ConditionReady, Status: metav1.ConditionTrue, Reason: "Issued", ObservedGeneration: 3}},
		},
	}
	if bound {
		record.Labels = map[string]string{reference.SandboxLabel: name, reference.SandboxUIDLabel: "test-sandbox-uid"}
		record.Spec.Binding = &workloadapi.Binding{PodUID: firstUID}
		record.Spec.Pod = &workloadapi.PodRef{Name: name, UID: firstUID}
		record.Status.AcceptedBinding = record.Spec.Binding.DeepCopy()
	}
	return record
}

func TestWorkloadRegistrationRebindingAndRevocationAreFenced(t *testing.T) {
	store := openMigrated(t)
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
	issued.ObservedGeneration, issued.Conditions[0].ObservedGeneration = 1, 1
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
	replay.ObservedGeneration, replay.Conditions[0].ObservedGeneration = rebound.Record.Generation, rebound.Record.Generation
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
	store := openMigrated(t)
	ctx := t.Context()
	subject, err := store.Create(ctx, "agent", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.StartPostgresWorkloadRegistrations(ctx); err != nil {
		t.Fatal(err)
	}
	unpinned := fixtureRegistration(t, "unpinned", secondUID, "", false)
	unpinned.Generation = 1
	unpinned.Status = workloadapi.WorkloadCredentialStatus{}
	if _, err := store.CreateWorkloadRegistration(ctx, 2, unpinned); err == nil {
		t.Fatal("created a name-only workload registration")
	}
	record := fixtureRegistration(t, "standing", firstUID, subject.UID.String(), false)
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
			t.Fatalf("Identity deletion with a pinned registration = %v", err)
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

func TestRevokedRegistrationHistoryMayKeepANullIdentityUID(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	subject, err := store.Create(ctx, "agent", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	uid := uuid.New()
	if _, err := store.db.ExecContext(ctx, `INSERT INTO workload_registration
		(namespace, name, uid, revoked, subject_identity_name, subject_identity_uid, object)
		VALUES ('workloads', 'revoked-history', $1, true, $2, NULL, '{}'::json)`, uid, subject.Name); err != nil {
		t.Fatalf("insert revoked history with its prior NULL pin: %v", err)
	}
	if _, err := store.Delete(ctx, subject.Name, subject.UID, false); err != nil {
		t.Fatalf("revoked history blocked Identity deletion: %v", err)
	}
	var retainedUID sql.NullString
	var revoked bool
	if err := store.db.QueryRowContext(ctx, `SELECT subject_identity_uid::text, revoked FROM workload_registration WHERE uid=$1`, uid).Scan(&retainedUID, &revoked); err != nil {
		t.Fatal(err)
	}
	if retainedUID.Valid || !revoked {
		t.Fatalf("revoked history changed: subject UID=%+v revoked=%t", retainedUID, revoked)
	}
}

func TestFreshPostgresRegistrationsStartEmptyAndWakeTheProvisioner(t *testing.T) {
	store := openMigrated(t)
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
	channeltest.ReceiveWithin(t, 30*time.Second, changes, "provisioner wakeup after registration")
}

func TestIssuerStatusReadsBackAndPinsTheSubject(t *testing.T) {
	ctx := t.Context()
	store := openMigrated(t)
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
	issued.ObservedGeneration, issued.Conditions[0].ObservedGeneration = 1, 1
	issued.Conditions[0].Message = "test issued message"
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
