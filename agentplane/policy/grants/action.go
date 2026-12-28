package grants

import (
	"errors"

	pb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"google.golang.org/protobuf/proto"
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
	return nil
}
