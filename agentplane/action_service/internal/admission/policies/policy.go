// Package policies holds the Action Service's auto-approve policies: a PolicySet's `action_auto_approve` rules, each
// one kind's test of the requests in its scope, and the decision provider that walks a caller's bindings
// through them.
//
// A kind is one typed evaluator: the rule carries `type` and parameters, and this package owns the semantics. A
// constraint the rule cannot express is a new kind, never a DSL.
package policies

import (
	"context"
	"errors"
	"fmt"
	"time"

	"google.golang.org/protobuf/types/known/structpb"
	"k8s.io/apimachinery/pkg/util/sets"

	"github.com/agentydragon/ducktape/agentplane/action_service/client/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	"github.com/agentydragon/ducktape/agentplane/policy/grants"
)

// Policy is an `action_auto_approve` rule's policy: one kind's test and, for named Actions, its scope.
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

// ParseRule reads an `action_auto_approve` rule. patternBudget bounds an argument_schema policy's regex matches, as
// catalog.CompileSchema takes it.
func ParseRule(rule *resourcepb.Grant, patternBudget time.Duration) (Policy, error) {
	spec := rule.GetAutoApprove()
	if err := grants.CheckAction(spec); err != nil {
		return Policy{}, err
	}

	if spec.GetCallerIdentity() != nil {
		return Policy{Kind: CallerIdentity{}}, nil
	}
	if !resolution.ValidExecutionProfileID(spec) {
		return Policy{}, errors.New("invalid executionProfileId for policy rule")
	}
	actions, err := parseActions(spec.Actions)
	if err != nil {
		return Policy{}, err
	}
	kind, err := parseKind(spec, actions, patternBudget)
	if err != nil {
		return Policy{}, err
	}
	return Policy{Actions: actions, ExecutionProfileID: spec.ExecutionProfileId, Kind: kind}, nil
}

func parseActions(listed map[string]*structpb.ListValue) (map[string]sets.Set[string], error) {
	if len(listed) == 0 {
		return nil, errors.New("actions lists no ActionGroup")
	}
	actions := make(map[string]sets.Set[string], len(listed))
	for group, list := range listed {
		names, err := stringsOf(list)
		if err != nil {
			return nil, fmt.Errorf("group %q: %w", group, err)
		}
		if len(names) == 0 {
			return nil, fmt.Errorf("group %q lists no actions", group)
		}
		for _, name := range names {
			if err := (store.ActionIdentity{Group: group, Name: name}).Validate(); err != nil {
				return nil, err
			}
		}
		actions[group] = sets.New(names...)
	}
	return actions, nil
}

// stringsOf reads a list whose every entry is a string.
func stringsOf(list *structpb.ListValue) ([]string, error) {
	values := make([]string, len(list.GetValues()))
	for i, value := range list.GetValues() {
		text, ok := value.GetKind().(*structpb.Value_StringValue)
		if !ok {
			return nil, fmt.Errorf("entry %d is not a string", i)
		}
		values[i] = text.StringValue
	}
	return values, nil
}

func parseKind(spec *resourcepb.ActionPolicy, actions map[string]sets.Set[string], patternBudget time.Duration) (listedKind, error) {
	switch e := spec.Evaluator.(type) {
	case *resourcepb.ActionPolicy_ExactActions:
		return ExactActions{}, nil
	case *resourcepb.ActionPolicy_ArgumentSchema:
		return parseArgumentSchema(e.ArgumentSchema, patternBudget)
	case *resourcepb.ActionPolicy_GithubRepository:
		return GitHubRepository{Owner: e.GithubRepository.Owner, Repository: e.GithubRepository.Repository}, nil
	case *resourcepb.ActionPolicy_GithubPublicRepository:
		return GitHubPublicRepository{}, nil
	case *resourcepb.ActionPolicy_HomeAssistantEntityControl:
		return parseHomeAssistantEntityControl(e.HomeAssistantEntityControl, actions)
	default:
		return nil, errors.New("missing evaluator")
	}
}

func (p Policy) lists(action store.ActionIdentity) bool {
	return p.Actions[action.Group].Has(action.Name)
}

// evaluate tests the Action and profile before evaluating the kind-specific constraints.
func (p Policy) evaluate(ctx context.Context, action store.ActionIdentity, profile *executionprofile.Profile, arguments map[string]any, visibility Visibility) Outcome {
	if _, ok := p.Kind.(CallerIdentity); ok {
		if profile == nil || profile.Mode != executionprofile.CallerIdentity {
			return NotMatched{Reason: "requires caller identity execution"}
		}
		return Matched{Explanation: "runs under the caller's own authority"}
	}
	if !p.lists(action) {
		return NotMatched{Reason: fmt.Sprintf("%s/%s is not listed", action.Group, action.Name)}
	}
	if p.ExecutionProfileID == nil {
		if profile != nil {
			return NotMatched{Reason: "policy matches unprofiled requests only"}
		}
	} else if profile == nil || *p.ExecutionProfileID != profile.ID {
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
