package grants

import (
	"errors"
	"fmt"

	pb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"google.golang.org/protobuf/proto"
)

// CheckAction requires a typed evaluator on all live grants.
func CheckAction(in *pb.ActionPolicy) error {
	if in.GetEvaluator() == nil {
		return errors.New("missing auto-approval evaluator")
	}
	_, err := UpgradeAction(in)
	return err
}

// UpgradeAction converts historical evaluator records for migration replay and
// digest round trips. Never discard constraints outside the chosen evaluator.
func UpgradeAction(in *pb.ActionPolicy) (*pb.ActionPolicy, error) {
	if in == nil {
		return nil, errors.New("missing auto-approval policy")
	}
	out := &pb.ActionPolicy{Actions: in.Actions, ExecutionProfileId: in.ExecutionProfileId}
	if in.Evaluator != nil {
		out.Evaluator = in.Evaluator
		if !proto.Equal(in, out) {
			return nil, errors.New("mixed or unknown auto-approval constraints")
		}
	} else {
		switch in.Type {
		case "caller_identity":
			out.Evaluator = &pb.ActionPolicy_CallerIdentity{CallerIdentity: &pb.ActionPolicy_CallerIdentityMode{}}
		case "exact_actions":
			out.Evaluator = &pb.ActionPolicy_ExactActions{ExactActions: &pb.ActionPolicy_ExactMatch{}}
		case "argument_schema":
			out.Evaluator = &pb.ActionPolicy_ArgumentSchema{ArgumentSchema: in.Schema}
		case "github_repository":
			out.Evaluator = &pb.ActionPolicy_GithubRepository{GithubRepository: &pb.ActionPolicy_GitHubRepository{Owner: in.Owner, Repository: in.Repository}}
		case "github_public_repository":
			out.Evaluator = &pb.ActionPolicy_GithubPublicRepository{GithubPublicRepository: &pb.ActionPolicy_GitHubPublicRepository{}}
		case "home_assistant_entity_control":
			out.Evaluator = &pb.ActionPolicy_HomeAssistantEntityControl{HomeAssistantEntityControl: &pb.ActionPolicy_EntityControl{Entities: in.Entities}}
		default:
			return nil, fmt.Errorf("unknown policy type %q", in.Type)
		}
		if !proto.Equal(in, actionDeclaration(out)) {
			return nil, errors.New("unexpected auto-approval constraints")
		}
	}
	switch {
	case out.GetCallerIdentity() != nil:
		if len(out.Actions) != 0 || out.ExecutionProfileId != nil || !proto.Equal(out.GetCallerIdentity(), &pb.ActionPolicy_CallerIdentityMode{}) {
			return nil, errors.New("caller_identity accepts no constraints")
		}
	case len(out.Actions) == 0:
		return nil, errors.New("actions lists no ActionGroup")
	case out.GetExactActions() != nil, out.GetArgumentSchema() != nil, out.GetGithubPublicRepository() != nil:
	case out.GetGithubRepository().GetOwner() != "" && out.GetGithubRepository().GetRepository() != "":
	case len(out.GetHomeAssistantEntityControl().GetEntities()) != 0:
	default:
		return nil, errors.New("missing auto-approval evaluator inputs")
	}
	return out, nil
}

func actionDeclaration(in *pb.ActionPolicy) *pb.ActionPolicy {
	out := &pb.ActionPolicy{Actions: in.Actions, ExecutionProfileId: in.ExecutionProfileId}
	switch e := in.Evaluator.(type) {
	case *pb.ActionPolicy_CallerIdentity:
		out.Type = "caller_identity"
	case *pb.ActionPolicy_ExactActions:
		out.Type = "exact_actions"
	case *pb.ActionPolicy_ArgumentSchema:
		out.Type = "argument_schema"
		out.Schema = e.ArgumentSchema
	case *pb.ActionPolicy_GithubRepository:
		out.Type = "github_repository"
		out.Owner = e.GithubRepository.GetOwner()
		out.Repository = e.GithubRepository.GetRepository()
	case *pb.ActionPolicy_GithubPublicRepository:
		out.Type = "github_public_repository"
	case *pb.ActionPolicy_HomeAssistantEntityControl:
		out.Type = "home_assistant_entity_control"
		out.Entities = e.HomeAssistantEntityControl.GetEntities()
	}
	return out
}
