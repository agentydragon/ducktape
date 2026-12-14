package sessions

import (
	"fmt"

	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/structpb"
)

// parseSessionSpec applies strict proto-JSON fields over a cloned set of
// defaults. Explicit empty values override defaults, and unknown fields fail.
func parseSessionSpec(defaults *sessionpb.SessionSpec, fields *structpb.Struct) (*sessionpb.SessionSpec, error) {
	if defaults == nil {
		defaults = &sessionpb.SessionSpec{}
	}
	merged := proto.CloneOf(defaults)
	encoded, err := protojson.Marshal(fields)
	if err != nil {
		return nil, fmt.Errorf("not a SessionSpec: %w", err)
	}
	partial := &sessionpb.SessionSpec{}
	if err := protojson.Unmarshal(encoded, partial); err != nil {
		return nil, fmt.Errorf("not a SessionSpec: %w", err)
	}
	// Merge skips zero values. Clear every explicitly supplied key first so
	// null and empty values erase defaults and a placement replaces the whole message.
	dst := merged.ProtoReflect()
	descriptor := dst.Descriptor().Fields()
	for name := range fields.GetFields() {
		field := descriptor.ByJSONName(name)
		if field == nil {
			field = descriptor.ByName(protoreflect.Name(name))
		}
		if field != nil {
			dst.Clear(field)
		}
	}
	proto.Merge(merged, partial)
	return merged, nil
}

const MaxSetupScriptCharacters = 65_536
