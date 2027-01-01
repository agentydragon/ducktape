// Package policyspec builds PolicyService policy specs for tests.
package policyspec

import (
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
)

// Actions selects the listed names from one ActionGroup.
func Actions(group string, names ...string) map[string]*resourcepb.ActionNames {
	return map[string]*resourcepb.ActionNames{group: {Names: names}}
}

// Object is a JSON object document, such as an argument_schema policy's schema. It panics on a document that is not
// a JSON object, which is a fault of the test that wrote it.
func Object(document string) *structpb.Struct {
	object := &structpb.Struct{}
	if err := protojson.Unmarshal([]byte(document), object); err != nil {
		panic(err)
	}
	return object
}
