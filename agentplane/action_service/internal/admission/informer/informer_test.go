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

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/policies"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/reader"
)

var testAction = store.ActionIdentity{Group: "test-group", Name: "test-action"}

func exactActions() policyapi.Rule {
	return policyapi.Rule{Type: policies.RuleType, Policy: &policyapi.ActionPolicy{
		Type: string(store.PolicyExactActions), Actions: map[string]policyapi.ActionNames{testAction.Group: {testAction.Name}},
	}}
}

// otherReaders is a rule another reader enforces, which this one skips but numbers its own rules around.
func otherReaders() policyapi.Rule {
	return policyapi.Rule{Type: "egress", Hosts: []string{"informer-test.invalid"}}
}

// refusedSchema is an argument_schema rule the CRD admits and this service refuses: its schema is no JSON Schema.
func refusedSchema() policyapi.Rule {
	return policyapi.Rule{Type: policies.RuleType, Policy: &policyapi.ActionPolicy{
		Type:    string(store.PolicyArgumentSchema),
		Actions: map[string]policyapi.ActionNames{testAction.Group: {testAction.Name}},
		Schema:  &runtime.RawExtension{Raw: []byte(`{"type": 5}`)},
	}}
}

func TestNothingIsAdmittedOrResolvedWhileAKindFails(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	bound := f.identity("test-bound-agent")
	f.seed(f.policySet("test-set", exactActions()))
	f.seed(&policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Namespace: f.policy, Name: "test-identity-grant"},
		Spec: policyapi.PolicyBindingSpec{
			Subject: policyapi.Subject{Identity: &policyapi.IdentityRef{Name: bound.Name}}, PolicySets: []string{"test-set"},
		},
	})
	f.start()

	admitted := auth.Identity{Name: bound.Name, UID: string(bound.UID)}
	subject := reader.Identity{Name: bound.Name, UID: types.UID(bound.UID)}
	f.eventually("the index to sync", f.available)
	if ok, available := f.index.AdmitsIdentity(admitted); !ok || !available || len(f.index.ResolveBindings(subject)) != 1 {
		t.Fatal("a synced index does not admit the Identity or resolve its binding")
	}

	f.index.Health.RecordFailure(reader.PolicySets, errors.New("PolicySet stream unavailable"))
	if ok, available := f.index.AdmitsIdentity(admitted); ok || available || f.index.ResolveBindings(subject) != nil {
		t.Error("an unavailable index admits an Identity, resolves its bindings, or does not say it is unavailable")
	}

	f.index.Health.RecordSuccess(reader.PolicySets)
	if ok, available := f.index.AdmitsIdentity(admitted); !ok || !available {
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
	binding := &policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Namespace: f.policy, Name: "test-identity-grant"},
		Spec: policyapi.PolicyBindingSpec{
			Subject: policyapi.Subject{Identity: &policyapi.IdentityRef{Name: bound.Name}}, PolicySets: []string{"test-other-readers"},
		},
	}
	f.seed(binding)
	f.start()

	admitted := auth.Identity{Name: bound.Name, UID: string(bound.UID)}
	f.eventually("the bound Identity to be admitted", func() bool {
		ok, _ := f.index.AdmitsIdentity(admitted)
		return ok
	})
	for name, refused := range map[string]auth.Identity{
		"another incarnation": {Name: bound.Name, UID: "test-stale-uid"},
		"an unbound Identity": {Name: unbound.Name, UID: string(unbound.UID)},
	} {
		if ok, available := f.index.AdmitsIdentity(refused); ok || !available {
			t.Errorf("%s is admitted, or refused as though the index were unavailable", name)
		}
	}

	f.identities.DeleteDatabasePolicyBinding(t, binding.Name)
	f.eventually("the unbound Identity to be refused", func() bool {
		ok, _ := f.index.AdmitsIdentity(admitted)
		return !ok
	})
}

func TestBindingsResolveAsAdmissionDecidesFromThem(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	subject := reader.ServiceAccount{Namespace: f.callers, Name: "test-workload"}
	f.seed(f.policySet("test-auto", otherReaders(), exactActions()))
	f.seed(f.policySet("test-other-reader", otherReaders()))
	f.seed(f.policySet("test-refused", refusedSchema()))
	f.seed(f.policyBinding(f.policy, "test-b", subject, "test-refused", "test-auto", "test-missing"))
	f.seed(f.policyBinding(f.policy, "test-a", subject, "test-other-reader"))
	f.seed(f.policyBinding(f.policy, "test-someone-else", reader.ServiceAccount{Namespace: f.callers, Name: "test-other"}, "test-auto"))
	f.start()

	auto, other := f.set("test-auto"), f.set("test-other-reader")
	var a, b *policyapi.PolicyBinding
	var got, want []string
	f.eventually("the bindings to resolve as the API server holds them", func() bool {
		a, b = f.binding(f.policy, "test-a"), f.binding(f.policy, "test-b")
		want = []string{
			// A set of another reader's rules grants none of this one's, and still stands as named.
			fmt.Sprintf("%s/test-a@%s: %s/test-other-reader@%d %v", f.policy, a.ResourceVersion, f.policy, other.Generation, []int(nil)),
			// The refused and the missing set contribute nothing; the auto-approve rule keeps its number in its set.
			fmt.Sprintf("%s/test-b@%s: %s/test-auto@%d %v", f.policy, b.ResourceVersion, f.policy, auto.Generation, []int{1}),
		}
		got = resolved(f.index.ResolveBindings(subject))
		return slices.Equal(got, want)
	}, func() string { return fmt.Sprintf("ResolveBindings = %q, want %q", got, want) })

	visibility, err := policies.NewVisibility("http://github.informer-test.invalid", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	allowed, ok := policies.NewProvider(visibility).Decide(context.Background(), f.index.ResolveBindings(subject), testAction, nil, map[string]any{}).(policies.Allow)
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
	legacy := reader.ServiceAccount{Namespace: f.callers, Name: "legacy-caller"}
	profiled := reader.ServiceAccount{Namespace: f.callers, Name: "profiled-caller"}
	f.seed(f.policySet("legacy-rule", exactActions()))
	f.seed(f.policyBinding(f.policy, "legacy-grant", legacy, "legacy-rule"))
	f.seed(f.policySet("profiled-rule", policyapi.Rule{
		Type: policyapi.ActionAutoApproveProfileRuleType,
		Policy: &policyapi.ActionPolicy{
			Type: string(store.PolicyArgumentSchema), Actions: map[string]policyapi.ActionNames{testAction.Group: {testAction.Name}},
			ExecutionProfileID: new("caller"), Schema: &runtime.RawExtension{Raw: []byte(`{"required":["model"],"properties":{"model":{"const":"approved"}}}`)},
		},
	}))
	f.seed(f.policyBinding(f.policy, "profiled-grant", profiled, "profiled-rule"))
	f.start()
	f.eventually("the profile policy to sync", f.available)
	provider := policies.NewProvider(nil)
	for _, check := range []struct {
		subject reader.ServiceAccount
		profile *string
		model   string
		allowed bool
	}{
		{legacy, nil, "approved", true},
		{legacy, new("caller"), "approved", false},
		{profiled, nil, "approved", false},
		{profiled, new("other"), "approved", false},
		{profiled, new("caller"), "other", false},
		{profiled, new("caller"), "approved", true},
	} {
		// Profile-shaped arguments must have no effect on the policy's selection.
		arguments := map[string]any{"model": check.model, "execution_profile_id": "caller"}
		decision := provider.Decide(t.Context(), f.index.ResolveBindings(check.subject), testAction, check.profile, arguments)
		if _, allowed := decision.(policies.Allow); allowed != check.allowed {
			t.Errorf("%s with profile %v and model %q: got %T, want allowed=%t", check.subject.Name, check.profile, check.model, decision, check.allowed)
		}
	}
}

func TestIndexRefusesAScopedRuleWithAPrunedSelector(t *testing.T) {
	index := NewIndex(time.Second)
	pruned := exactActions()
	pruned.Type = policyapi.ActionAutoApproveProfileRuleType
	const set = "pruned-profile-rule"
	index.Rules.PutPolicySet(&policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{Name: set},
		Spec:       policyapi.PolicySetSpec{Rules: []policyapi.Rule{pruned}},
	})
	resolved := index.Rules.Resolve([]string{set})
	if len(resolved.Sets) != 0 || len(resolved.Refused) != 1 {
		t.Fatalf("profile-scoped set with a pruned selector unexpectedly resolved: %+v", resolved)
	}
}

func TestInformerDoesNotWriteBindingConditions(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	subject := reader.ServiceAccount{Namespace: f.callers, Name: "test-workload"}
	f.seed(f.policySet("test-auto", exactActions()))
	grant := f.policyBinding(f.policy, "test-grant", subject, "test-auto")
	f.seed(grant)
	f.identities.ReportBindingCondition(t, grant.Name, &resourcepb.Condition{
		Type: "EnvironmentReady", Status: "True", Reason: "Applied", Message: "another service's report",
	})
	before := f.binding(f.policy, grant.Name)
	f.start()

	f.eventually("the effective policy index to sync", f.index.Health.Available)
	after := f.binding(f.policy, grant.Name)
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
