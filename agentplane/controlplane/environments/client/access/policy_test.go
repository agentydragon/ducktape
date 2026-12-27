package access

import (
	"fmt"
	"slices"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"google.golang.org/protobuf/proto"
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
	index := indexFor(t, &resourcepb.EnvironmentSelector{
		Sandbox:       &resourcepb.SandboxTarget{Name: "test-first", Uid: otherUID},
		BoundIdentity: &resourcepb.BoundIdentitySelector{Name: "test-worker", Uid: otherUID},
	}, &resourcepb.EnvironmentSelector{
		Sandbox:       &resourcepb.SandboxTarget{Name: "test-target", Uid: testTarget},
		BoundIdentity: &resourcepb.BoundIdentitySelector{Name: "test-worker", Uid: otherUID},
	})
	target := environment("test-target", testTarget, "test-worker")
	if Denied == Evaluate(index, caller(), resume, target) {
		t.Fatal("a Sandbox matching both fields of one selector was refused")
	}

	for name, environment := range map[string]Environment{
		"wrong incarnation":      environment("test-target", otherUID, "test-worker"),
		"wrong bound Identity":   environment("test-target", testTarget, "test-other"),
		"missing bound Identity": environment("test-target", testTarget, ""),
		"wrong Sandbox name":     environment("test-other", testTarget, "test-worker"),
	} {
		t.Run(name, func(t *testing.T) {
			if Denied != Evaluate(index, caller(), resume, environment) {
				t.Error("a Sandbox that did not match every selector field was allowed")
			}
		})
	}
}

func TestUIDOnlySelectorRequiresBothPins(t *testing.T) {
	index := indexFor(t, &resourcepb.EnvironmentSelector{
		Sandbox:       &resourcepb.SandboxTarget{Uid: testTarget},
		BoundIdentity: &resourcepb.BoundIdentitySelector{Uid: otherUID},
	})
	target := environment("worker", testTarget, "worker-identity")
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
	for _, bound := range []*resourcepb.BoundIdentitySelector{{Self: true}, {Name: testCaller, Uid: testUID}} {
		index := indexFor(t, &resourcepb.EnvironmentSelector{BoundIdentity: bound})
		target := environment("test-target", testTarget, testCaller)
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
	index := indexFor(t, &resourcepb.EnvironmentSelector{
		BoundIdentity: &resourcepb.BoundIdentitySelector{Self: true},
	})
	if Denied == Evaluate(index, caller(), resume, environment("test-target", testTarget, testCaller)) {
		t.Fatal("a Sandbox bound to the caller did not match boundIdentity:self")
	}
	if Denied != Evaluate(index, caller(), resume, environment("test-target", testTarget, "test-other")) {
		t.Fatal("boundIdentity:self matched an Identity other than the caller")
	}
}

func TestEnvironmentNameWithoutAUIDCannotGrant(t *testing.T) {
	selector := &resourcepb.EnvironmentSelector{Sandbox: &resourcepb.SandboxTarget{Name: "test-target"}}
	if _, err := ParseRule(rule(selector)); err == nil {
		t.Fatal("an unpinned Sandbox name was accepted")
	}
}

func TestEvaluateRequiresAValidSupportedOperationAndIdentityCaller(t *testing.T) {
	index := indexFor(t, &resourcepb.EnvironmentSelector{Sandbox: &resourcepb.SandboxTarget{Uid: testTarget}})
	target := environment("test-target", testTarget, "test-worker")
	for name, args := range map[string]struct {
		caller      reader.Identity
		operation   string
		environment Environment
	}{
		"unsupported operation":  {caller: caller(), operation: "bind_session", environment: target},
		"caller without a grant": {caller: reader.Identity{Name: "test-other", UID: otherUID}, operation: resume, environment: target},
		"empty caller name":      {caller: reader.Identity{UID: testUID}, operation: resume, environment: target},
		"empty caller UID":       {caller: reader.Identity{Name: testCaller}, operation: resume, environment: target},
		"nil Sandbox":            {caller: caller(), operation: resume},
	} {
		t.Run(name, func(t *testing.T) {
			if Denied != Evaluate(index, args.caller, args.operation, args.environment) {
				t.Error("invalid caller or operation was allowed")
			}
		})
	}
}

func TestParseRuleRefusesOperationsFieldsAndMalformedSelectors(t *testing.T) {
	valid := rule(&resourcepb.EnvironmentSelector{Sandbox: &resourcepb.SandboxTarget{Uid: testTarget}})
	invalid := map[string]*resourcepb.Rule{
		"wrong type":            {Type: "session_inbox_access", Operations: []string{resume}, Environments: valid.Environments},
		"missing operation":     {Type: ruleType, Environments: valid.Environments},
		"unsupported operation": ruleWithOperations([]string{"delete"}, valid.Environments...),
		"duplicate operation":   ruleWithOperations([]string{resume, resume}, valid.Environments...),
		"missing selectors":     {Type: ruleType, Operations: []string{resume}},
		"empty selector":        rule(&resourcepb.EnvironmentSelector{}),
		"empty Sandbox name":    rule(&resourcepb.EnvironmentSelector{Sandbox: &resourcepb.SandboxTarget{}}),
		"unresolved name":       rule(&resourcepb.EnvironmentSelector{BoundIdentity: &resourcepb.BoundIdentitySelector{Name: "test-worker"}}),
		"pin on self":           rule(&resourcepb.EnvironmentSelector{BoundIdentity: &resourcepb.BoundIdentitySelector{Self: true, Uid: testUID}}),
		"empty bound Identity":  rule(&resourcepb.EnvironmentSelector{BoundIdentity: &resourcepb.BoundIdentitySelector{}}),
		"name and self":         rule(&resourcepb.EnvironmentSelector{BoundIdentity: &resourcepb.BoundIdentitySelector{Name: "test-worker", Self: true}}),
		"irrelevant field": func() *resourcepb.Rule {
			r := proto.CloneOf(valid)
			r.Targets = &resourcepb.SandboxTargets{AllSandboxes: true}
			return r
		}(),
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
	index.PutPolicySet(&policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-set", Uid: testSetUID},
		Spec: &resourcepb.PolicySetSpec{Rules: []*resourcepb.Rule{
			rule(&resourcepb.EnvironmentSelector{Sandbox: &resourcepb.SandboxTarget{Uid: testTarget}}),
			ruleWithOperations([]string{"delete"}, &resourcepb.EnvironmentSelector{Sandbox: &resourcepb.SandboxTarget{Uid: testTarget}}),
		}},
	})
	index.PutIdentity(auth.Identity{Name: testCaller, UID: testUID})
	index.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-binding"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Uid: testUID}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: testSetUID}},
		},
	})

	resolved := index.Resolve([]string{"test-set"})
	if len(resolved.Refused) != 1 {
		t.Fatalf("refused PolicySets = %v, want one refused set", resolved.Refused)
	}
	if Denied != Evaluate(index, caller(), resume, environment("test-target", testTarget, "test-worker")) {
		t.Fatal("a PolicySet containing an unsupported rule granted its valid rule")
	}
}

func caller() reader.Identity { return reader.Identity{Name: testCaller, UID: testUID} }

func environment(name string, uid types.UID, identity string) Environment {
	result := Environment{Name: name, UID: uid}
	if identity != "" {
		result.Identity = &reader.Identity{Name: identity, UID: otherUID}
		if identity == testCaller {
			result.Identity.UID = testUID
		}
	}
	return result
}

func indexFor(t *testing.T, selectors ...*resourcepb.EnvironmentSelector) *reader.Index[Rule] {
	t.Helper()
	index := NewIndex()
	index.PutPolicySet(&policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-set", Uid: testSetUID},
		Spec:     &resourcepb.PolicySetSpec{Rules: []*resourcepb.Rule{rule(selectors...)}},
	})
	index.PutIdentity(auth.Identity{Name: testCaller, UID: testUID})
	index.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-binding"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Uid: testUID}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: testSetUID}},
		},
	})
	if got := index.Resolve([]string{"test-set"}); len(got.Refused) > 0 || got.Rules() != 1 {
		t.Fatalf("PolicySet did not parse: %+v", got)
	}
	return index
}

func rule(selectors ...*resourcepb.EnvironmentSelector) *resourcepb.Rule {
	return ruleWithOperations([]string{resume}, selectors...)
}

func ruleWithOperations(operations []string, selectors ...*resourcepb.EnvironmentSelector) *resourcepb.Rule {
	return &resourcepb.Rule{Type: ruleType, Operations: operations, Environments: selectors}
}

func TestOperationsGrantOnlyTheirNamedCapability(t *testing.T) {
	for _, operations := range [][]string{{read}, {resume}, {bindSession}, {resume, bindSession}, {read, resume, bindSession}} {
		t.Run(fmt.Sprint(operations), func(t *testing.T) {
			index := indexFor(t, &resourcepb.EnvironmentSelector{BoundIdentity: &resourcepb.BoundIdentitySelector{Self: true}})
			index.PutPolicySet(&policypb.PolicySet{Identity: &policypb.PolicyResourceIdentity{Name: "test-set", Uid: testSetUID}, Spec: &resourcepb.PolicySetSpec{Rules: []*resourcepb.Rule{ruleWithOperations(operations, &resourcepb.EnvironmentSelector{BoundIdentity: &resourcepb.BoundIdentitySelector{Self: true}})}}})
			target := environment("test-target", testTarget, testCaller)
			for _, operation := range []string{read, resume, bindSession} {
				if got := Evaluate(index, caller(), operation, target) != Denied; got != slices.Contains(operations, operation) {
					t.Fatalf("%v grants %s = %v", operations, operation, got)
				}
			}
		})
	}
}

func TestBindSessionNamedEnvironmentAlsoPinsBoundIdentity(t *testing.T) {
	for _, uid := range []string{"", testTarget} {
		named := &resourcepb.EnvironmentSelector{Sandbox: &resourcepb.SandboxTarget{Name: "test-target", Uid: uid}}
		if _, err := ParseRule(ruleWithOperations([]string{bindSession}, named)); err == nil {
			t.Fatalf("bind_session accepted a Sandbox without boundIdentity (UID %s)", uid)
		}
		named.BoundIdentity = &resourcepb.BoundIdentitySelector{Name: "test-worker", Uid: otherUID}
		if _, err := ParseRule(ruleWithOperations([]string{resume, bindSession}, named)); (err == nil) != (uid != "") {
			t.Fatalf("Sandbox UID %q with bound Identity: %v", uid, err)
		}
	}
}

func TestEvaluateReportsWhetherOnlyBoundIdentitySelectorsGrant(t *testing.T) {
	byUID := &resourcepb.EnvironmentSelector{Sandbox: &resourcepb.SandboxTarget{Uid: testTarget}}
	otherPin := &resourcepb.EnvironmentSelector{Sandbox: &resourcepb.SandboxTarget{Uid: "other-uid"}}
	bound := &resourcepb.EnvironmentSelector{BoundIdentity: &resourcepb.BoundIdentitySelector{Name: "test-worker", Uid: otherUID}}
	self := &resourcepb.EnvironmentSelector{BoundIdentity: &resourcepb.BoundIdentitySelector{Self: true}}
	namedAndBound := &resourcepb.EnvironmentSelector{
		Sandbox: &resourcepb.SandboxTarget{Uid: testTarget}, BoundIdentity: &resourcepb.BoundIdentitySelector{Name: "test-worker", Uid: otherUID},
	}
	for name, tc := range map[string]struct {
		selectors []*resourcepb.EnvironmentSelector
		identity  string
		want      Grant
	}{
		"a Sandbox selector":                           {[]*resourcepb.EnvironmentSelector{byUID}, "test-worker", Granted},
		"a bound Identity selector":                    {[]*resourcepb.EnvironmentSelector{bound}, "test-worker", GrantedViaBoundIdentity},
		"boundIdentity:self":                           {[]*resourcepb.EnvironmentSelector{self}, testCaller, GrantedViaBoundIdentity},
		"a Sandbox selector that also names the bound": {[]*resourcepb.EnvironmentSelector{namedAndBound}, "test-worker", GrantedViaBoundIdentity},
		"a bound selector then a Sandbox selector":     {[]*resourcepb.EnvironmentSelector{bound, byUID}, "test-worker", Granted},
		"a bound selector beside an unmatched Sandbox": {[]*resourcepb.EnvironmentSelector{bound, otherPin}, "test-worker", GrantedViaBoundIdentity},
		"no matching selector":                         {[]*resourcepb.EnvironmentSelector{bound, otherPin}, "test-other", Denied},
	} {
		t.Run(name, func(t *testing.T) {
			index := indexFor(t, tc.selectors...)
			if got := Evaluate(index, caller(), resume, environment("test-target", testTarget, tc.identity)); got != tc.want {
				t.Errorf("Evaluate = %v, want %v", got, tc.want)
			}
		})
	}
}
