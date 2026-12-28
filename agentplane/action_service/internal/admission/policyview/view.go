// Package policyview is what a reader may know of an account's Action policy: what its bindings auto-decide, as
// admission would resolve them now. A caller cannot act on policy it cannot read: without this it would have to submit
// and watch the Decision to learn whether an Action waits for an operator.
//
// A workload's view is redacted by construction: it is built from its own field list, never from a resource wholesale.
// A set that is missing or refused contributes nothing and simply is not there; the binding diagnostics are the
// operator's to read.
package policyview

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"google.golang.org/protobuf/types/known/timestamppb"
	"k8s.io/apimachinery/pkg/util/sets"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/client/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/informer"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/policies"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
)

// Reader is who reads a view.
type Reader int

const (
	// Workload is a caller: it is shown each binding's sets that resolved, present and valid.
	Workload Reader = iota + 1
	// Operator is also shown each binding's diagnostics: its labels and generation, the sets it names that are refused,
	// and the names no set answers to.
	Operator
)

// View is the subject's effective Action policy as reader may see it, from the resolution admission decides from.
// While the index is unavailable it holds no binding and no policy, as nothing then auto-decides.
func View(index *informer.Index, subject reader.Subject, viewer Reader, actions *catalog.Catalog) *action_servicepb.CallerActionPolicy {
	resolved, synced := index.Resolve(subject)
	view := &action_servicepb.CallerActionPolicy{Synced: synced}
	switch subject := subject.(type) {
	case reader.ServiceAccount:
		view.Subject = &identitypb.ServiceAccount{Namespace: subject.Namespace, Name: subject.Name}
	case reader.Identity:
		// The name is display only: the resolution above matched by UID.
		view.Identity = &identitypb.Identity{Uid: subject.UID}
		if index.Identities != nil {
			if identity, ok, err := index.Identities.LookupUID(subject.UID); err == nil && ok {
				view.Identity.Name = identity.Name
			}
		}
	default:
		panic(fmt.Sprintf("unknown policy subject %T", subject))
	}
	type candidate struct {
		group, name, profileID string
	}
	candidates := sets.New[candidate]()
	var callerIdentity bool
	for _, bound := range resolved {
		view.Bindings = append(view.Bindings, binding(bound, viewer))
		// In the order the provider walks them: binding, then set, then rule.
		for _, set := range bound.Sets {
			for _, numbered := range set.Rules {
				view.AutoApproveIf = append(view.AutoApproveIf, &action_servicepb.EffectivePolicy{
					Binding: bound.Binding.GetIdentity().GetName(), PolicySet: set.Name, Source: action_servicepb.PolicySource_POLICY_SOURCE_RULES,
					Index: int32(numbered.Number), Policy: policy(numbered.Rule),
				})
				if _, ok := numbered.Rule.Kind.(policies.CallerIdentity); ok {
					callerIdentity = true
					continue
				}
				var profileID string
				if numbered.Rule.ExecutionProfileID != nil {
					profileID = *numbered.Rule.ExecutionProfileID
				}
				for group, names := range numbered.Rule.Actions {
					for name := range names {
						if configured, ok := actions.Group(group); ok {
							roster := configured.Actions
							if configured.ObservedActions != nil {
								roster = configured.ObservedActions
							}
							if canonical, _, found := catalog.FindAction(roster, name); found {
								name = canonical
							}
						}
						candidates.Insert(candidate{group, name, profileID})
					}
				}
			}
		}
	}
	// Read the observed roster, without making network calls from policy reads.
	if callerIdentity {
		for group, definition := range actions.Groups() {
			observed := *definition
			observed.Actions = definition.Actions
			if definition.ObservedActions != nil {
				observed.Actions = definition.ObservedActions
			}
			if len(observed.Actions) > 0 {
				var err error
				observed.Actions, err = catalog.NormalizeActionNames(&observed, observed.Actions)
				if err != nil {
					continue
				}
				observed.ResolveDirectTools()
			}
			if definition.CallerProfileID != "" {
				if len(observed.Actions) == 0 {
					continue
				}
				for name, action := range observed.Actions {
					if _, hidden := observed.HiddenActions[name]; !hidden && slices.Contains(action.AllowedProfiles, definition.CallerProfileID) {
						candidates.Insert(candidate{group, name, definition.CallerProfileID})
					}
				}
				continue
			}
			for name, ids := range observed.ActionProfileOverrides {
				for _, id := range ids {
					if profile, ok := actions.Profile(id); ok && profile.Mode == executionprofile.CallerIdentity {
						candidates.Insert(candidate{group, name, id})
					}
				}
			}
		}
	}
	sorted := candidates.UnsortedList()
	slices.SortFunc(sorted, func(a, b candidate) int {
		return cmp.Or(cmp.Compare(a.group, b.group), cmp.Compare(a.name, b.name), cmp.Compare(a.profileID, b.profileID))
	})
	for _, action := range sorted {
		entry := &action_servicepb.AutoApprovalCandidate{Group: action.group, Name: action.name}
		if action.profileID != "" {
			entry.ExecutionProfileId = &action.profileID
		}
		view.AutoApprovalCandidates = append(view.AutoApprovalCandidates, entry)
	}
	return view
}

func binding(bound reader.BindingResolution[policies.Policy], viewer Reader) *action_servicepb.CallerBinding {
	view := &action_servicepb.CallerBinding{Name: bound.Binding.GetIdentity().GetName()}
	if expiresAt := bound.Binding.GetSpec().GetExpiresAt(); expiresAt != nil {
		view.ExpiresAt = timestamppb.New(expiresAt.AsTime())
	}
	if viewer == Workload {
		for _, set := range bound.Sets {
			view.PolicySets = append(view.PolicySets, &action_servicepb.ActionPolicySet{Name: set.Name, Generation: set.Generation})
		}
		return view
	}
	// By UID: a binding pins its sets by UID alone.
	valid := map[string]reader.PolicySet[policies.Policy]{}
	for _, set := range bound.Sets {
		valid[set.UID] = set
	}
	refused := map[string]reader.Refusal{}
	for _, refusal := range bound.Refused {
		refused[refusal.UID] = refusal
	}
	// Valid and refused sets in the binding's order.
	for _, ref := range bound.Binding.GetSpec().GetPolicySetRefs() {
		if set, ok := valid[ref.GetUid()]; ok {
			view.PolicySets = append(view.PolicySets, &action_servicepb.ActionPolicySet{Name: set.Name, Generation: set.Generation})
		} else if refusal, ok := refused[ref.GetUid()]; ok {
			view.PolicySets = append(view.PolicySets, &action_servicepb.ActionPolicySet{
				Name: refusal.Set, Generation: refusal.Generation, Refused: &refusal.Reason,
			})
		}
	}
	view.MissingPolicySets = bound.Missing
	view.Labels = bound.Binding.GetLabels()
	generation := bound.Binding.GetGeneration()
	view.Generation = &generation
	view.Ready = resolutionStatus(bound)
	return view
}

// resolutionStatus preserves the Action policy API's summary while deriving it from the same current resolution that
// supplies the rules used by admission. No PolicyBinding status is read or written.
func resolutionStatus(bound reader.BindingResolution[policies.Policy]) *action_servicepb.ReadyCondition {
	generation := bound.Binding.GetGeneration()
	result := &action_servicepb.ReadyCondition{
		Status: action_servicepb.ConditionStatus_CONDITION_STATUS_TRUE,
		Reason: "Applied", Message: fmt.Sprintf("Action rules: %d", bound.Rules()), ObservedGeneration: &generation,
	}
	if len(bound.Binding.GetSpec().GetPolicySetRefs()) == 0 {
		result.Status = action_servicepb.ConditionStatus_CONDITION_STATUS_FALSE
		result.Reason = resolution.PolicySetUnavailable
		result.Message = "missing PolicySet references"
		return result
	}
	if len(bound.Missing) == 0 && len(bound.Refused) == 0 {
		return result
	}
	result.Status = action_servicepb.ConditionStatus_CONDITION_STATUS_FALSE
	result.Reason = resolution.PolicySetUnavailable
	var unavailable []string
	if len(bound.Missing) > 0 {
		unavailable = append(unavailable, "missing PolicySets: "+strings.Join(bound.Missing, ", "))
	}
	for _, refusal := range bound.Refused {
		unavailable = append(unavailable, fmt.Sprintf("PolicySet %s refused: %s", refusal.Set, refusal.Reason))
	}
	result.Message = strings.Join(unavailable, "; ")
	return result
}

func policy(rule policies.Policy) *action_servicepb.Policy {
	actions := groupActions(rule.Actions)
	view := &action_servicepb.Policy{ExecutionProfileId: rule.ExecutionProfileID}
	switch kind := rule.Kind.(type) {
	case policies.CallerIdentity:
		view.Kind = &action_servicepb.Policy_CallerIdentity{CallerIdentity: &action_servicepb.CallerIdentityPolicy{}}
	case policies.ExactActions:
		view.Kind = &action_servicepb.Policy_ExactActions{
			ExactActions: &action_servicepb.ExactActionsPolicy{Actions: actions},
		}
	case policies.ArgumentSchema:
		view.Kind = &action_servicepb.Policy_ArgumentSchema{
			ArgumentSchema: &action_servicepb.ArgumentSchemaPolicy{Actions: actions, ArgumentSchema: kind.Schema},
		}
	case policies.GitHubRepository:
		view.Kind = &action_servicepb.Policy_GithubRepository{
			GithubRepository: &action_servicepb.GitHubRepositoryPolicy{Actions: actions, Owner: kind.Owner, Repository: kind.Repository},
		}
	case policies.GitHubPublicRepository:
		view.Kind = &action_servicepb.Policy_GithubPublicRepository{
			GithubPublicRepository: &action_servicepb.GitHubPublicRepositoryPolicy{Actions: actions},
		}
	case policies.HomeAssistantEntityControl:
		view.Kind = &action_servicepb.Policy_HomeAssistantEntityControl{
			HomeAssistantEntityControl: &action_servicepb.HomeAssistantEntityControlPolicy{
				Actions: actions, Entities: entityPermissions(kind.Entities),
			},
		}
	default:
		// Every kind is one of the above: Kind's evaluate is unexported.
		panic(fmt.Sprintf("policy kind %T has no view", kind))
	}
	return view
}

// groupActions is each group's names, in group order and each sorted, as the proto promises.
func groupActions(named map[string]sets.Set[string]) []*action_servicepb.GroupActions {
	groups := make([]*action_servicepb.GroupActions, 0, len(named))
	for _, group := range slices.Sorted(maps.Keys(named)) {
		groups = append(groups, &action_servicepb.GroupActions{Group: group, Names: sets.List(named[group])})
	}
	return groups
}

// entityPermissions is each entity's services, in entity id order and each sorted, as the proto promises.
func entityPermissions(services map[string]sets.Set[string]) []*action_servicepb.EntityPermission {
	entities := make([]*action_servicepb.EntityPermission, 0, len(services))
	for _, entityID := range slices.Sorted(maps.Keys(services)) {
		entities = append(entities, &action_servicepb.EntityPermission{EntityId: entityID, Services: sets.List(services[entityID])})
	}
	return entities
}
