package grants

import (
	"testing"

	pb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestPreserveConstraintsAndPositions(t *testing.T) {
	spec := &pb.PolicySetDeclaration{Rules: []*pb.Rule{
		{Type: "environment", Operations: []string{"bind_session", "read"}, Environments: []*pb.EnvironmentSelector{
			{BoundIdentity: &pb.BoundIdentitySelector{Self: true}, Sandbox: &pb.SandboxTarget{Uid: "sandbox"}},
			{BoundIdentity: &pb.BoundIdentitySelector{Uid: "identity"}},
		}},
		{Type: "storage_pool", Operations: []string{"read"}},
		{Type: "egress", Hosts: []string{"example.org"}, Paths: []string{"/public"}, CredentialRef: &pb.CredentialRef{Uid: "pin"}},
	}}
	got, err := Compile(spec)
	if err != nil {
		t.Fatal(err)
	}
	if got.Grants[0].GetEnvironment().Operations[0] != pb.EnvironmentAccess_OPERATION_BIND_SESSION ||
		got.Grants[1].GetReadStoragePoolInventory() == nil || got.Grants[2].GetHttp().CredentialRef.Uid != "pin" {
		t.Fatalf("wrong grants: %v", got)
	}
	back, err := DigestInput(got)
	if err != nil || !proto.Equal(spec, back) {
		t.Fatalf("lost constraints: %v, %v", back, err)
	}
}

func TestRefuseLossyConversion(t *testing.T) {
	for _, r := range []*pb.Rule{
		{Type: "storage_pool", Operations: []string{"read"}, Targets: &pb.SandboxTargets{}},
		{Type: "storage_pool", Operations: []string{"write"}},
		{Type: "environment", Operations: []string{"read", "read"}},
		{Type: "session_access", Operations: []string{"resume"}},
	} {
		if _, err := Compile(&pb.PolicySetDeclaration{Rules: []*pb.Rule{r}}); err == nil {
			t.Errorf("accepted %v", r)
		}
	}
	future := &pb.ReadStoragePoolInventory{}
	future.ProtoReflect().SetUnknown([]byte{8, 1})
	for _, g := range []*pb.Grant{
		{},
		{Permission: &pb.Grant_ReadStoragePoolInventory{ReadStoragePoolInventory: future}},
		{Permission: &pb.Grant_Environment{Environment: &pb.EnvironmentAccess{Operations: []pb.EnvironmentAccess_Operation{123}}}},
	} {
		if err := Check(g); err == nil {
			t.Errorf("reader accepted %v", g)
		}
		if _, err := DigestInput(&pb.PolicySetSpec{Grants: []*pb.Grant{g}}); err == nil {
			t.Errorf("accepted %v", g)
		}
	}
}

func TestCallerIdentityTakesNoConstraints(t *testing.T) {
	declaration := &pb.ActionPolicy{Type: "caller_identity"}
	typed, err := UpgradeAction(declaration)
	if err != nil || typed.GetCallerIdentity() == nil || !proto.Equal(declaration, actionDeclaration(typed)) {
		t.Fatalf("caller identity conversion: %v, %v", typed, err)
	}
	for _, policy := range []*pb.ActionPolicy{declaration, typed} {
		withProfile := proto.CloneOf(policy)
		withProfile.ExecutionProfileId = new("caller")
		withActions := proto.CloneOf(policy)
		withActions.Actions = map[string]*structpb.ListValue{"group": {Values: []*structpb.Value{structpb.NewStringValue("read")}}}
		for _, bad := range []*pb.ActionPolicy{withProfile, withActions} {
			if _, err := UpgradeAction(bad); err == nil {
				t.Errorf("accepted %v", bad)
			}
		}
	}
}

func TestActionEvaluatorCompatibility(t *testing.T) {
	profile := "caller"
	for _, old := range []*pb.ActionPolicy{
		{Type: "exact_actions"},
		{Type: "argument_schema", Schema: &structpb.Struct{}},
		{Type: "github_repository", Owner: "org", Repository: "repo"},
		{Type: "github_public_repository"},
		{Type: "home_assistant_entity_control", Entities: map[string]*structpb.ListValue{"light.lamp": {Values: []*structpb.Value{structpb.NewStringValue("turn_on")}}}},
	} {
		old.Actions = map[string]*structpb.ListValue{"group": {Values: []*structpb.Value{structpb.NewStringValue("read")}}}
		old.ExecutionProfileId = &profile
		typed, err := UpgradeAction(old)
		if err != nil {
			t.Fatal(err)
		}
		again, err := UpgradeAction(typed)
		if err != nil || typed.Type != "" || !proto.Equal(old, actionDeclaration(again)) {
			t.Fatalf("lost constraints: %v: %v", old, err)
		}
		before := &pb.PolicySetDeclaration{Rules: []*pb.Rule{{Type: "action_auto_approve", Policy: old}}}
		spec, err := Compile(before)
		if err != nil {
			t.Fatal(err)
		}
		digest, err := DigestInput(spec)
		if err != nil || !proto.Equal(digest, before) || !proto.Equal(spec.Grants[0].GetAutoApprove(), typed) {
			t.Fatalf("changed digest input: %v: %v", digest, err)
		}
		typed.Type = old.Type
		if _, err := UpgradeAction(typed); err == nil {
			t.Errorf("accepted mixed evaluator %v", typed)
		}
	}
	for _, bad := range []*pb.ActionPolicy{{Type: "future"}, {Type: "exact_actions", Owner: "extra"}, {Type: "argument_schema"}, {Type: "github_repository", Owner: "org"}} {
		if _, err := UpgradeAction(bad); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestLiveEvaluatorRejectsLegacyAndMixedFields(t *testing.T) {
	a := &pb.ActionPolicy{Type: "caller_identity"}
	if CheckAction(a) == nil {
		t.Fatal("legacy evaluator accepted")
	}
	typed, err := UpgradeAction(a)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckAction(typed); err != nil {
		t.Fatal(err)
	}
	typed.Type = a.Type
	if CheckAction(typed) == nil {
		t.Fatal("mixed evaluator accepted")
	}
}
