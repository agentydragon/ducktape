package rpc

import (
	"testing"
	"time"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Every write path stores the record proto beside the JSON, holding what PolicyService serves.
func TestWritesStoreRecordProtos(t *testing.T) {
	f, want := writeEveryRecordShape(t)
	checkStoredRecords(t, f.database, want)
}

// The startup backfill gives a row written without a record proto the one its writer would store.
func TestBackfillMatchesWriters(t *testing.T) {
	f, want := writeEveryRecordShape(t)
	db := postgres.Open(t, f.database)
	if _, err := db.ExecContext(t.Context(), "UPDATE policy_object SET record = NULL"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "DELETE FROM policy_controller_goose_version WHERE version_id = 37"); err != nil {
		t.Fatal(err)
	}
	if err := migrate.Run(t.Context(), f.database, identitystore.Up); err != nil {
		t.Fatal(err)
	}
	checkStoredRecords(t, f.database, want)
}

// writeEveryRecordShape writes through each PolicyService write path and returns the record proto each
// row should store, by UID.
func writeEveryRecordShape(t *testing.T) (policyFixture, map[string]proto.Message) {
	t.Helper()
	sandbox := &sandboxRecord{namespace: policyNS, name: "target", uid: uuid.NewString(), identity: "child"}
	f := openPolicyFixture(t, sandbox)
	ctx := testContext(t)
	set, err := f.provider.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{Name: "base", Spec: egressPolicySpec("example.org")})
	if err != nil {
		t.Fatal(err)
	}
	identity, err := f.operator.CreateIdentity(ctx, &policypb.CreateIdentityRequest{Name: "agent", Description: "bound"})
	if err != nil {
		t.Fatal(err)
	}
	identityUID := identity.GetIdentity().GetIdentity().GetUid()
	standing, err := f.provider.CreatePolicyBinding(ctx, &policypb.CreatePolicyBindingRequest{
		Name: "standing", Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Name: "agent"}},
			PolicySetRefs: []*resourcepb.SetReference{{Name: "base"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.sandboxController.ReportPolicyBindingCondition(ctx, &policypb.ReportPolicyBindingConditionRequest{
		Name: "standing", Uid: standing.GetBinding().GetIdentity().GetUid(), Generation: 1,
		Condition: &resourcepb.Condition{Type: "EnvironmentReady", Status: "True", Reason: "Applied"},
	}); err != nil {
		t.Fatal(err)
	}
	grantRequest := &policypb.GrantIdentityPolicyBindingRequest{
		IdentityName: "agent", IdentityUid: identityUID, PolicySets: []string{"base"},
		ExpiresAt: timestamppb.New(time.Now().Add(time.Hour)), IdempotencyKey: "launch",
	}
	grant, err := f.actions.GrantIdentityPolicyBinding(ctx, grantRequest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.actions.PutSandboxLauncherGrant(ctx, &policypb.PutSandboxLauncherGrantRequest{
		EnvironmentUid: sandbox.uid, Subject: &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Name: "launcher"}},
		IdentityUid: f.launcherIdentity(t, "launcher"), ExecutionIdentityUid: f.launcherIdentity(t, "child"),
		Grants: []string{"session_read"},
	}); err != nil {
		t.Fatal(err)
	}
	credential, err := f.provider.CreateEgressCredential(ctx, &policypb.CreateEgressCredentialRequest{Name: "example", Spec: testBearerCredentialSpec()})
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]proto.Message{set.GetPolicySet().GetIdentity().GetUid(): &recordspb.PolicySet{
		Generation: 1, Spec: set.GetPolicySet().GetSpec(),
	}}
	launcherSet, err := f.provider.GetPolicySet(ctx, &policypb.GetPolicySetRequest{Name: "target.launcher"})
	if err != nil {
		t.Fatal(err)
	}
	launcherBinding, err := f.provider.GetPolicyBinding(ctx, &policypb.GetPolicyBindingRequest{Name: "target.launcher"})
	if err != nil {
		t.Fatal(err)
	}
	want[launcherSet.GetPolicySet().GetIdentity().GetUid()] = &recordspb.PolicySet{
		Generation: 1, Spec: launcherSet.GetPolicySet().GetSpec(), OwnerReferences: launcherBinding.GetBinding().GetOwnerReferences(),
	}
	for _, name := range []string{"standing", grant.GetBinding().GetIdentity().GetName(), "target.launcher"} {
		served, err := f.provider.GetPolicyBinding(ctx, &policypb.GetPolicyBindingRequest{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		binding := served.GetBinding()
		want[binding.GetIdentity().GetUid()] = &recordspb.PolicyBinding{
			Generation: binding.GetGeneration(), Labels: binding.GetLabels(), OwnerReferences: binding.GetOwnerReferences(),
			Spec: binding.GetSpec(), Status: binding.GetStatus(),
		}
	}
	keyed := want[grant.GetBinding().GetIdentity().GetUid()].(*recordspb.PolicyBinding)
	unkeyed := proto.CloneOf(grantRequest)
	unkeyed.IdempotencyKey = ""
	digest, err := idempotencyRecord(grantRequest.IdempotencyKey, unkeyed)
	if err != nil {
		t.Fatal(err)
	}
	keyed.Grant = &recordspb.KeyedRequest{IdempotencyKey: "launch", RequestDigest: digest[requestDigestAnnotation]}
	want[credential.GetRecord().GetIdentity().GetUid()] = &recordspb.EgressCredential{
		Generation: 1, Spec: credential.GetRecord().GetSpec(),
	}
	return f, want
}

func checkStoredRecords(t *testing.T, database string, want map[string]proto.Message) {
	t.Helper()
	rows, err := postgres.Open(t, database).QueryContext(t.Context(), "SELECT kind, uid, record FROM policy_object")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var kind identitystore.PolicyKind
		var uid string
		var record []byte
		if err := rows.Scan(&kind, &uid, &record); err != nil {
			t.Fatal(err)
		}
		expected, ok := want[uid]
		if !ok {
			t.Fatalf("unexpected %s %s", kind, uid)
		}
		got := expected.ProtoReflect().New().Interface()
		if err := proto.Unmarshal(record, got); err != nil {
			t.Fatalf("%s %s record: %v", kind, uid, err)
		}
		if !proto.Equal(got, expected) {
			t.Errorf("%s %s record = %v, want %v", kind, uid, prototext.Format(got), prototext.Format(expected))
		}
		seen++
	}
	if err := rows.Err(); err != nil || seen != len(want) {
		t.Fatalf("stored %d of %d records: %v", seen, len(want), err)
	}
}

// A write fails rather than keep metadata in the JSON alone.
func TestStoredRecordRefusesUnstoredMetadata(t *testing.T) {
	deleted := metav1.Now()
	for name, object := range map[string]policyObject{
		"finalizer":        &policyapi.PolicyBinding{ObjectMeta: metav1.ObjectMeta{Finalizers: []string{"fixture.test/hold"}}},
		"deletion":         &policyapi.PolicySet{ObjectMeta: metav1.ObjectMeta{DeletionTimestamp: &deleted}},
		"set label":        &policyapi.PolicySet{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"fixture.test/label": "x"}}},
		"other annotation": &policyapi.PolicyBinding{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{"fixture.test/note": "x"}}},
		"partial grant":    &policyapi.PolicyBinding{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{idempotencyKeyAnnotation: "launch"}}},
	} {
		if _, err := StoredPolicy(object); err == nil {
			t.Errorf("%s: stored", name)
		}
	}
}
