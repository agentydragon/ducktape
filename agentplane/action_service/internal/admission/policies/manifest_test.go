package policies

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"testing"
	"time"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/bazelbuild/rules_go/go/runfiles"
	"google.golang.org/protobuf/encoding/protojson"
	"k8s.io/apimachinery/pkg/util/yaml"
)

var manifestPath string

func TestStagingApprovals(t *testing.T) {
	path, err := runfiles.Rlocation(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	decoder := yaml.NewYAMLOrJSONDecoder(f, 4096)
	count := 0
	for {
		var doc struct {
			Kind     string
			Metadata struct{ Name string }
			Spec     struct{ ForProvider json.RawMessage }
		}
		if err := decoder.Decode(&doc); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if doc.Kind != "PolicySet" {
			continue
		}
		var spec resourcepb.PolicySetSpec
		if err := protojson.Unmarshal(doc.Spec.ForProvider, &spec); err != nil {
			t.Fatalf("%s: %v", doc.Metadata.Name, err)
		}
		for i, grant := range spec.Grants {
			if grant.GetAutoApprove() == nil {
				continue
			}
			count++
			if _, err := ParseRule(grant, time.Second); err != nil {
				t.Errorf("%s grants[%d]: %v", doc.Metadata.Name, i, err)
			}
		}
	}
	if count == 0 {
		t.Fatal("no staging auto-approvals checked")
	}
}

// These inputs include malformed oneofs that cannot be represented in a typed fixture.
func TestRejectMalformedApprovals(t *testing.T) {
	for _, raw := range []string{
		`{"autoApprove":{"allowAll":{}}}`,
		`{"autoApprove":{"callerIdentity":{},"actions":{"github":["x"]}}}`,
		`{"autoApprove":{"callerIdentity":{},"executionProfileId":"caller"}}`,
		`{"autoApprove":{"exactActions":{}}}`,
		`{"autoApprove":{"exactActions":{},"actions":{"github":[]}}}`,
		`{"autoApprove":{"exactActions":{"extra":1},"actions":{"github":["x"]}}}`,
		`{"autoApprove":{"exactActions":{"actions":{"github":["x"]}}}}`,
		`{"autoApprove":{"argumentSchema":{"type":"nope"},"actions":{"github":["x"]}}}`,
		`{"autoApprove":{"actions":{"github":["x"]}}}`,
		`{"autoApprove":{"githubRepository":{"owner":"o"},"actions":{"github":["x"]}}}`,
		`{"autoApprove":{"githubPublicRepository":{"owner":"o"},"actions":{"github":["x"]}}}`,
		`{"autoApprove":{"homeAssistantEntityControl":{},"actions":{"ha-test":["ha_call_service"]}}}`,
		`{"autoApprove":{"exactActions":{},"actions":{"github":["Not-A-Key"]}}}`,
		`{"autoApprove":{"exactActions":{},"argumentSchema":{},"actions":{"github":["x"]}}}`,
		`{"autoApprove":{"callerIdentity":{}},"readStoragePoolInventory":{}}`,
		`{"autoApprove":{"actions":{"ha-test":["ha_bulk_control"]},"homeAssistantEntityControl":{"entities":{"light.test":["toggle"]}}}}`,
		`{"autoApprove":{"actions":{"ha-test":["ha_call_service","ha_bulk_control"]},"homeAssistantEntityControl":{"entities":{"light.test":["toggle"]}}}}`,
		`{"autoApprove":{"actions":{"ha-test":["ha_call_service"]},"homeAssistantEntityControl":{"entities":{"light":["turn_on"]}}}}`,
		`{"autoApprove":{"actions":{"ha-test":["ha_call_service"]},"homeAssistantEntityControl":{"entities":{"light.a,light.b":["turn_on"]}}}}`,
		`{"autoApprove":{"actions":{"ha-test":["ha_call_service"]},"homeAssistantEntityControl":{"entities":{"light.a":[]}}}}`,
		`{"autoApprove":{"actions":{"ha-test":["ha_call_service"]},"homeAssistantEntityControl":{"entities":{"light.a":["light.turn_on"]}}}}`,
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
