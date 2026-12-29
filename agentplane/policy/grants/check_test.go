package grants

import (
	"testing"

	pb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyspec"
	"google.golang.org/protobuf/encoding/protojson"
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
	withActionsV2 := proto.CloneOf(policy)
	withActionsV2.ActionsV2 = map[string]*pb.ActionNames{"group": policyspec.TypedActionNames("read")}
	withUnknown := proto.CloneOf(policy)
	withUnknown.ProtoReflect().SetUnknown([]byte{0x0a, 0x01, 0x78})
	for _, bad := range []*pb.ActionPolicy{withProfile, withActions, withActionsV2, withUnknown, {}} {
		if CheckAction(bad) == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestActionPolicyListReadersAcceptLegacyOrTypedAndRejectDivergence(t *testing.T) {
	legacy := &pb.ActionPolicy{
		Evaluator: &pb.ActionPolicy_ExactActions{ExactActions: &pb.ActionPolicy_ExactMatch{}},
		Actions:   map[string]*structpb.ListValue{"group": {Values: []*structpb.Value{structpb.NewStringValue("read")}}},
	}
	typed := &pb.ActionPolicy{
		Evaluator: &pb.ActionPolicy_ExactActions{ExactActions: &pb.ActionPolicy_ExactMatch{}},
		ActionsV2: map[string]*pb.ActionNames{"group": policyspec.TypedActionNames("read")},
	}
	matching := proto.CloneOf(legacy)
	matching.ActionsV2 = typed.ActionsV2
	divergent := proto.CloneOf(matching)
	divergent.ActionsV2["group"] = &pb.ActionNames{Names: []string{"read", "write"}}
	for name, policy := range map[string]*pb.ActionPolicy{"legacy": legacy, "typed": typed, "matching dual write": matching} {
		if err := CheckAction(policy); err != nil {
			t.Errorf("%s representation: %v", name, err)
		}
	}
	if err := CheckAction(divergent); err == nil {
		t.Fatal("accepted divergent legacy and typed action lists")
	}
	unknownTyped := proto.CloneOf(typed)
	unknownTyped.ActionsV2["group"].ProtoReflect().SetUnknown([]byte{0x10, 0x01})
	if err := CheckAction(unknownTyped); err == nil {
		t.Fatal("accepted unknown fields inside typed action names")
	}

	legacyEntity := &pb.ActionPolicy{
		Evaluator: &pb.ActionPolicy_HomeAssistantEntityControl{HomeAssistantEntityControl: &pb.ActionPolicy_EntityControl{
			Entities: map[string]*structpb.ListValue{"light.office": {Values: []*structpb.Value{structpb.NewStringValue("turn_on")}}},
		}},
		Actions: map[string]*structpb.ListValue{"ha": {Values: []*structpb.Value{structpb.NewStringValue("ha_call_service")}}},
	}
	typedEntity := proto.CloneOf(legacyEntity)
	typedEntity.GetHomeAssistantEntityControl().Entities = nil
	typedEntity.GetHomeAssistantEntityControl().EntitiesV2 = map[string]*pb.EntityServices{"light.office": policyspec.TypedEntityServices("turn_on")}
	if err := CheckAction(typedEntity); err != nil {
		t.Fatalf("typed entity services: %v", err)
	}
	dualEntity := proto.CloneOf(legacyEntity)
	dualEntity.GetHomeAssistantEntityControl().EntitiesV2 = typedEntity.GetHomeAssistantEntityControl().EntitiesV2
	if err := CheckAction(dualEntity); err != nil {
		t.Fatalf("matching dual entity services: %v", err)
	}
	for input, want := range map[*pb.ActionPolicy]*pb.ActionPolicy{legacyEntity: dualEntity, typedEntity: typedEntity, dualEntity: dualEntity} {
		got := proto.CloneOf(input)
		if err := AddTypedLists(got); err != nil || !proto.Equal(got.GetHomeAssistantEntityControl(), want.GetHomeAssistantEntityControl()) {
			t.Fatalf("completed entity services = %v, %v", got, err)
		}
	}
	dualEntity.GetHomeAssistantEntityControl().EntitiesV2["light.office"] = policyspec.TypedEntityServices("turn_on", "unlock")
	if err := CheckAction(dualEntity); err == nil {
		t.Fatal("accepted divergent legacy and typed entity services")
	}
	unknownEntity := proto.CloneOf(typedEntity)
	unknownEntity.GetHomeAssistantEntityControl().EntitiesV2["light.office"].ProtoReflect().SetUnknown([]byte{0x10, 0x01})
	if err := CheckAction(unknownEntity); err == nil {
		t.Fatal("accepted unknown fields inside typed entity services")
	}
	unknownEntityControl := proto.CloneOf(legacyEntity)
	unknownEntityControl.GetHomeAssistantEntityControl().ProtoReflect().SetUnknown([]byte{0x18, 0x01})
	if err := CheckAction(unknownEntityControl); err == nil {
		t.Fatal("accepted unknown Home Assistant entity-control fields")
	}
}

func TestActionPolicyListWireNumbersStayDistinct(t *testing.T) {
	actionFields := (&pb.ActionPolicy{}).ProtoReflect().Descriptor().Fields()
	if got := actionFields.ByName("actions").Number(); got != 2 {
		t.Fatalf("legacy actions field number = %d, want 2", got)
	}
	if got := actionFields.ByName("actions_v2").Number(); got != 14 {
		t.Fatalf("typed actions field number = %d, want 14", got)
	}
	entityFields := (&pb.ActionPolicy_EntityControl{}).ProtoReflect().Descriptor().Fields()
	if got := entityFields.ByName("entities").Number(); got != 1 {
		t.Fatalf("legacy entity services field number = %d, want 1", got)
	}
	if got := entityFields.ByName("entities_v2").Number(); got != 2 {
		t.Fatalf("typed entity services field number = %d, want 2", got)
	}
}

func TestActionPolicyListProtoJSONReadersAcceptOldAndTypedShapes(t *testing.T) {
	for _, raw := range []string{
		`{"exactActions":{},"actions":{"group":["read"]}}`,
		`{"exactActions":{},"actionsV2":{"group":{"names":["read"]}}}`,
	} {
		var policy pb.ActionPolicy
		if err := protojson.Unmarshal([]byte(raw), &policy); err != nil {
			t.Fatalf("unmarshal %s: %v", raw, err)
		}
		if err := CheckAction(&policy); err != nil {
			t.Errorf("check %s: %v", raw, err)
		}
	}
}

func TestTypedActionAcceptsMethodCase(t *testing.T) {
	policy := &pb.ActionPolicy{
		Evaluator: &pb.ActionPolicy_ExactActions{ExactActions: &pb.ActionPolicy_ExactMatch{}},
		ActionsV2: map[string]*pb.ActionNames{"sessions": {Names: []string{"ReadMailbox"}}},
	}
	if err := CheckAction(policy); err != nil {
		t.Fatal(err)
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
