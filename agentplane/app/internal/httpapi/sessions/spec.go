package sessions

import (
	"errors"
	"fmt"

	apppb "github.com/agentydragon/ducktape/agentplane/app/api/appservicepb"

	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/structpb"
)

type sessionOverrides struct {
	typed       *apppb.SessionOverrides
	legacy      *structpb.Struct
	setupScript *string
	setupWasSet bool
}

func readSessionOverrides(request *apppb.CreateSessionRequest) (sessionOverrides, error) {
	if typed := request.GetOverrides(); typed != nil {
		if request.GetSpec() != nil || request.GetSetupScript() != nil {
			return sessionOverrides{}, errors.New("overrides cannot be combined with spec or setup_script")
		}
		result := sessionOverrides{typed: typed}
		switch value := typed.GetSetupScriptOverride().(type) {
		case *apppb.SessionOverrides_SetupScript:
			result.setupWasSet = true
			result.setupScript = &value.SetupScript
		case *apppb.SessionOverrides_ClearSetupScript:
			result.setupWasSet = true
		}
		return result, nil
	}
	legacy := request.GetSpec()
	if legacy == nil {
		return sessionOverrides{}, errors.New("spec or overrides is required")
	}
	result := sessionOverrides{legacy: legacy}
	if value := request.GetSetupScript(); value != nil {
		result.setupWasSet = true
		switch kind := value.GetKind().(type) {
		case *structpb.Value_NullValue:
		case *structpb.Value_StringValue:
			result.setupScript = &kind.StringValue
		default:
			return sessionOverrides{}, errors.New("setup_script must be a string or null")
		}
	}
	return result, nil
}

func (o sessionOverrides) apply(defaults *sessionpb.SessionSpec) (*sessionpb.SessionSpec, error) {
	if o.typed == nil {
		return parseSessionSpec(defaults, o.legacy)
	}
	spec := proto.CloneOf(defaults)
	if o.typed.Cwd != nil {
		spec.Cwd = o.typed.GetCwd()
	}
	if o.typed.Model != nil {
		spec.Model = o.typed.GetModel()
	}
	if o.typed.ReasoningEffort != nil {
		spec.ReasoningEffort = o.typed.GetReasoningEffort()
	}
	if o.typed.Instructions != nil {
		spec.Instructions = o.typed.GetInstructions()
	}
	switch value := o.typed.GetPlacementOverride().(type) {
	case *apppb.SessionOverrides_Placement:
		spec.Placement = proto.CloneOf(value.Placement)
	case *apppb.SessionOverrides_ClearPlacement:
		spec.Placement = nil
	}
	return spec, nil
}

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
