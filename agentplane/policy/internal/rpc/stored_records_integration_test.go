package rpc

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/grants"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Every write path stores the record proto that holds what PolicyService serves.
func TestWritesStoreRecordProtos(t *testing.T) {
	f, want := writeEveryRecordShape(t)
	checkStoredRecords(t, f.database, want)
}

// writeEveryRecordShape writes through each PolicyService write path and returns the record proto each
// row should store, by UID.
func writeEveryRecordShape(t *testing.T) (policyFixture, map[string]proto.Message) {
	t.Helper()
	environment := &environmentRecord{namespace: policyNS, name: "target", uid: uuid.NewString(), identity: "child"}
	f := openPolicyFixture(t, environment)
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
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Name: "agent"}}},
			PolicySetRefs: []*resourcepb.SetReference{{Name: "base"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.environmentController.ReportPolicyBindingCondition(ctx, &policypb.ReportPolicyBindingConditionRequest{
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
		EnvironmentUid: environment.uid, Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Name: "launcher"}}},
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
	want[launcherSet.GetPolicySet().GetIdentity().GetUid()] = &recordspb.PolicySet{
		Generation: 1, Spec: launcherSet.GetPolicySet().GetSpec(), EnvironmentOwner: &policypb.PolicyEnvironmentOwner{Uid: environment.uid},
	}
	for _, name := range []string{"standing", grant.GetBinding().GetIdentity().GetName(), "target.launcher"} {
		served, err := f.provider.GetPolicyBinding(ctx, &policypb.GetPolicyBindingRequest{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		binding := served.GetBinding()
		want[binding.GetIdentity().GetUid()] = &recordspb.PolicyBinding{
			Generation: binding.GetGeneration(), Labels: binding.GetLabels(), EnvironmentOwner: binding.GetEnvironmentOwner(),
			Spec: binding.GetSpec(), Status: binding.GetStatus(),
		}
	}
	keyed := want[grant.GetBinding().GetIdentity().GetUid()].(*recordspb.PolicyBinding)
	unkeyed := proto.CloneOf(grantRequest)
	unkeyed.IdempotencyKey = ""
	if keyed.Grant, err = keyedGrant(grantRequest.IdempotencyKey, unkeyed); err != nil {
		t.Fatal(err)
	}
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
		if set, ok := expected.(*recordspb.PolicySet); ok {
			set.Spec, err = grants.Typed(set.Spec)
			if err != nil {
				t.Fatal(err)
			}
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
