package grants

import (
	"testing"

	pb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestRejectUnknownConstraints(t *testing.T) {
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
	}
}

func TestCallerIdentityTakesNoConstraints(t *testing.T) {
	policy := &pb.ActionPolicy{Evaluator: &pb.ActionPolicy_CallerIdentity{CallerIdentity: &pb.ActionPolicy_CallerIdentityMode{}}}
	if err := CheckAction(policy); err != nil {
		t.Fatal(err)
	}
	withProfile := proto.CloneOf(policy)
	withProfile.ExecutionProfileId = new("caller")
	withActions := proto.CloneOf(policy)
	withActions.Actions = map[string]*structpb.ListValue{"group": {Values: []*structpb.Value{structpb.NewStringValue("read")}}}
	withUnknown := proto.CloneOf(policy)
	withUnknown.ProtoReflect().SetUnknown([]byte{0x0a, 0x01, 0x78})
	for _, bad := range []*pb.ActionPolicy{withProfile, withActions, withUnknown, {}} {
		if CheckAction(bad) == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestActionPolicyAcceptsMethodCaseOnlyForActionNames(t *testing.T) {
	policy := &pb.ActionPolicy{
		Evaluator: &pb.ActionPolicy_ExactActions{ExactActions: &pb.ActionPolicy_ExactMatch{}},
		Actions:   map[string]*structpb.ListValue{"sessions": {Values: []*structpb.Value{structpb.NewStringValue("ReadMailbox")}}},
	}
	if err := CheckAction(policy); err != nil {
		t.Fatalf("mixed-case Action name rejected: %v", err)
	}
	badGroup := proto.CloneOf(policy)
	badGroup.Actions = map[string]*structpb.ListValue{"Sessions": policy.Actions["sessions"]}
	badAction := proto.CloneOf(policy)
	badAction.Actions = map[string]*structpb.ListValue{"sessions": {Values: []*structpb.Value{structpb.NewStringValue("Read.Mailbox")}}}
	for _, bad := range []*pb.ActionPolicy{badGroup, badAction} {
		if err := CheckAction(bad); err == nil {
			t.Errorf("accepted invalid Action policy %v", bad)
		}
	}
}
