package access

import (
	"fmt"
	"slices"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/reader"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const (
	testCaller = "test-caller"
	testUID    = "00000000-0000-4000-8000-000000000001"
	testTarget = "00000000-0000-4000-8000-000000000002"
	otherUID   = "00000000-0000-4000-8000-000000000003"
	testSetUID = "00000000-0000-4000-8000-000000000004"
)

func TestEvaluateMatchesEachSelectorAsAnAndAndTheListAsAnOr(t *testing.T) {
	index := indexFor(t, policyapi.EnvironmentSelector{
		Sandbox:       &policyapi.SandboxTarget{Name: "test-first", UID: otherUID},
		BoundIdentity: &policyapi.BoundIdentitySelector{Name: "test-worker", UID: otherUID},
	}, policyapi.EnvironmentSelector{
		Sandbox:       &policyapi.SandboxTarget{Name: "test-target", UID: testTarget},
		BoundIdentity: &policyapi.BoundIdentitySelector{Name: "test-worker", UID: otherUID},
	})
	target := sandbox("test-target", testTarget, "test-worker")
	if Denied == Evaluate(index, caller(), resume, target) {
		t.Fatal("a Sandbox matching both fields of one selector was refused")
	}

	for name, sandbox := range map[string]Environment{
		"wrong incarnation":      sandbox("test-target", otherUID, "test-worker"),
		"wrong bound Identity":   sandbox("test-target", testTarget, "test-other"),
		"missing bound Identity": sandbox("test-target", testTarget, ""),
		"wrong Sandbox name":     sandbox("test-other", testTarget, "test-worker"),
	} {
		t.Run(name, func(t *testing.T) {
			if Denied != Evaluate(index, caller(), resume, sandbox) {
				t.Error("a Sandbox that did not match every selector field was allowed")
			}
		})
	}
}

func TestUIDOnlySelectorRequiresBothPins(t *testing.T) {
	index := indexFor(t, policyapi.EnvironmentSelector{
		Sandbox:       &policyapi.SandboxTarget{UID: testTarget},
		BoundIdentity: &policyapi.BoundIdentitySelector{UID: otherUID},
	})
	target := sandbox("worker", testTarget, "worker-identity")
	if Evaluate(index, caller(), resume, target) != GrantedViaBoundIdentity {
		t.Fatal("matching UIDs did not grant access fenced by the binding")
	}
	target.Identity.UID = testUID
	if Evaluate(index, caller(), resume, target) != Denied {
		t.Fatal("grant survived an Identity replacement")
	}
	target.Identity.UID = otherUID
	target.UID = otherUID
	if Evaluate(index, caller(), resume, target) != Denied {
		t.Fatal("grant survived an Environment replacement")
	}
}

func TestBoundIdentityDoesNotFollowSameNameReplacement(t *testing.T) {
	for _, bound := range []*policyapi.BoundIdentitySelector{{Self: true}, {Name: testCaller, UID: testUID}} {
		index := indexFor(t, policyapi.EnvironmentSelector{BoundIdentity: bound})
		target := sandbox("test-target", testTarget, testCaller)
		if Evaluate(index, caller(), resume, target) == Denied {
			t.Fatal("original Identity refused")
		}
		target.Identity.UID = otherUID
		if Evaluate(index, caller(), resume, target) != Denied {
			t.Fatal("replacement inherited grant")
		}
	}
}

func TestSelfSelectorResolvesAgainstTheLookupIdentity(t *testing.T) {
	index := indexFor(t, policyapi.EnvironmentSelector{
		BoundIdentity: &policyapi.BoundIdentitySelector{Self: true},
	})
	if Denied == Evaluate(index, caller(), resume, sandbox("test-target", testTarget, testCaller)) {
		t.Fatal("a Sandbox bound to the caller did not match boundIdentity:self")
	}
	if Denied != Evaluate(index, caller(), resume, sandbox("test-target", testTarget, "test-other")) {
		t.Fatal("boundIdentity:self matched an Identity other than the caller")
	}
}

func TestSandboxNameWithoutAUIDMatchesItsCurrentIncarnation(t *testing.T) {
	index := indexFor(t, policyapi.EnvironmentSelector{
		Sandbox: &policyapi.SandboxTarget{Name: "test-target"},
	})
	if Denied == Evaluate(index, caller(), resume, sandbox("test-target", testTarget, "test-worker")) {
		t.Fatal("a name selector did not match the Sandbox's current incarnation")
	}
}

func TestEvaluateRequiresAValidSupportedOperationAndIdentityCaller(t *testing.T) {
	index := indexFor(t, policyapi.EnvironmentSelector{Sandbox: &policyapi.SandboxTarget{Name: "test-target"}})
	target := sandbox("test-target", testTarget, "test-worker")
	for name, args := range map[string]struct {
		caller    reader.Identity
		operation string
		sandbox   Environment
	}{
		"unsupported operation":  {caller: caller(), operation: "bind_session", sandbox: target},
		"caller without a grant": {caller: reader.Identity{Name: "test-other", UID: otherUID}, operation: resume, sandbox: target},
		"empty caller name":      {caller: reader.Identity{UID: testUID}, operation: resume, sandbox: target},
		"empty caller UID":       {caller: reader.Identity{Name: testCaller}, operation: resume, sandbox: target},
		"nil Sandbox":            {caller: caller(), operation: resume},
	} {
		t.Run(name, func(t *testing.T) {
			if Denied != Evaluate(index, args.caller, args.operation, args.sandbox) {
				t.Error("invalid caller or operation was allowed")
			}
		})
	}
}

func TestParseRuleRefusesOperationsFieldsAndMalformedSelectors(t *testing.T) {
	valid := rule(policyapi.EnvironmentSelector{Sandbox: &policyapi.SandboxTarget{Name: "test-target"}})
	invalid := map[string]policyapi.Rule{
		"wrong type":            {Type: "session_inbox_access", Operations: []string{resume}, Environments: valid.Environments},
		"missing operation":     {Type: ruleType, Environments: valid.Environments},
		"unsupported operation": ruleWithOperations([]string{"delete"}, valid.Environments...),
		"duplicate operation":   ruleWithOperations([]string{resume, resume}, valid.Environments...),
		"missing selectors":     {Type: ruleType, Operations: []string{resume}},
		"empty selector":        rule(policyapi.EnvironmentSelector{}),
		"empty Sandbox name":    rule(policyapi.EnvironmentSelector{Sandbox: &policyapi.SandboxTarget{}}),
		"unresolved name":       rule(policyapi.EnvironmentSelector{BoundIdentity: &policyapi.BoundIdentitySelector{Name: "test-worker"}}),
		"pin on self":           rule(policyapi.EnvironmentSelector{BoundIdentity: &policyapi.BoundIdentitySelector{Self: true, UID: testUID}}),
		"empty bound Identity":  rule(policyapi.EnvironmentSelector{BoundIdentity: &policyapi.BoundIdentitySelector{}}),
		"name and self":         rule(policyapi.EnvironmentSelector{BoundIdentity: &policyapi.BoundIdentitySelector{Name: "test-worker", Self: true}}),
		"irrelevant field":      func() policyapi.Rule { r := valid; r.Targets = &policyapi.SandboxTargets{AllSandboxes: true}; return r }(),
	}
	if _, err := ParseRule(valid); err != nil {
		t.Fatalf("ParseRule(valid) error = %v", err)
	}
	for name, candidate := range invalid {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseRule(candidate); err == nil {
				t.Error("ParseRule accepted malformed or unsupported rule")
			}
		})
	}
}

func TestUnsupportedRulesAreRefusedByTheSharedReaderAndGrantNothing(t *testing.T) {
	index := NewIndex()
	index.PutPolicySet(&policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{Name: "test-set", UID: types.UID(testSetUID)},
		Spec: policyapi.PolicySetSpec{Rules: []policyapi.Rule{
			rule(policyapi.EnvironmentSelector{Sandbox: &policyapi.SandboxTarget{Name: "test-target"}}),
			ruleWithOperations([]string{"delete"}, policyapi.EnvironmentSelector{Sandbox: &policyapi.SandboxTarget{Name: "test-target"}}),
		}},
	})
	index.PutIdentity(auth.Identity{Name: testCaller, UID: testUID})
	index.PutBinding(&policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "test-binding"},
		Spec: policyapi.PolicyBindingSpec{
			Subject:       policyapi.Subject{Identity: &policyapi.IdentityRef{Name: testCaller, UID: testUID}},
			PolicySetRefs: []policyapi.SetReference{{Name: "test-set", UID: testSetUID}},
		},
	})

	resolution := index.Resolve([]string{"test-set"})
	if len(resolution.Refused) != 1 {
		t.Fatalf("refused PolicySets = %v, want one refused set", resolution.Refused)
	}
	if Denied != Evaluate(index, caller(), resume, sandbox("test-target", testTarget, "test-worker")) {
		t.Fatal("a PolicySet containing an unsupported rule granted its valid rule")
	}
}

func caller() reader.Identity { return reader.Identity{Name: testCaller, UID: testUID} }

func sandbox(name string, uid types.UID, identity string) Environment {
	result := Environment{Name: name, UID: uid}
	if identity != "" {
		result.Identity = &reader.Identity{Name: identity, UID: otherUID}
		if identity == testCaller {
			result.Identity.UID = testUID
		}
	}
	return result
}

func indexFor(t *testing.T, selectors ...policyapi.EnvironmentSelector) *reader.Index[Rule] {
	t.Helper()
	index := NewIndex()
	index.PutPolicySet(&policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{Name: "test-set", UID: types.UID(testSetUID)},
		Spec:       policyapi.PolicySetSpec{Rules: []policyapi.Rule{rule(selectors...)}},
	})
	index.PutIdentity(auth.Identity{Name: testCaller, UID: testUID})
	index.PutBinding(&policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "test-binding"},
		Spec: policyapi.PolicyBindingSpec{
			Subject:       policyapi.Subject{Identity: &policyapi.IdentityRef{Name: testCaller, UID: testUID}},
			PolicySetRefs: []policyapi.SetReference{{Name: "test-set", UID: testSetUID}},
		},
	})
	if got := index.Resolve([]string{"test-set"}); len(got.Refused) > 0 || got.Rules() != 1 {
		t.Fatalf("PolicySet did not parse: %+v", got)
	}
	return index
}

func rule(selectors ...policyapi.EnvironmentSelector) policyapi.Rule {
	return ruleWithOperations([]string{resume}, selectors...)
}

func ruleWithOperations(operations []string, selectors ...policyapi.EnvironmentSelector) policyapi.Rule {
	return policyapi.Rule{Type: ruleType, Operations: operations, Environments: selectors}
}

func TestOperationsGrantOnlyTheirNamedCapability(t *testing.T) {
	for _, operations := range [][]string{{read}, {resume}, {bindSession}, {resume, bindSession}, {read, resume, bindSession}} {
		t.Run(fmt.Sprint(operations), func(t *testing.T) {
			index := indexFor(t, policyapi.EnvironmentSelector{BoundIdentity: &policyapi.BoundIdentitySelector{Self: true}})
			index.PutPolicySet(&policyapi.PolicySet{ObjectMeta: metav1.ObjectMeta{Name: "test-set", UID: types.UID(testSetUID)}, Spec: policyapi.PolicySetSpec{Rules: []policyapi.Rule{ruleWithOperations(operations, policyapi.EnvironmentSelector{BoundIdentity: &policyapi.BoundIdentitySelector{Self: true}})}}})
			target := sandbox("test-target", testTarget, testCaller)
			for _, operation := range []string{read, resume, bindSession} {
				if got := Evaluate(index, caller(), operation, target) != Denied; got != slices.Contains(operations, operation) {
					t.Fatalf("%v grants %s = %v", operations, operation, got)
				}
			}
		})
	}
}

func TestBindSessionNamedSandboxAlsoPinsBoundIdentity(t *testing.T) {
	for _, uid := range []types.UID{"", testTarget} {
		named := policyapi.EnvironmentSelector{Sandbox: &policyapi.SandboxTarget{Name: "test-target", UID: uid}}
		if _, err := ParseRule(ruleWithOperations([]string{bindSession}, named)); err == nil {
			t.Fatalf("bind_session accepted a Sandbox without boundIdentity (UID %s)", uid)
		}
		named.BoundIdentity = &policyapi.BoundIdentitySelector{Name: "test-worker", UID: otherUID}
		if _, err := ParseRule(ruleWithOperations([]string{resume, bindSession}, named)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestEvaluateReportsWhetherOnlyBoundIdentitySelectorsGrant(t *testing.T) {
	byName := policyapi.EnvironmentSelector{Sandbox: &policyapi.SandboxTarget{Name: "test-target"}}
	otherName := policyapi.EnvironmentSelector{Sandbox: &policyapi.SandboxTarget{Name: "test-other"}}
	bound := policyapi.EnvironmentSelector{BoundIdentity: &policyapi.BoundIdentitySelector{Name: "test-worker", UID: otherUID}}
	self := policyapi.EnvironmentSelector{BoundIdentity: &policyapi.BoundIdentitySelector{Self: true}}
	namedAndBound := policyapi.EnvironmentSelector{
		Sandbox: &policyapi.SandboxTarget{Name: "test-target"}, BoundIdentity: &policyapi.BoundIdentitySelector{Name: "test-worker", UID: otherUID},
	}
	for name, tc := range map[string]struct {
		selectors []policyapi.EnvironmentSelector
		identity  string
		want      Grant
	}{
		"a Sandbox selector":                           {[]policyapi.EnvironmentSelector{byName}, "test-worker", Granted},
		"a bound Identity selector":                    {[]policyapi.EnvironmentSelector{bound}, "test-worker", GrantedViaBoundIdentity},
		"boundIdentity:self":                           {[]policyapi.EnvironmentSelector{self}, testCaller, GrantedViaBoundIdentity},
		"a Sandbox selector that also names the bound": {[]policyapi.EnvironmentSelector{namedAndBound}, "test-worker", GrantedViaBoundIdentity},
		"a bound selector then a Sandbox selector":     {[]policyapi.EnvironmentSelector{bound, byName}, "test-worker", Granted},
		"a bound selector beside an unmatched Sandbox": {[]policyapi.EnvironmentSelector{bound, otherName}, "test-worker", GrantedViaBoundIdentity},
		"no matching selector":                         {[]policyapi.EnvironmentSelector{bound, otherName}, "test-other", Denied},
	} {
		t.Run(name, func(t *testing.T) {
			index := indexFor(t, tc.selectors...)
			if got := Evaluate(index, caller(), resume, sandbox("test-target", testTarget, tc.identity)); got != tc.want {
				t.Errorf("Evaluate = %v, want %v", got, tc.want)
			}
		})
	}
}
