package policies

import (
	"testing"
	"time"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"google.golang.org/protobuf/encoding/protojson"
)

// These inputs include malformed oneofs that cannot be represented in a typed fixture.
func TestRejectMalformedApprovals(t *testing.T) {
	for _, raw := range []string{
		`{"autoApprove":{"allowAll":{}}}`,
		`{"autoApprove":{"callerIdentity":{},"actionsV2":{"github":{"names":["x"]}}}}`,
		`{"autoApprove":{"callerIdentity":{},"executionProfileId":"caller"}}`,
		`{"autoApprove":{"exactActions":{}}}`,
		`{"autoApprove":{"exactActions":{},"actionsV2":{"github":{"names":[]}}}}`,
		`{"autoApprove":{"exactActions":{"extra":1},"actionsV2":{"github":{"names":["x"]}}}}`,
		`{"autoApprove":{"exactActions":{"actions":{"github":["x"]}}}}`,
		`{"autoApprove":{"argumentSchema":{"type":"nope"},"actionsV2":{"github":{"names":["x"]}}}}`,
		`{"autoApprove":{"actionsV2":{"github":{"names":["x"]}}}}`,
		`{"autoApprove":{"githubRepository":{"owner":"o"},"actionsV2":{"github":{"names":["x"]}}}}`,
		`{"autoApprove":{"githubPublicRepository":{"owner":"o"},"actionsV2":{"github":{"names":["x"]}}}}`,
		`{"autoApprove":{"homeAssistantEntityControl":{},"actionsV2":{"ha-test":{"names":["ha_call_service"]}}}}`,
		`{"autoApprove":{"exactActions":{},"actionsV2":{"github":{"names":["Not.A.Key"]}}}}`,
		`{"autoApprove":{"exactActions":{},"argumentSchema":{},"actionsV2":{"github":{"names":["x"]}}}}`,
		`{"autoApprove":{"callerIdentity":{}},"readStoragePoolInventory":{}}`,
		`{"autoApprove":{"actionsV2":{"ha-test":{"names":["ha_bulk_control"]}},"homeAssistantEntityControl":{"entitiesV2":{"light.test":{"services":["toggle"]}}}}}`,
		`{"autoApprove":{"actionsV2":{"ha-test":{"names":["ha_call_service","ha_bulk_control"]}},"homeAssistantEntityControl":{"entitiesV2":{"light.test":{"services":["toggle"]}}}}}`,
		`{"autoApprove":{"actionsV2":{"ha-test":{"names":["ha_call_service"]}},"homeAssistantEntityControl":{"entitiesV2":{"light":{"services":["turn_on"]}}}}}`,
		`{"autoApprove":{"actionsV2":{"ha-test":{"names":["ha_call_service"]}},"homeAssistantEntityControl":{"entitiesV2":{"light.a,light.b":{"services":["turn_on"]}}}}}`,
		`{"autoApprove":{"actionsV2":{"ha-test":{"names":["ha_call_service"]}},"homeAssistantEntityControl":{"entitiesV2":{"light.a":{"services":[]}}}}}`,
		`{"autoApprove":{"actionsV2":{"ha-test":{"names":["ha_call_service"]}},"homeAssistantEntityControl":{"entitiesV2":{"light.a":{"services":["light.turn_on"]}}}}}`,
	} {
		var grant resourcepb.Grant
		if err := protojson.Unmarshal([]byte(raw), &grant); err != nil {
			continue
		}
		if _, err := ParseRule(&grant, time.Second); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}
