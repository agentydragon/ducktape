// Package policyspec builds PolicyService policy specs for tests.
package policyspec

import (
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
)

// RequestedSets names PolicySets for PolicyService to pin by UID when it admits the binding.
func RequestedSets(names ...string) []*resourcepb.SetReference {
	refs := make([]*resourcepb.SetReference, len(names))
	for i, name := range names {
		refs[i] = &resourcepb.SetReference{Name: name}
	}
	return refs
}

// ActionNames is a list of Action names as an ActionPolicy's actions or entities hold it.
func ActionNames(names ...string) *structpb.ListValue {
	list := &structpb.ListValue{Values: make([]*structpb.Value, len(names))}
	for i, name := range names {
		list.Values[i] = structpb.NewStringValue(name)
	}
	return list
}

// TypedActionNames builds the additive typed representation for reader-compatibility tests. Production and fixture
// writers continue to use ActionNames until the reader rollout is complete.
func TypedActionNames(names ...string) *resourcepb.ActionNames {
	return &resourcepb.ActionNames{Names: names}
}

// TypedEntityServices builds the additive typed representation for reader-compatibility tests. Production and
// fixture writers continue to use ListValue until the reader rollout is complete.
func TypedEntityServices(services ...string) *resourcepb.EntityServices {
	return &resourcepb.EntityServices{Services: services}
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
