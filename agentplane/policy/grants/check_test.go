package grants

import (
	"testing"

	pb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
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
	withActions.Actions = map[string]*pb.ActionNames{"group": {Names: []string{"read"}}}
	withUnknown := proto.CloneOf(policy)
	withUnknown.ProtoReflect().SetUnknown([]byte{0x0a, 0x01, 0x78})
	for _, bad := range []*pb.ActionPolicy{withProfile, withActions, withUnknown, {}} {
		if CheckAction(bad) == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestActionPolicyWireContract(t *testing.T) {
	action := (&pb.ActionPolicy{}).ProtoReflect().Descriptor()
	entity := (&pb.ActionPolicy_EntityControl{}).ProtoReflect().Descriptor()
	if !action.ReservedRanges().Has(2) || !action.ReservedNames().Has("actions_v2") || action.Fields().ByName("actions").Number() != 14 {
		t.Fatal("action map must keep its typed tag and reserve the old number and temporary name")
	}
	if !entity.ReservedRanges().Has(1) || !entity.ReservedNames().Has("entities_v2") || entity.Fields().ByName("entities").Number() != 2 {
		t.Fatal("entity map must keep its typed tag and reserve the old number and temporary name")
	}
}

func TestRejectRetiredOrUnknownListConstraints(t *testing.T) {
	policy := &pb.ActionPolicy{
		Evaluator: &pb.ActionPolicy_HomeAssistantEntityControl{HomeAssistantEntityControl: &pb.ActionPolicy_EntityControl{
			Entities: map[string]*pb.EntityServices{"light.office": {Services: []string{"turn_on"}}},
		}},
		Actions: map[string]*pb.ActionNames{"ha": {Names: []string{"ha_call_service"}}},
	}
	if err := CheckAction(policy); err != nil {
		t.Fatal(err)
	}
	control := policy.GetHomeAssistantEntityControl()
	for _, c := range []struct {
		target proto.Message
		field  []byte
	}{
		{policy, []byte{0x12, 0x00}},
		{control, []byte{0x0a, 0x00}},
		{control.Entities["light.office"], []byte{0x10, 0x01}},
		{policy.Actions["ha"], []byte{0x10, 0x01}},
	} {
		c.target.ProtoReflect().SetUnknown(c.field)
		if err := CheckAction(policy); err == nil {
			t.Errorf("accepted retired or unknown field on %T", c.target)
		}
		c.target.ProtoReflect().SetUnknown(nil)
	}
}

func TestTypedPolicyJSON(t *testing.T) {
	const canonical = `{"actions":{"ha":{"names":["ha_call_service"]}},"homeAssistantEntityControl":{"entities":{"light.office":{"services":["turn_on","turn_off"]}}}}`
	const staged = `{"actionsV2":{"ha":{"names":["ha_call_service"]}},"homeAssistantEntityControl":{"entitiesV2":{"light.office":{"services":["turn_on","turn_off"]}}}}`
	var a, b pb.ActionPolicy
	if err := protojson.Unmarshal([]byte(canonical), &a); err != nil {
		t.Fatal(err)
	}
	if err := protojson.Unmarshal([]byte(staged), &b); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(&a, &b) || CheckAction(&a) != nil {
		t.Fatal("typed names resolve to different scopes")
	}
	for _, raw := range []string{
		`{"actions":{"ha":["ha_call_service"]}}`,
		`{"homeAssistantEntityControl":{"entities":{"light.office":["turn_on"]}}}`,
		`{"actions":{"g":{"names":["read"]}},"actionsV2":{"g":{"names":["write"]}}}`,
		`{"homeAssistantEntityControl":{"entities":{},"entitiesV2":{}}}`,
	} {
		if err := protojson.Unmarshal([]byte(raw), &pb.ActionPolicy{}); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestActionPolicyAcceptsMethodCaseOnlyForActionNames(t *testing.T) {
	policy := &pb.ActionPolicy{
		Evaluator: &pb.ActionPolicy_ExactActions{ExactActions: &pb.ActionPolicy_ExactMatch{}},
		Actions:   map[string]*pb.ActionNames{"sessions": {Names: []string{"ReadMailbox"}}},
	}
	if err := CheckAction(policy); err != nil {
		t.Fatalf("mixed-case Action name rejected: %v", err)
	}
	badGroup := proto.CloneOf(policy)
	badGroup.Actions = map[string]*pb.ActionNames{"Sessions": policy.Actions["sessions"]}
	badAction := proto.CloneOf(policy)
	badAction.Actions = map[string]*pb.ActionNames{"sessions": {Names: []string{"Read.Mailbox"}}}
	for _, bad := range []*pb.ActionPolicy{badGroup, badAction} {
		if err := CheckAction(bad); err == nil {
			t.Errorf("accepted invalid Action policy %v", bad)
		}
	}
}
