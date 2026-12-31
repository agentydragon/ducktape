package identitystore

import (
	"database/sql"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/types"
)

// fixtureRegistration is an unissued registration of name for subjectUID: a test standing
// declaration's, or bound to a Pod of a test Environment.
func fixtureRegistration(name, subjectUID string, bound bool) registration.Registration {
	record := registration.Registration{
		Namespace: "workloads", Name: name, Holder: registration.Standing{DeclarationUID: "test-declaration-uid"},
		Subject: registration.Identity{Name: "agent", UID: types.UID(subjectUID)},
	}
	if bound {
		record.Holder = registration.Environment{Name: name, UID: "test-environment-uid"}
		record.Binding = registration.Pod{Name: name, UID: firstUID}
	}
	return record
}

// issuedStatus is what the issuer reports once it has issued record a test credential.
func issuedStatus(record registration.Registration) registration.Status {
	return registration.Status{
		ObservedGeneration: record.Generation, CredentialID: "0123456789abcdef0123456789abcdef", SecretName: "svid-" + record.Name,
		Accepted: registration.IncarnationOf(record.Binding), Ready: &registration.Condition{True: true, Reason: "Issued"},
	}
}

func TestWorkloadRegistrationRebindingAndRevocationAreFenced(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	subject, err := store.Create(ctx, "agent", "test", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	created, err := store.CreateWorkloadRegistration(ctx, fixtureRegistration("replaced", subject.UID.String(), true))
	if err != nil {
		t.Fatal(err)
	}
	issued := issuedStatus(created)
	if err := store.ReportWorkloadRegistration(ctx, created, issued); err != nil {
		t.Fatal(err)
	}
	read := func(name string) registration.Registration {
		t.Helper()
		got, err := store.WorkloadRegistration(ctx, created.Namespace, name)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	before := read(created.Name)
	unbound := before
	unbound.Binding = nil
	if err := store.UpdateWorkloadRegistration(ctx, unbound); err != nil {
		t.Fatal(err)
	}
	rebind := read(created.Name)
	rebind.Binding = created.Binding
	if err := store.UpdateWorkloadRegistration(ctx, rebind); err != nil {
		t.Fatal(err)
	}
	rebound := read(created.Name)
	if rebound.Status.CredentialID != "" || rebound.Status.Accepted != nil {
		t.Fatal("restoring the binding brought the old credential back")
	}
	if err := store.ReportWorkloadRegistration(ctx, before, issued); !errors.Is(err, registration.ErrChanged) {
		t.Fatalf("stale issuer write: %v", err)
	}
	if err := store.ReportWorkloadRegistration(ctx, rebound, issuedStatus(rebound)); !errors.Is(err, registration.ErrExists) {
		t.Fatalf("old URI was reissued: %v", err)
	}
	if err := store.RevokeWorkloadRegistration(ctx, rebound); err != nil {
		t.Fatal(err)
	}
	if _, err := store.WorkloadRegistration(ctx, created.Namespace, created.Name); !errors.Is(err, registration.ErrNotFound) {
		t.Fatalf("revoked registration still served: %v", err)
	}
}

func TestWorkloadRegistrationAndIdentityDeletionAreFencedTogether(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	subject, err := store.Create(ctx, "agent", "test", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateWorkloadRegistration(ctx, fixtureRegistration("unpinned", "", false)); err == nil {
		t.Fatal("created a name-only workload registration")
	}
	record := fixtureRegistration("standing", subject.UID.String(), false)
	created, err := store.CreateWorkloadRegistration(ctx, record)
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
	if err := store.RevokeWorkloadRegistration(ctx, created); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Delete(ctx, subject.Name, subject.UID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateWorkloadRegistration(ctx, record); !errors.Is(err, ErrNotFound) {
		t.Fatalf("registered a deleted subject: %v", err)
	}
	next, err := store.Create(ctx, subject.Name, "successor", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateWorkloadRegistration(ctx, record); !errors.Is(err, ErrNotFound) {
		t.Fatalf("successor inherited a stale pin: %v", err)
	}
	record.Subject.UID = types.UID(next.UID.String())
	if _, err := store.CreateWorkloadRegistration(ctx, record); err != nil {
		t.Fatal(err)
	}
}

func TestRevokedRegistrationHistoryMayKeepANullIdentityUID(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	subject, err := store.Create(ctx, "agent", "test", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	uid := uuid.New()
	if _, err := store.db.ExecContext(ctx, `INSERT INTO workload_registration
		(namespace, name, uid, revoked, subject_identity_name, subject_identity_uid)
		VALUES ('workloads', 'revoked-history', $1, true, $2, NULL)`, uid, subject.Name); err != nil {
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

func TestARegistrationWakesTheProvisioner(t *testing.T) {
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
	subject, err := store.Create(ctx, "agent", "test", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	record := fixtureRegistration("fresh", subject.UID.String(), true)
	// Drop a wakeup from the LISTEN connection being established.
	select {
	case <-changes:
	default:
	}
	owner, stop, err := store.SubscribeRegistration("test-environment-uid")
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	other, stopOther, err := store.SubscribeRegistration("other-uid")
	if err != nil {
		t.Fatal(err)
	}
	defer stopOther()
	created, err := store.CreateWorkloadRegistration(ctx, record)
	if err != nil {
		t.Fatal(err)
	}
	channeltest.ReceiveWithin(t, 30*time.Second, changes, "provisioner wakeup after registration")
	channeltest.ReceiveWithin(t, 30*time.Second, owner, "owner wakeup after registration")
	if err := store.RevokeWorkloadRegistration(ctx, created); err != nil {
		t.Fatal(err)
	}
	channeltest.ReceiveWithin(t, 30*time.Second, owner, "owner wakeup after revocation")
	channeltest.ReceiveWithin(t, 30*time.Second, changes, "provisioner wakeup after revocation")
	if _, err := store.CreateWorkloadRegistration(ctx, fixtureRegistration("standing", subject.UID.String(), false)); err != nil {
		t.Fatal(err)
	}
	channeltest.ReceiveWithin(t, 30*time.Second, changes, "provisioner wakeup for a standing registration")
	select {
	case <-owner:
		t.Fatal("standing registration woke the Environment subscriber")
	default:
	}
	select {
	case <-other:
		t.Fatal("woke an unrelated Environment")
	default:
	}
}

func TestIssuerStatusReadsBackAndPinsTheSubject(t *testing.T) {
	ctx := t.Context()
	store := openMigrated(t)
	subject, err := store.Create(ctx, "agent", "live Identity", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	registered, err := store.CreateWorkloadRegistration(ctx, fixtureRegistration("pinned", subject.UID.String(), true))
	if err != nil {
		t.Fatal(err)
	}
	issued := issuedStatus(registered)
	issued.Ready.Message = "test issued message"
	if err := store.ReportWorkloadRegistration(ctx, registered, issued); err != nil {
		t.Fatal(err)
	}
	got, err := store.WorkloadRegistration(ctx, registered.Namespace, registered.Name)
	if err != nil {
		t.Fatal(err)
	}
	want := registered
	want.Revision, want.Status = 2, issued
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("readback = %+v, want %+v", got, want)
	}
	_, err = store.Delete(ctx, subject.Name, subject.UID, true)
	var refs *WorkloadRegistrationReferencesError
	if !errors.As(err, &refs) || !reflect.DeepEqual(refs.Names, []string{"workloads/pinned"}) {
		t.Fatalf("Identity deletion guard missed the live registration: %v", err)
	}
}
