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
		`{"autoApprove":{"callerIdentity":{},"actions":{"github":{"names":["x"]}}}}`,
		`{"autoApprove":{"callerIdentity":{},"executionProfileId":"caller"}}`,
		`{"autoApprove":{"exactActions":{}}}`,
		`{"autoApprove":{"exactActions":{},"actions":{"github":{"names":[]}}}}`,
		`{"autoApprove":{"exactActions":{"extra":1},"actions":{"github":{"names":["x"]}}}}`,
		`{"autoApprove":{"exactActions":{"actions":{"github":["x"]}}}}`,
		`{"autoApprove":{"argumentSchema":{"type":"nope"},"actions":{"github":{"names":["x"]}}}}`,
		`{"autoApprove":{"actions":{"github":{"names":["x"]}}}}`,
		`{"autoApprove":{"githubRepository":{"owner":"o"},"actions":{"github":{"names":["x"]}}}}`,
		`{"autoApprove":{"githubPublicRepository":{"owner":"o"},"actions":{"github":{"names":["x"]}}}}`,
		`{"autoApprove":{"homeAssistantEntityControl":{},"actions":{"ha-test":{"names":["ha_call_service"]}}}}`,
		`{"autoApprove":{"exactActions":{},"actions":{"github":{"names":["Not.A.Key"]}}}}`,
		`{"autoApprove":{"exactActions":{},"argumentSchema":{},"actions":{"github":{"names":["x"]}}}}`,
		`{"autoApprove":{"callerIdentity":{}},"readStoragePoolInventory":{}}`,
		`{"autoApprove":{"actions":{"ha-test":{"names":["ha_bulk_control"]}},"homeAssistantEntityControl":{"entities":{"light.test":{"services":["toggle"]}}}}}`,
		`{"autoApprove":{"actions":{"ha-test":{"names":["ha_call_service","ha_bulk_control"]}},"homeAssistantEntityControl":{"entities":{"light.test":{"services":["toggle"]}}}}}`,
		`{"autoApprove":{"actions":{"ha-test":{"names":["ha_call_service"]}},"homeAssistantEntityControl":{"entities":{"light":{"services":["turn_on"]}}}}}`,
		`{"autoApprove":{"actions":{"ha-test":{"names":["ha_call_service"]}},"homeAssistantEntityControl":{"entities":{"light.a,light.b":{"services":["turn_on"]}}}}}`,
		`{"autoApprove":{"actions":{"ha-test":{"names":["ha_call_service"]}},"homeAssistantEntityControl":{"entities":{"light.a":{"services":[]}}}}}`,
		`{"autoApprove":{"actions":{"ha-test":{"names":["ha_call_service"]}},"homeAssistantEntityControl":{"entities":{"light.a":{"services":["light.turn_on"]}}}}}`,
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
