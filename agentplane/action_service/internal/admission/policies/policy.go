// Package policies holds the Action Service's auto-approve policies: a PolicySet's `autoApprove` grants, each
// one kind's test of the requests in its scope, and the decision provider that walks a caller's bindings
// through them.
//
// A kind is one typed evaluator: the grant selects an evaluator and its parameters, and this package owns the semantics. A
// constraint the rule cannot express is a new kind, never a DSL.
package policies

import (
	"context"
	"errors"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/util/sets"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/approval"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
)

// Policy is an `autoApprove` grant's policy: one kind's test and, for named Actions, its scope.
type Policy struct {
	// Actions holds the Action names the policy lists, by ActionGroup key.
	Actions map[string]sets.Set[string]
	// ExecutionProfileID matches an exact profile. Nil matches unprofiled requests.
	ExecutionProfileID *string
	Kind               Kind
}

// Kind is one policy kind.
type Kind interface {
	Type() store.PolicyKind
}

type listedKind interface {
	Kind
	evaluate(ctx context.Context, action store.ActionIdentity, arguments map[string]any, visibility Visibility) Outcome
}

// Outcome is a policy's answer to one request: Matched, NotMatched, or Indeterminate.
type Outcome interface{ isOutcome() }

type Matched struct {
	Explanation string
	// Repository is the repository a GitHub kind matched.
	Repository *store.MatchedRepository
}

// NotMatched lets the provider try another auto-approval rule; a policy never denies.
type NotMatched struct{ Reason string }

// Indeterminate stops policy evaluation and leaves the request to a human.
type Indeterminate struct{ Reason string }

func (Matched) isOutcome()       {}
func (NotMatched) isOutcome()    {}
func (Indeterminate) isOutcome() {}

// ParseRule reads an `autoApprove` grant. patternBudget bounds an argument_schema policy's regex matches, as
// argumentschema.Compile takes it.
func ParseRule(rule *resourcepb.Grant, patternBudget time.Duration) (Policy, error) {
	spec := rule.GetAutoApprove()
	compiled, err := approval.Compile(spec, patternBudget)
	if err != nil {
		return Policy{}, err
	}

	if spec.GetCallerIdentity() != nil {
		return Policy{Kind: CallerIdentity{}}, nil
	}
	kind, err := parseKind(spec, compiled)
	if err != nil {
		return Policy{}, err
	}
	return Policy{Actions: compiled.Actions, ExecutionProfileID: spec.ExecutionProfileId, Kind: kind}, nil
}

func parseKind(spec *resourcepb.ActionPolicy, compiled *approval.Compiled) (listedKind, error) {
	switch e := spec.Evaluator.(type) {
	case *resourcepb.ActionPolicy_ExactActions:
		return ExactActions{}, nil
	case *resourcepb.ActionPolicy_ArgumentSchema:
		return ArgumentSchema{Schema: e.ArgumentSchema, compiled: compiled.Schema}, nil
	case *resourcepb.ActionPolicy_GithubRepository:
		return GitHubRepository{Owner: e.GithubRepository.Owner, Repository: e.GithubRepository.Repository}, nil
	case *resourcepb.ActionPolicy_GithubPublicRepository:
		return GitHubPublicRepository{}, nil
	case *resourcepb.ActionPolicy_HomeAssistantEntityControl:
		return HomeAssistantEntityControl{Entities: compiled.Entities}, nil
	default:
		return nil, errors.New("missing evaluator")
	}
}

func (p Policy) lists(action store.ActionIdentity, aliases ...string) bool {
	listed := p.Actions[action.Group]
	if listed.Has(action.Name) {
		return true
	}
	for _, alias := range aliases {
		if listed.Has(alias) {
			return true
		}
	}
	return false
}

// evaluate tests the Action and profile before evaluating the kind-specific constraints.
func (p Policy) evaluate(ctx context.Context, action store.ActionIdentity, profile *action_servicepb.ExecutionProfile, arguments map[string]any, visibility Visibility, aliases ...string) Outcome {
	if _, ok := p.Kind.(CallerIdentity); ok {
		if profile.GetMode() != action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY {
			return NotMatched{Reason: "requires caller identity execution"}
		}
		return Matched{Explanation: "runs under the caller's own authority"}
	}
	if !p.lists(action, aliases...) {
		return NotMatched{Reason: fmt.Sprintf("%s/%s is not listed", action.Group, action.Name)}
	}
	if p.ExecutionProfileID == nil {
		if profile != nil {
			return NotMatched{Reason: "policy matches unprofiled requests only"}
		}
	} else if profile == nil || *p.ExecutionProfileID != profile.GetId() {
		return NotMatched{Reason: fmt.Sprintf("policy requires execution profile %q", *p.ExecutionProfileID)}
	}
	kind, ok := p.Kind.(listedKind)
	if !ok {
		return Indeterminate{Reason: "unknown policy evaluator"}
	}
	return kind.evaluate(ctx, action, arguments, visibility)
}

// CallerIdentity matches delegated execution regardless of the Action or profile ID.
type CallerIdentity struct{}

func (CallerIdentity) Type() store.PolicyKind { return store.PolicyCallerIdentity }

// ExactActions matches a listed Action by name alone.
type ExactActions struct{}

func (ExactActions) Type() store.PolicyKind { return store.PolicyExactActions }

func (ExactActions) evaluate(_ context.Context, action store.ActionIdentity, _ map[string]any, _ Visibility) Outcome {
	return Matched{Explanation: fmt.Sprintf("exact action %s/%s is listed", action.Group, action.Name)}
}
