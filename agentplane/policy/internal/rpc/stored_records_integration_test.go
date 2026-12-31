package rpc

import (
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Every write path stores the record proto that holds what PolicyService serves, in both shapes.
func TestWritesStoreRecordProtos(t *testing.T) {
	f, want := writeEveryRecordShape(t)
	checkStoredRecords(t, f.database, want)
	checkTableRecords(t, f.database, want)
}

// Deleting a record, or the Identity that owns a binding, removes its rows from the per-kind tables.
func TestDeletesRemoveTableRows(t *testing.T) {
	f, _ := writeEveryRecordShape(t)
	ctx := testContext(t)
	standing, err := f.provider.GetPolicyBinding(ctx, &policypb.GetPolicyBindingRequest{Name: "standing"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.provider.DeletePolicyBinding(ctx, &policypb.DeletePolicyBindingRequest{RecordUid: standing.GetBinding().GetIdentity().GetUid()}); err != nil {
		t.Fatal(err)
	}
	identity, err := f.operator.GetIdentity(ctx, &policypb.GetIdentityRequest{Name: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.operator.DeleteIdentity(ctx, &policypb.DeleteIdentityRequest{Uid: identity.GetIdentity().GetIdentity().GetUid()}); err != nil {
		t.Fatal(err)
	}
	set, err := f.provider.GetPolicySet(ctx, &policypb.GetPolicySetRequest{Name: "base"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.provider.DeletePolicySet(ctx, &policypb.DeletePolicySetRequest{RecordUid: set.GetPolicySet().GetIdentity().GetUid()}); err != nil {
		t.Fatal(err)
	}
	credential, err := f.provider.GetEgressCredential(ctx, &policypb.GetEgressCredentialRequest{Name: "example"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.provider.DeleteEgressCredential(ctx, &policypb.DeleteEgressCredentialRequest{RecordUid: credential.GetRecord().GetIdentity().GetUid()}); err != nil {
		t.Fatal(err)
	}
	checkStoredRecords(t, f.database, nil)
	checkTableRecords(t, f.database, nil)
}

// writeEveryRecordShape writes through each PolicyService write path and returns the record proto each
// row should store, by UID.
func writeEveryRecordShape(t *testing.T) (policyFixture, map[string]proto.Message) {
	t.Helper()
	f := openPolicyFixture(t)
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
		Condition: &resourcepb.Condition{Type: "EnvironmentReady", Status: "True", Reason: "Applied", Message: "reader\x00message"},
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
	credential, err := f.provider.CreateEgressCredential(ctx, &policypb.CreateEgressCredentialRequest{Name: "example", Spec: testBearerCredentialSpec()})
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]proto.Message{set.GetPolicySet().GetIdentity().GetUid(): &recordspb.PolicySet{
		Generation: 1, Spec: set.GetPolicySet().GetSpec(),
	}}
	for _, name := range []string{"standing", grant.GetBinding().GetIdentity().GetName()} {
		served, err := f.provider.GetPolicyBinding(ctx, &policypb.GetPolicyBindingRequest{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		binding := served.GetBinding()
		want[binding.GetIdentity().GetUid()] = &recordspb.PolicyBinding{
			Generation: binding.GetGeneration(), Labels: binding.GetLabels(),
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
		if !proto.Equal(got, expected) {
			t.Errorf("%s %s record = %v, want %v", kind, uid, prototext.Format(got), prototext.Format(expected))
		}
		seen++
	}
	if err := rows.Err(); err != nil || seen != len(want) {
		t.Fatalf("stored %d of %d records: %v", seen, len(want), err)
	}
}

// checkTableRecords rebuilds each record proto from the per-kind tables. Conditions are compared by type, the
// order a table keeps.
func checkTableRecords(t *testing.T, database string, want map[string]proto.Message) {
	t.Helper()
	db := postgres.Open(t, database)
	got := map[string]proto.Message{}
	scan := func(query string, row func(*sql.Rows) error) {
		t.Helper()
		rows, err := db.QueryContext(t.Context(), query)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			if err := row(rows); err != nil {
				t.Fatal(err)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
	scan("SELECT uid, generation, spec FROM policy_set", func(rows *sql.Rows) error {
		var uid string
		set := &recordspb.PolicySet{Spec: &resourcepb.PolicySetSpec{}}
		var spec []byte
		if err := rows.Scan(&uid, &set.Generation, &spec); err != nil {
			return err
		}
		got[uid] = set
		return proto.Unmarshal(spec, set.Spec)
	})
	scan("SELECT uid, generation, spec FROM egress_credential", func(rows *sql.Rows) error {
		var uid string
		credential := &recordspb.EgressCredential{Spec: &policypb.EgressCredentialSpec{}}
		var spec []byte
		if err := rows.Scan(&uid, &credential.Generation, &spec); err != nil {
			return err
		}
		got[uid] = credential
		return proto.Unmarshal(spec, credential.Spec)
	})
	bindings := map[string]*recordspb.PolicyBinding{}
	scan(`SELECT uid, generation, identity_uid, all_identities, identity_owned, expires_at, grant_idempotency_key,
		grant_request_digest FROM policy_binding`, func(rows *sql.Rows) error {
		var uid string
		var identity, key, digest sql.NullString
		var all, owned bool
		var expires sql.NullTime
		binding := &recordspb.PolicyBinding{Spec: &resourcepb.PolicyBindingSpec{}}
		if err := rows.Scan(&uid, &binding.Generation, &identity, &all, &owned, &expires, &key, &digest); err != nil {
			return err
		}
		if all {
			binding.Spec.Subject = &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}}
		} else {
			binding.Spec.Subject = &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: identity.String}}}
		}
		if owned {
			binding.Labels = map[string]string{resolution.IdentityUIDLabel: identity.String}
		}
		if expires.Valid {
			binding.Spec.ExpiresAt = timestamppb.New(expires.Time)
		}
		if key.Valid {
			binding.Grant = &recordspb.KeyedRequest{IdempotencyKey: key.String, RequestDigest: digest.String}
		}
		bindings[uid], got[uid] = binding, binding
		return nil
	})
	scan("SELECT binding_uid, set_uid FROM policy_binding_set ORDER BY binding_uid, position", func(rows *sql.Rows) error {
		var binding, set string
		if err := rows.Scan(&binding, &set); err != nil {
			return err
		}
		bindings[binding].Spec.PolicySetRefs = append(bindings[binding].Spec.PolicySetRefs, &resourcepb.SetReference{Uid: set})
		return nil
	})
	scan(`SELECT binding_uid, type, status, reason, message, observed_generation, last_transition_time
		FROM policy_binding_condition ORDER BY binding_uid, type`, func(rows *sql.Rows) error {
		var binding string
		var reason, message []byte
		var transition time.Time
		condition := &resourcepb.Condition{}
		if err := rows.Scan(&binding, &condition.Type, &condition.Status, &reason, &message,
			&condition.ObservedGeneration, &transition); err != nil {
			return err
		}
		condition.Reason, condition.Message = string(reason), string(message)
		condition.LastTransitionTime = timestamppb.New(transition)
		if bindings[binding].Status == nil {
			bindings[binding].Status = &resourcepb.Status{}
		}
		bindings[binding].Status.Conditions = append(bindings[binding].Status.Conditions, condition)
		return nil
	})
	if len(got) != len(want) {
		t.Errorf("tables hold %d records, want %d", len(got), len(want))
	}
	for uid, expected := range want {
		if binding, ok := expected.(*recordspb.PolicyBinding); ok && binding.GetStatus() != nil {
			binding = proto.CloneOf(binding)
			slices.SortFunc(binding.Status.Conditions, func(a, b *resourcepb.Condition) int { return strings.Compare(a.GetType(), b.GetType()) })
			expected = binding
		}
		if !proto.Equal(got[uid], expected) {
			t.Errorf("table record %s = %v, want %v", uid, prototext.Format(got[uid]), prototext.Format(expected))
		}
	}
}
