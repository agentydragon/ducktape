package identitystore

// CLEANUP(added 2026-12-22): Delete this file with the object column and its trigger, once every
// Policy Controller replica runs the Goose 37 queries.

import (
	"database/sql"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/reference"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/google/uuid"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func legacyRegistrations(subjectUID string) []*workloadapi.WorkloadCredential {
	subject := workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: "agent", UID: types.UID(subjectUID)}}
	pod := &workloadapi.Binding{PodUID: "test-pod-uid"}
	vmi := &workloadapi.Binding{VMIUID: "test-vmi-uid"}
	return []*workloadapi.WorkloadCredential{
		{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "workloads", Name: "issued-sandbox", UID: firstUID, Generation: 2,
				Labels: map[string]string{reference.SandboxLabel: "issued-sandbox", reference.SandboxUIDLabel: "test-sandbox-uid"},
			},
			Spec: workloadapi.WorkloadCredentialSpec{Subject: subject, Binding: pod, Pod: &workloadapi.PodRef{Name: "test-pod", UID: pod.PodUID}},
			Status: workloadapi.WorkloadCredentialStatus{
				ObservedGeneration: 2, CredentialID: "0123456789abcdef0123456789abcdef",
				URI:        "spiffe://agentplane/workloads/issued-sandbox/0123456789abcdef0123456789abcdef",
				SecretName: "svid-issued-sandbox-0123456789abcdef0123456789abcdef", AcceptedBinding: pod,
				Conditions: []metav1.Condition{{Type: workloadapi.ConditionReady, Status: metav1.ConditionTrue, Reason: "Issued", Message: "test message", ObservedGeneration: 2}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "workloads", Name: "requested-box", UID: secondUID, Generation: 1,
				Labels: map[string]string{
					requester.UnownedLabel: "true", requester.ActionBoxIdentityLabel: "agent", requester.ActionBoxIdentityUIDLabel: subjectUID,
				},
			},
			Spec: workloadapi.WorkloadCredentialSpec{Subject: subject, Binding: vmi},
		},
		{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "workloads", Name: "pending-standing", UID: "00000000-0000-0000-0000-000000000003", Generation: 1,
				Labels: map[string]string{requester.UnownedLabel: "true", StandingWorkloadLabel: "test-declaration-uid"},
			},
			Spec: workloadapi.WorkloadCredentialSpec{Subject: subject},
			Status: workloadapi.WorkloadCredentialStatus{
				ObservedGeneration: 1, CredentialID: "fedcba9876543210fedcba9876543210",
				URI:        "spiffe://agentplane/workloads/pending-standing/fedcba9876543210fedcba9876543210",
				SecretName: "svid-pending-standing",
				Conditions: []metav1.Condition{{Type: workloadapi.ConditionReady, Status: metav1.ConditionFalse, Reason: "CertificatePending", ObservedGeneration: 1}},
			},
		},
	}
}

func TestLegacyRegistrationsReadBackFromTypedColumns(t *testing.T) {
	ctx := t.Context()
	dsn := integrationDatabase.Clone(t)
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 36); err != nil {
		t.Fatal(err)
	}
	subjectUID := uuid.NewString()
	if err := insertIdentity(t, db, subjectUID, "agent", nil); err != nil {
		t.Fatal(err)
	}
	if err := exec(t, db, `UPDATE workload_registration_authority SET phase='postgres', epoch=2`); err != nil {
		t.Fatal(err)
	}
	legacy := legacyRegistrations(subjectUID)
	for _, record := range legacy {
		object, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		if err := exec(t, db, `INSERT INTO workload_registration
			(namespace, name, uid, object, revoked, subject_identity_name, subject_identity_uid)
			VALUES ($1, $2, $3, $4, false, 'agent', $5)`, record.Namespace, record.Name, record.UID, object, subjectUID); err != nil {
			t.Fatal(err)
		}
	}
	if err := exec(t, db, `INSERT INTO workload_registration
		(namespace, name, uid, object, revoked, subject_identity_name, subject_identity_uid)
		VALUES ('workloads', 'revoked-history', $1, '{}'::json, true, 'agent', NULL)`, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	store, err := Open(ctx, dsn, 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for _, want := range legacy {
		got, err := store.WorkloadRegistration(ctx, want.Namespace, want.Name)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got.Record, want) {
			t.Fatalf("migrated %s:\n got %+v\nwant %+v", want.Name, got.Record, want)
		}
	}
}

func TestOlderReplicasReadTypedRegistrationsButCannotWriteThem(t *testing.T) {
	ctx := t.Context()
	store := openMigrated(t)
	subject, err := store.Create(ctx, "agent", "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.StartPostgresWorkloadRegistrations(ctx); err != nil {
		t.Fatal(err)
	}
	for _, record := range legacyRegistrations(subject.UID.String()) {
		issued := record.Status
		record.Generation, record.Status = 1, workloadapi.WorkloadCredentialStatus{}
		version, err := store.CreateWorkloadRegistration(ctx, 2, record)
		if err != nil {
			t.Fatal(err)
		}
		if issued.CredentialID != "" {
			issued.ObservedGeneration, issued.Conditions[0].ObservedGeneration = 1, 1
			if err := store.ReportWorkloadRegistration(ctx, 2, record.Namespace, record.Name, version, issued); err != nil {
				t.Fatal(err)
			}
		}
		got, err := store.WorkloadRegistration(ctx, record.Namespace, record.Name)
		if err != nil {
			t.Fatal(err)
		}
		var object []byte
		if err := store.db.QueryRowContext(ctx, `SELECT object FROM workload_registration WHERE uid=$1`, record.UID).Scan(&object); err != nil {
			t.Fatal(err)
		}
		var older workloadapi.WorkloadCredential
		if err := json.Unmarshal(object, &older); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(&older, got.Record) {
			t.Fatalf("an older replica reads %s as\n%+v\nnot\n%+v", record.Name, &older, got.Record)
		}
	}
	constraintViolation(t, exec(t, store.db, `UPDATE workload_registration SET object='{}'::json, revision=revision+1 WHERE uid=$1`, firstUID), "23514")
	constraintViolation(t, exec(t, store.db, `INSERT INTO workload_registration
		(namespace, name, uid, object, revoked, subject_identity_name, subject_identity_uid)
		VALUES ('workloads', 'older-writer', $1, '{}'::json, false, $2, $3)`, uuid.NewString(), subject.Name, subject.UID), "23514")
	if err := exec(t, store.db, `UPDATE workload_registration SET revoked=true, revision=revision+1 WHERE uid=$1`, firstUID); err != nil {
		t.Fatalf("an older replica's revocation: %v", err)
	}
}
