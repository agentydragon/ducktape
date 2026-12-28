// Command check parses the named PolicySet specs supplied by the chart test.
package main

import (
	"encoding/json"
	"log"
	"os"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/policies"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"google.golang.org/protobuf/encoding/protojson"
)

func main() {
	var specs map[string]json.RawMessage
	if err := json.NewDecoder(os.Stdin).Decode(&specs); err != nil {
		log.Fatal(err)
	}
	count := 0
	for name, raw := range specs {
		var spec resourcepb.PolicySetSpec
		if err := protojson.Unmarshal(raw, &spec); err != nil {
			log.Fatalf("%s: %v", name, err)
		}
		for i, grant := range spec.Grants {
			if grant.GetAutoApprove() == nil {
				continue
			}
			count++
			if _, err := policies.ParseRule(grant, time.Second); err != nil {
				log.Fatalf("%s grants[%d]: %v", name, i, err)
			}
		}
	}
	if count == 0 {
		log.Fatal("no auto-approvals checked")
	}
}
