package grants

import (
	"errors"
	"regexp"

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
	actions := in.GetActions()
	if in.GetCallerIdentity() != nil {
		if len(actions) != 0 || in.ExecutionProfileId != nil || !proto.Equal(in.GetCallerIdentity(), &pb.ActionPolicy_CallerIdentityMode{}) {
			return errors.New("caller_identity accepts no constraints")
		}
		return nil
	}
	switch {
	case len(actions) == 0:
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
	for group, list := range actions {
		if list != nil && len(list.ProtoReflect().GetUnknown()) != 0 {
			return errors.New("actions: unknown action-name fields")
		}
		names := list.GetNames()
		if !actionKey.MatchString(group) {
			return errors.New("actions: invalid group name")
		}
		if len(names) == 0 {
			return errors.New("actions: group lists no actions")
		}
		for _, name := range names {
			if !actionName.MatchString(name) {
				return errors.New("actions: invalid action name")
			}
		}
	}
	if control := in.GetHomeAssistantEntityControl(); control != nil {
		if len(control.ProtoReflect().GetUnknown()) != 0 {
			return errors.New("homeAssistantEntityControl: unknown fields")
		}
		for _, list := range control.GetEntities() {
			if list != nil && len(list.ProtoReflect().GetUnknown()) != 0 {
				return errors.New("homeAssistantEntityControl.entities: unknown service fields")
			}
			if len(list.GetServices()) == 0 {
				return errors.New("homeAssistantEntityControl.entities: entity lists no services")
			}
		}
	}
	return nil
}
