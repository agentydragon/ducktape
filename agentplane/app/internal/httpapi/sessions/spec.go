package sessions

import (
	"errors"

	apppb "github.com/agentydragon/ducktape/agentplane/app/api/appservicepb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"google.golang.org/protobuf/proto"
)

type sessionOverrides struct {
	typed       *apppb.SessionOverrides
	setupScript *string
	setupWasSet bool
}

func readSessionOverrides(request *apppb.CreateSessionRequest) (sessionOverrides, error) {
	typed := request.GetOverrides()
	if typed == nil {
		return sessionOverrides{}, errors.New("overrides is required")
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

func (o sessionOverrides) apply(defaults *sessionpb.SessionSpec) *sessionpb.SessionSpec {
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
	return spec
}

const MaxSetupScriptCharacters = 65_536
