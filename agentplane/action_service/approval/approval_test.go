package approval

import (
	"testing"
	"time"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
)

func TestCompileTypedActionNames(t *testing.T) {
	compiled, err := Compile(&resourcepb.ActionPolicy{
		Evaluator: &resourcepb.ActionPolicy_ExactActions{ExactActions: &resourcepb.ActionPolicy_ExactMatch{}},
		ActionsV2: map[string]*resourcepb.ActionNames{"group": {Names: []string{"read"}}},
	}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !compiled.Actions["group"].Has("read") || compiled.Actions["group"].Has("write") {
		t.Fatalf("compiled actions = %v", compiled.Actions["group"])
	}
}

func TestCompileTypedEntityServices(t *testing.T) {
	compiled, err := Compile(&resourcepb.ActionPolicy{
		Evaluator: &resourcepb.ActionPolicy_HomeAssistantEntityControl{HomeAssistantEntityControl: &resourcepb.ActionPolicy_EntityControl{
			EntitiesV2: map[string]*resourcepb.EntityServices{"light.office": {Services: []string{"turn_on"}}},
		}},
		ActionsV2: map[string]*resourcepb.ActionNames{"ha": {Names: []string{"ha_call_service"}}},
	}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	services := compiled.Entities["light.office"]
	if !services.Has("turn_on") || services.Has("unlock") {
		t.Fatalf("compiled services = %v", services)
	}
}
