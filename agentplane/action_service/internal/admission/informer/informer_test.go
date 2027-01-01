package informer

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/policies"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyspec"
)

var testAction = store.ActionIdentity{Group: "test-group", Name: "test-action"}

func exactActions() *resourcepb.Grant {
	return &resourcepb.Grant{Permission: &resourcepb.Grant_AutoApprove{AutoApprove: &resourcepb.ActionPolicy{
		Evaluator: &resourcepb.ActionPolicy_ExactActions{ExactActions: &resourcepb.ActionPolicy_ExactMatch{}}, Actions: policyspec.Actions(testAction.Group, testAction.Name),
	}}}
}

// otherReaders is a rule another reader enforces, which this one skips but numbers its own rules around.
func otherReaders() *resourcepb.Grant {
	return &resourcepb.Grant{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"informer-test.invalid"}}}}
}

// PolicyService now rejects this schema at write time. A reader must still
// refuse the entire set if a record persisted before that change contains it.
func TestReaderRefusesPreviouslyStoredInvalidSchema(t *testing.T) {
	index := NewIndex(time.Second)
	subject := reader.Identity{UID: "test-caller-uid"}
	index.Rules.PutIdentity(subject.UID)
	const uid = "11111111-1111-4111-8111-111111111111"
	index.Rules.PutPolicySet(&policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Name: "old", Uid: uid},
		Spec:     &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{exactActions(), refusedSchema()}},
	})
	index.Rules.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "binding"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: subject.UID}}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: uid}},
		},
	})
	got := index.Rules.Bindings(subject)
	if len(got) != 1 || len(got[0].Refused) != 1 || len(got[0].Sets) != 0 {
		t.Fatalf("expected only a refused set: %+v", got)
	}
}

func refusedSchema() *resourcepb.Grant {
	return &resourcepb.Grant{Permission: &resourcepb.Grant_AutoApprove{AutoApprove: &resourcepb.ActionPolicy{
		Actions:   policyspec.Actions(testAction.Group, testAction.Name),
		Evaluator: &resourcepb.ActionPolicy_ArgumentSchema{ArgumentSchema: policyspec.Object(`{"type": 5}`)},
	}}}
}

func TestNothingIsAdmittedOrResolvedWhileAKindFails(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	bound := f.identity("test-bound-agent")
	f.seed(f.policySet("test-set", exactActions()))
	f.seed(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Namespace: f.policy, Name: "test-identity-grant"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: bound.UID}}}, PolicySetRefs: f.identities.PolicySetRefs(t, "test-set"),
		},
	})
	f.start()

	subject := reader.Identity{UID: bound.UID}
	f.eventually("the index to sync", f.available)
	if ok, available := f.index.AdmitsIdentity(bound); !ok || !available || len(f.index.ResolveBindings(subject)) != 1 {
		t.Fatal("a synced index does not admit the Identity or resolve its binding")
	}

	f.index.Health.RecordFailure(reader.PolicySets, errors.New("PolicySet stream unavailable"))
	if ok, available := f.index.AdmitsIdentity(bound); ok || available || f.index.ResolveBindings(subject) != nil {
		t.Error("an unavailable index admits an Identity, resolves its bindings, or does not say it is unavailable")
	}

	f.index.Health.RecordSuccess(reader.PolicySets)
	if ok, available := f.index.AdmitsIdentity(bound); !ok || !available {
		t.Error("the recovered index does not admit the Identity")
	}
}

func TestAnIdentityIsAdmittedWhileABindingNamesItsIncarnation(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	bound := f.identity("test-bound-agent")
	unbound := f.identity("test-unbound-agent")
	// A binding grants the Identity no Action rule, yet names it: it may call, and every request waits for an operator.
	f.seed(f.policySet("test-other-readers", otherReaders()))
	binding := &policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Namespace: f.policy, Name: "test-identity-grant"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: bound.UID}}}, PolicySetRefs: f.identities.PolicySetRefs(t, "test-other-readers"),
		},
	}
	f.seed(binding)
	f.start()

	f.eventually("the bound Identity to be admitted", func() bool {
		ok, _ := f.index.AdmitsIdentity(bound)
		return ok
	})
	for name, refused := range map[string]auth.Identity{
		"another incarnation": {Name: bound.Name, UID: "test-stale-uid"},
		"an unbound Identity": unbound,
	} {
		if ok, available := f.index.AdmitsIdentity(refused); ok || !available {
			t.Errorf("%s is admitted, or refused as though the index were unavailable", name)
		}
	}

	f.identities.DeleteDatabasePolicyBinding(t, binding.GetIdentity().GetName())
	f.eventually("the unbound Identity to be refused", func() bool {
		ok, _ := f.index.AdmitsIdentity(bound)
		return !ok
	})
}

func TestBindingsResolveAsAdmissionDecidesFromThem(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	workload := f.identity("test-workload")
	subject := reader.Identity{UID: workload.UID}
	f.seed(f.policySet("test-auto", otherReaders(), exactActions()))
	f.seed(f.policySet("test-other-reader", otherReaders()))
	f.seed(f.policySet("test-missing", exactActions()))
	f.seed(f.policyBinding(f.policy, "test-b", workload, "test-auto", "test-missing"))
	f.seed(f.policyBinding(f.policy, "test-a", workload, "test-other-reader"))
	f.seed(f.policyBinding(f.policy, "test-someone-else", f.identity("test-other"), "test-auto"))
	f.start()
	f.eventually("the first sync", f.available)
	// The binding stream can run ahead of the set stream: simulate a set this index has yet to see.
	f.index.Rules.DeletePolicySet("test-missing")

	auto, other := f.set("test-auto"), f.set("test-other-reader")
	var a, b *policypb.PolicyBinding
	var got, want []string
	f.eventually("the bindings to resolve as the API server holds them", func() bool {
		a, b = f.binding(f.policy, "test-a"), f.binding(f.policy, "test-b")
		want = []string{
			// A set of another reader's rules grants none of this one's, and still stands as named.
			fmt.Sprintf("%s/test-a@%s: %s/test-other-reader@%d %v", f.policy, a.ResourceVersion, f.policy, other.Generation, []int(nil)),
			// The missing set contributes nothing; the auto-approve rule keeps its number in its set.
			fmt.Sprintf("%s/test-b@%s: %s/test-auto@%d %v", f.policy, b.ResourceVersion, f.policy, auto.Generation, []int{1}),
		}
		got = resolved(f.index.ResolveBindings(subject))
		return slices.Equal(got, want)
	}, func() string { return fmt.Sprintf("ResolveBindings = %q, want %q", got, want) })

	allowed, ok := policies.NewProvider(policies.ObserverVisibility{}).Decide(context.Background(), f.index.ResolveBindings(subject), testAction, nil, map[string]any{}).(policies.Allow)
	if !ok {
		t.Fatal("the provider does not allow the Action a resolved binding auto-approves")
	}
	evidence := allowed.Vote.Policy.Evidence
	if len(evidence.Bindings) != 2 || evidence.Bindings[1].ResourceVersion != b.ResourceVersion ||
		evidence.Matched != (store.MatchedPolicy{
			Namespace: f.policy, PolicySet: "test-auto", Source: store.PolicySourceRules, Index: 1, Type: store.PolicyExactActions,
		}) {
		t.Errorf("evidence = %+v", evidence)
	}
}

func TestWatchedAutoApprovalRulesKeepTheirExecutionProfileScope(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	legacy := f.identity("legacy-caller")
	profiled := f.identity("profiled-caller")
	f.seed(f.policySet("legacy-rule", exactActions()))
	f.seed(f.policyBinding(f.policy, "legacy-grant", legacy, "legacy-rule"))
	f.seed(f.policySet("profiled-rule", &resourcepb.Grant{Permission: &resourcepb.Grant_AutoApprove{AutoApprove: &resourcepb.ActionPolicy{
		Actions:            policyspec.Actions(testAction.Group, testAction.Name),
		ExecutionProfileId: new("caller"), Evaluator: &resourcepb.ActionPolicy_ArgumentSchema{ArgumentSchema: policyspec.Object(`{"required":["model"],"properties":{"model":{"const":"approved"}}}`)},
	}}}))
	f.seed(f.policyBinding(f.policy, "profiled-grant", profiled, "profiled-rule"))
	f.start()
	f.eventually("the profile policy to sync", f.available)
	provider := policies.NewProvider(nil)
	for _, check := range []struct {
		subject auth.Identity
		profile *action_servicepb.ExecutionProfile
		model   string
		allowed bool
	}{
		{legacy, nil, "approved", true},
		{legacy, &action_servicepb.ExecutionProfile{Id: "caller", Mode: action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY}, "approved", false},
		{profiled, nil, "approved", false},
		{profiled, &action_servicepb.ExecutionProfile{Id: "other", Mode: action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY}, "approved", false},
		{profiled, &action_servicepb.ExecutionProfile{Id: "caller", Mode: action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY}, "other", false},
		{profiled, &action_servicepb.ExecutionProfile{Id: "caller", Mode: action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY}, "approved", true},
	} {
		// Profile-shaped arguments must have no effect on the policy's selection.
		arguments := map[string]any{"model": check.model, "execution_profile_id": "caller"}
		decision := provider.Decide(t.Context(), f.index.ResolveBindings(reader.Identity{UID: check.subject.UID}), testAction, check.profile, arguments)
		if _, allowed := decision.(policies.Allow); allowed != check.allowed {
			t.Errorf("%s with profile %v and model %q: got %T, want allowed=%t", check.subject.Name, check.profile, check.model, decision, check.allowed)
		}
	}
}

func TestInformerDoesNotWriteBindingConditions(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.seed(f.policySet("test-auto", exactActions()))
	grant := f.policyBinding(f.policy, "test-grant", f.identity("test-workload"), "test-auto")
	f.seed(grant)
	f.identities.ReportBindingCondition(t, grant.GetIdentity().GetName(), &resourcepb.Condition{
		Type: "EnvironmentReady", Status: "True", Reason: "Applied", Message: "another service's report",
	})
	before := f.binding(f.policy, grant.GetIdentity().GetName())
	f.start()

	f.eventually("the effective policy index to sync", f.index.Health.Available)
	after := f.binding(f.policy, grant.GetIdentity().GetName())
	if !reflect.DeepEqual(after.Status, before.Status) {
		t.Errorf("the Action Service changed PolicyBinding status from %+v to %+v", before.Status, after.Status)
	}
}

// resolved is each binding as `namespace/name@resourceVersion: ` and its sets, each as
// `namespace/name@generation [rule numbers]`.
func resolved(bindings []policies.Binding) []string {
	var described []string
	for _, binding := range bindings {
		var sets []string
		for _, set := range binding.PolicySets {
			var numbers []int
			for _, numbered := range set.Policies {
				numbers = append(numbers, numbered.Number)
			}
			sets = append(sets, fmt.Sprintf("%s/%s@%d %v", set.Namespace, set.Name, set.Generation, numbers))
		}
		described = append(described, fmt.Sprintf("%s/%s@%s: %s", binding.Namespace, binding.Name, binding.ResourceVersion, strings.Join(sets, ", ")))
	}
	return described
}
