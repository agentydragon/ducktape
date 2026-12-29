package policyview

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/informer"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
)

// golden.json holds fixed policy inputs and their workload/operator API projections.
//
//go:embed golden.json
var goldenJSON []byte

// vector is a policy index, as PolicyService serves its records, and what each reader is shown of the subject's policy.
type vector struct {
	PolicySets     []json.RawMessage `json:"policy_sets"`
	PolicyBindings []json.RawMessage `json:"policy_bindings"`
	// Subject's key is "uid", which encoding/json matches to UID.
	Subject  reader.Identity `json:"subject"`
	Synced   bool            `json:"synced"`
	Workload json.RawMessage `json:"workload"`
	Operator json.RawMessage `json:"operator"`
}

func TestReadersReceiveTheirPolicyViews(t *testing.T) {
	var golden struct {
		Views map[string]vector `json:"views"`
	}
	if err := json.Unmarshal(goldenJSON, &golden); err != nil {
		t.Fatal(err)
	}
	for name, v := range golden.Views {
		t.Run(name, func(t *testing.T) {
			index := informer.NewIndex(time.Second)
			index.Rules.PutIdentity(v.Subject.UID)
			for _, written := range v.PolicySets {
				set := &policypb.PolicySet{}
				if err := protojson.Unmarshal(written, set); err != nil {
					t.Fatal(err)
				}
				index.Rules.PutPolicySet(set)
			}
			for _, written := range v.PolicyBindings {
				binding := &policypb.PolicyBinding{}
				if err := protojson.Unmarshal(written, binding); err != nil {
					t.Fatal(err)
				}
				index.Rules.PutBinding(binding)
			}
			if v.Synced {
				index.Health.MarkSynced()
			}
			for viewer, written := range map[Reader]json.RawMessage{Workload: v.Workload, Operator: v.Operator} {
				want := &action_servicepb.CallerActionPolicy{}
				if err := protojson.Unmarshal(written, want); err != nil {
					t.Fatal(err)
				}
				got := View(index, v.Subject, viewer, &catalog.Catalog{})
				// A refusal's reason is its parser's own text: only that the set is refused is compared.
				for _, view := range []*action_servicepb.CallerActionPolicy{got, want} {
					for _, binding := range view.GetBindings() {
						for _, set := range binding.GetPolicySets() {
							if set.Refused != nil {
								if binding.Ready != nil {
									message := fmt.Sprintf("PolicySet %s refused: %s", set.Name, set.GetRefused())
									replacement := fmt.Sprintf("PolicySet %s refused: <refused>", set.Name)
									binding.Ready.Message = strings.ReplaceAll(binding.Ready.Message, message, replacement)
								}
								set.Refused = proto.String("")
							}
						}
					}
				}
				if !proto.Equal(got, want) {
					t.Errorf("reader %d is shown\n%s\nwant\n%s", viewer, protojson.Format(got), protojson.Format(want))
				}
			}
		})
	}
}
