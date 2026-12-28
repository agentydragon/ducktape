package grants

import (
	"errors"
	"regexp"

	"google.golang.org/protobuf/types/known/structpb"

	pb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"google.golang.org/protobuf/proto"
)

var (
	actionKey  = regexp.MustCompile("^[a-z][a-z0-9_-]{0,199}$")
	actionName = regexp.MustCompile("^[A-Za-z][A-Za-z0-9_-]{0,199}$")
)

// CheckAction requires a typed evaluator on all live grants.
func CheckAction(in *pb.ActionPolicy) error {
	if in.GetEvaluator() == nil {
		return errors.New("missing auto-approval evaluator")
	}
	if len(in.ProtoReflect().GetUnknown()) != 0 {
		return errors.New("unknown auto-approval constraints")
	}
	switch {
	case in.GetCallerIdentity() != nil:
		if len(in.Actions) != 0 || in.ExecutionProfileId != nil || !proto.Equal(in.GetCallerIdentity(), &pb.ActionPolicy_CallerIdentityMode{}) {
			return errors.New("caller_identity accepts no constraints")
		}
	case len(in.Actions) == 0:
		return errors.New("actions lists no ActionGroup")
	case in.GetExactActions() != nil, in.GetArgumentSchema() != nil, in.GetGithubPublicRepository() != nil:
	case in.GetGithubRepository().GetOwner() != "" && in.GetGithubRepository().GetRepository() != "":
	case len(in.GetHomeAssistantEntityControl().GetEntities()) != 0:
	default:
		return errors.New("missing auto-approval evaluator inputs")
	}
	if in.ExecutionProfileId != nil && !actionKey.MatchString(in.GetExecutionProfileId()) {
		return errors.New("executionProfileId: invalid profile ID")
	}
	for group, list := range in.Actions {
		if !actionKey.MatchString(group) {
			return errors.New("actions: invalid group name")
		}
		if len(list.GetValues()) == 0 {
			return errors.New("actions: group lists no actions")
		}
		for _, v := range list.GetValues() {
			name, ok := v.GetKind().(*structpb.Value_StringValue)
			if !ok {
				return errors.New("actions: expected lists of strings")
			}
			if !actionName.MatchString(name.StringValue) {
				return errors.New("actions: invalid action name")
			}
		}
	}
	for _, list := range in.GetHomeAssistantEntityControl().GetEntities() {
		if len(list.GetValues()) == 0 {
			return errors.New("homeAssistantEntityControl.entities: entity lists no services")
		}
		for _, v := range list.GetValues() {
			if _, ok := v.GetKind().(*structpb.Value_StringValue); !ok {
				return errors.New("homeAssistantEntityControl.entities: expected lists of strings")
			}
		}
	}
	return nil
}
