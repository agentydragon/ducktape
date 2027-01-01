package access

import (
	"fmt"
	"slices"
	"testing"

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
		Environment:   &resourcepb.EnvironmentTarget{Uid: otherUID},
		BoundIdentity: &resourcepb.BoundIdentitySelector{Uid: otherUID},
	}, &resourcepb.EnvironmentSelector{
		Environment:   &resourcepb.EnvironmentTarget{Uid: testTarget},
		BoundIdentity: &resourcepb.BoundIdentitySelector{Uid: otherUID},
	})
	target := environment("test-target", testTarget, "test-worker")
	if Denied == Evaluate(index, caller(), resourcepb.EnvironmentAccess_OPERATION_RESUME, target) {
		t.Fatal("an Environment matching both fields of one selector was refused")
	}

	for name, environment := range map[string]Environment{
		"wrong incarnation":      environment("test-target", otherUID, "test-worker"),
		"wrong bound Identity":   environment("test-target", testTarget, "test-other"),
		"missing bound Identity": environment("test-target", testTarget, ""),
	} {
		// Selectors match by UID only, so a wrong bound Identity must
		// differ by UID, not just by name.
		if name == "wrong bound Identity" {
			environment.Identity.UID = testUID
		}
		if name == "wrong incarnation" {
			environment.UID = types.UID(testSetUID)
		}
		t.Run(name, func(t *testing.T) {
			if Denied != Evaluate(index, caller(), resourcepb.EnvironmentAccess_OPERATION_RESUME, environment) {
				t.Error("an Environment that did not match every selector field was allowed")
			}
		})
	}
	// A different name with the matching UIDs is the same incarnation.
	if Denied == Evaluate(index, caller(), resourcepb.EnvironmentAccess_OPERATION_RESUME, environment("test-other", testTarget, "test-worker")) {
		t.Error("an Environment matching by UID only was refused")
	}
}

func TestUIDOnlySelectorRequiresBothPins(t *testing.T) {
	index := indexFor(t, &resourcepb.EnvironmentSelector{
		Environment:   &resourcepb.EnvironmentTarget{Uid: testTarget},
		BoundIdentity: &resourcepb.BoundIdentitySelector{Uid: otherUID},
	})
	target := environment("worker", testTarget, "worker-identity")
	if Evaluate(index, caller(), resourcepb.EnvironmentAccess_OPERATION_RESUME, target) != GrantedViaBoundIdentity {
		t.Fatal("matching UIDs did not grant access fenced by the binding")
	}
	target.Identity.UID = testUID
	if Evaluate(index, caller(), resourcepb.EnvironmentAccess_OPERATION_RESUME, target) != Denied {
		t.Fatal("grant survived an Identity replacement")
	}
	target.Identity.UID = otherUID
	target.UID = otherUID
	if Evaluate(index, caller(), resourcepb.EnvironmentAccess_OPERATION_RESUME, target) != Denied {
		t.Fatal("grant survived an Environment replacement")
	}
}

func TestBoundIdentityDoesNotFollowSameNameReplacement(t *testing.T) {
	for _, bound := range []*resourcepb.BoundIdentitySelector{{Self: true}, {Uid: testUID}} {
		index := indexFor(t, &resourcepb.EnvironmentSelector{BoundIdentity: bound})
		target := environment("test-target", testTarget, testCaller)
		if Evaluate(index, caller(), resourcepb.EnvironmentAccess_OPERATION_RESUME, target) == Denied {
			t.Fatal("original Identity refused")
		}
		target.Identity.UID = otherUID
		if Evaluate(index, caller(), resourcepb.EnvironmentAccess_OPERATION_RESUME, target) != Denied {
			t.Fatal("replacement inherited grant")
		}
	}
}

func TestSelfSelectorResolvesAgainstTheLookupIdentity(t *testing.T) {
	index := indexFor(t, &resourcepb.EnvironmentSelector{
		BoundIdentity: &resourcepb.BoundIdentitySelector{Self: true},
	})
	if Denied == Evaluate(index, caller(), resourcepb.EnvironmentAccess_OPERATION_RESUME, environment("test-target", testTarget, testCaller)) {
		t.Fatal("an Environment bound to the caller did not match boundIdentity:self")
	}
	if Denied != Evaluate(index, caller(), resourcepb.EnvironmentAccess_OPERATION_RESUME, environment("test-target", testTarget, "test-other")) {
		t.Fatal("boundIdentity:self matched an Identity other than the caller")
	}
}

func TestRetiredEnvironmentNameCannotGrant(t *testing.T) {
	target := &resourcepb.EnvironmentTarget{}
	target.ProtoReflect().SetUnknown([]byte{0x0a, 1, 'x'}) // retired field 1
	selector := &resourcepb.EnvironmentSelector{Environment: target}
	if _, err := ParseRule(rule(selector)); err == nil {
		t.Fatal("an unpinned Environment name was accepted")
	}
}

func TestEvaluateRequiresAValidSupportedOperationAndIdentityCaller(t *testing.T) {
	index := indexFor(t, &resourcepb.EnvironmentSelector{Environment: &resourcepb.EnvironmentTarget{Uid: testTarget}})
	target := environment("test-target", testTarget, "test-worker")
	for name, args := range map[string]struct {
		caller      reader.Identity
		operation   resourcepb.EnvironmentAccess_Operation
		environment Environment
	}{
		"unsupported operation":  {caller: caller(), operation: 999, environment: target},
		"caller without a grant": {caller: reader.Identity{UID: otherUID}, operation: resourcepb.EnvironmentAccess_OPERATION_RESUME, environment: target},
		"empty caller UID":       {caller: reader.Identity{}, operation: resourcepb.EnvironmentAccess_OPERATION_RESUME, environment: target},
		"nil Environment":        {caller: caller(), operation: resourcepb.EnvironmentAccess_OPERATION_RESUME},
	} {
		t.Run(name, func(t *testing.T) {
			if Denied != Evaluate(index, args.caller, args.operation, args.environment) {
				t.Error("invalid caller or operation was allowed")
			}
		})
	}
}

func TestParseRuleRefusesOperationsFieldsAndMalformedSelectors(t *testing.T) {
	valid := rule(&resourcepb.EnvironmentSelector{Environment: &resourcepb.EnvironmentTarget{Uid: testTarget}})
	invalid := map[string]*resourcepb.Grant{
		"wrong type":               {Permission: &resourcepb.Grant_Session{Session: &resourcepb.SessionAccess{}}},
		"missing operation":        {Permission: &resourcepb.Grant_Environment{Environment: &resourcepb.EnvironmentAccess{Environments: valid.GetEnvironment().Environments}}},
		"unsupported operation":    ruleWithOperations([]resourcepb.EnvironmentAccess_Operation{999}, valid.GetEnvironment().Environments...),
		"duplicate operation":      ruleWithOperations([]resourcepb.EnvironmentAccess_Operation{resourcepb.EnvironmentAccess_OPERATION_RESUME, resourcepb.EnvironmentAccess_OPERATION_RESUME}, valid.GetEnvironment().Environments...),
		"missing selectors":        {Permission: &resourcepb.Grant_Environment{Environment: &resourcepb.EnvironmentAccess{Operations: []resourcepb.EnvironmentAccess_Operation{resourcepb.EnvironmentAccess_OPERATION_RESUME}}}},
		"empty selector":           rule(&resourcepb.EnvironmentSelector{}),
		"empty Environment target": rule(&resourcepb.EnvironmentSelector{Environment: &resourcepb.EnvironmentTarget{}}),
		"pin on self":              rule(&resourcepb.EnvironmentSelector{BoundIdentity: &resourcepb.BoundIdentitySelector{Self: true, Uid: testUID}}),
		"empty bound Identity":     rule(&resourcepb.EnvironmentSelector{BoundIdentity: &resourcepb.BoundIdentitySelector{}}),
		"irrelevant field": func() *resourcepb.Grant {
			r := proto.CloneOf(valid)
			r.ProtoReflect().SetUnknown([]byte{8, 1})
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

func TestRetiredBoundIdentityNameGrantsNothing(t *testing.T) {
	bound := &resourcepb.BoundIdentitySelector{Uid: otherUID}
	index := indexFor(t, &resourcepb.EnvironmentSelector{BoundIdentity: bound})
	target := environment("test-target", testTarget, "test-worker")
	if Evaluate(index, caller(), resourcepb.EnvironmentAccess_OPERATION_RESUME, target) == Denied {
		t.Fatal("matching UID did not grant access")
	}
	legacy := proto.CloneOf(bound)
	legacy.ProtoReflect().SetUnknown([]byte{0x0a, 1, 'x'}) // retired field 1
	index.PutPolicySet(&policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-set", Uid: testSetUID},
		Spec:     &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{rule(&resourcepb.EnvironmentSelector{BoundIdentity: legacy})}},
	})
	if Evaluate(index, caller(), resourcepb.EnvironmentAccess_OPERATION_RESUME, target) != Denied {
		t.Fatal("grant with a retired name still authorized access")
	}
}

func TestUnsupportedRulesAreRefusedByTheSharedReaderAndGrantNothing(t *testing.T) {
	index := NewIndex()
	index.PutPolicySet(&policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-set", Uid: testSetUID},
		Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{
			rule(&resourcepb.EnvironmentSelector{Environment: &resourcepb.EnvironmentTarget{Uid: testTarget}}),
			ruleWithOperations([]resourcepb.EnvironmentAccess_Operation{999}, &resourcepb.EnvironmentSelector{Environment: &resourcepb.EnvironmentTarget{Uid: testTarget}}),
		}},
	})
	index.PutIdentity(testUID)
	index.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-binding"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: testUID}}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: testSetUID}},
		},
	})

	resolved := index.Resolve([]string{"test-set"})
	if len(resolved.Refused) != 1 {
		t.Fatalf("refused PolicySets = %v, want one refused set", resolved.Refused)
	}
	if Denied != Evaluate(index, caller(), resourcepb.EnvironmentAccess_OPERATION_RESUME, environment("test-target", testTarget, "test-worker")) {
		t.Fatal("a PolicySet containing an unsupported rule granted its valid rule")
	}
}

func caller() reader.Identity { return reader.Identity{UID: testUID} }

func environment(name string, uid types.UID, identity string) Environment {
	result := Environment{Name: name, UID: uid}
	if identity != "" {
		result.Identity = &reader.Identity{UID: otherUID}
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
		Spec:     &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{rule(selectors...)}},
	})
	index.PutIdentity(testUID)
	index.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-binding"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: testUID}}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: testSetUID}},
		},
	})
	if got := index.Resolve([]string{"test-set"}); len(got.Refused) > 0 || got.Rules() != 1 {
		t.Fatalf("PolicySet did not parse: %+v", got)
	}
	return index
}

func rule(selectors ...*resourcepb.EnvironmentSelector) *resourcepb.Grant {
	return ruleWithOperations([]resourcepb.EnvironmentAccess_Operation{resourcepb.EnvironmentAccess_OPERATION_RESUME}, selectors...)
}

func ruleWithOperations(operations []resourcepb.EnvironmentAccess_Operation, selectors ...*resourcepb.EnvironmentSelector) *resourcepb.Grant {
	return &resourcepb.Grant{Permission: &resourcepb.Grant_Environment{Environment: &resourcepb.EnvironmentAccess{Operations: operations, Environments: selectors}}}
}

func TestOperationsGrantOnlyTheirNamedCapability(t *testing.T) {
	for _, operations := range [][]resourcepb.EnvironmentAccess_Operation{{resourcepb.EnvironmentAccess_OPERATION_READ}, {resourcepb.EnvironmentAccess_OPERATION_RESUME}, {resourcepb.EnvironmentAccess_OPERATION_BIND_SESSION}, {resourcepb.EnvironmentAccess_OPERATION_RESUME, resourcepb.EnvironmentAccess_OPERATION_BIND_SESSION}, {resourcepb.EnvironmentAccess_OPERATION_READ, resourcepb.EnvironmentAccess_OPERATION_RESUME, resourcepb.EnvironmentAccess_OPERATION_BIND_SESSION}, {resourcepb.EnvironmentAccess_OPERATION_SUSPEND}, {resourcepb.EnvironmentAccess_OPERATION_CONFIGURE}, {resourcepb.EnvironmentAccess_OPERATION_READ, resourcepb.EnvironmentAccess_OPERATION_RESUME, resourcepb.EnvironmentAccess_OPERATION_BIND_SESSION, resourcepb.EnvironmentAccess_OPERATION_SUSPEND, resourcepb.EnvironmentAccess_OPERATION_CONFIGURE}} {
		t.Run(fmt.Sprint(operations), func(t *testing.T) {
			index := indexFor(t, &resourcepb.EnvironmentSelector{BoundIdentity: &resourcepb.BoundIdentitySelector{Self: true}})
			index.PutPolicySet(&policypb.PolicySet{Identity: &policypb.PolicyResourceIdentity{Name: "test-set", Uid: testSetUID}, Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{ruleWithOperations(operations, &resourcepb.EnvironmentSelector{BoundIdentity: &resourcepb.BoundIdentitySelector{Self: true}})}}})
			target := environment("test-target", testTarget, testCaller)
			for _, operation := range []resourcepb.EnvironmentAccess_Operation{resourcepb.EnvironmentAccess_OPERATION_READ, resourcepb.EnvironmentAccess_OPERATION_RESUME, resourcepb.EnvironmentAccess_OPERATION_BIND_SESSION, resourcepb.EnvironmentAccess_OPERATION_SUSPEND, resourcepb.EnvironmentAccess_OPERATION_CONFIGURE} {
				if got := Evaluate(index, caller(), operation, target) != Denied; got != slices.Contains(operations, operation) {
					t.Fatalf("%v grants %s = %v", operations, operation, got)
				}
			}
		})
	}
}

func TestCreateAndDeleteGrantsFollowSelfWithoutGrantingPlacement(t *testing.T) {
	self := &resourcepb.EnvironmentSelector{BoundIdentity: &resourcepb.BoundIdentitySelector{Self: true}}
	index := indexFor(t, self)
	index.PutPolicySet(&policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-set", Uid: testSetUID},
		Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{ruleWithOperations([]resourcepb.EnvironmentAccess_Operation{
			resourcepb.EnvironmentAccess_OPERATION_CREATE, resourcepb.EnvironmentAccess_OPERATION_DELETE,
		}, self)}},
	})
	if !CanCreate(index, caller(), testUID) || CanCreate(index, caller(), otherUID) {
		t.Fatal("create must cover only the caller's Identity")
	}
	target := environment("test-target", testTarget, testCaller)
	if Evaluate(index, caller(), resourcepb.EnvironmentAccess_OPERATION_DELETE, target) != GrantedViaBoundIdentity {
		t.Fatal("delete did not match the caller's Environment")
	}
	if Evaluate(index, caller(), resourcepb.EnvironmentAccess_OPERATION_DELETE, environment("test-other", testTarget, "test-peer")) != Denied {
		t.Fatal("delete matched a peer's Environment")
	}
	for _, op := range []resourcepb.EnvironmentAccess_Operation{resourcepb.EnvironmentAccess_OPERATION_READ, resourcepb.EnvironmentAccess_OPERATION_BIND_SESSION} {
		if Evaluate(index, caller(), op, target) != Denied {
			t.Fatalf("create/delete rule also granted %s", op)
		}
	}
}

func TestCreateRuleRejectsSelectorsOtherThanSelf(t *testing.T) {
	for name, target := range map[string]*resourcepb.EnvironmentSelector{
		"pinned Identity":    {BoundIdentity: &resourcepb.BoundIdentitySelector{Uid: otherUID}},
		"pinned Environment": {BoundIdentity: &resourcepb.BoundIdentitySelector{Self: true}, Environment: &resourcepb.EnvironmentTarget{Uid: testTarget}},
	} {
		t.Run(name, func(t *testing.T) {
			grant := ruleWithOperations([]resourcepb.EnvironmentAccess_Operation{resourcepb.EnvironmentAccess_OPERATION_CREATE}, target)
			if _, err := ParseRule(grant); err == nil {
				t.Fatal("create accepted a selector other than self")
			}
		})
	}
}

func TestBindSessionNamedEnvironmentAlsoPinsBoundIdentity(t *testing.T) {
	for _, uid := range []string{"", testTarget} {
		named := &resourcepb.EnvironmentSelector{Environment: &resourcepb.EnvironmentTarget{Uid: uid}}
		if _, err := ParseRule(ruleWithOperations([]resourcepb.EnvironmentAccess_Operation{resourcepb.EnvironmentAccess_OPERATION_BIND_SESSION}, named)); err == nil {
			t.Fatalf("bind_session accepted an Environment without boundIdentity (UID %s)", uid)
		}
		named.BoundIdentity = &resourcepb.BoundIdentitySelector{Uid: otherUID}
		if _, err := ParseRule(ruleWithOperations([]resourcepb.EnvironmentAccess_Operation{resourcepb.EnvironmentAccess_OPERATION_RESUME, resourcepb.EnvironmentAccess_OPERATION_BIND_SESSION}, named)); (err == nil) != (uid != "") {
			t.Fatalf("Environment UID %q with bound Identity: %v", uid, err)
		}
	}
}

func TestEvaluateReportsWhetherOnlyBoundIdentitySelectorsGrant(t *testing.T) {
	byUID := &resourcepb.EnvironmentSelector{Environment: &resourcepb.EnvironmentTarget{Uid: testTarget}}
	otherPin := &resourcepb.EnvironmentSelector{Environment: &resourcepb.EnvironmentTarget{Uid: "other-uid"}}
	bound := &resourcepb.EnvironmentSelector{BoundIdentity: &resourcepb.BoundIdentitySelector{Uid: otherUID}}
	self := &resourcepb.EnvironmentSelector{BoundIdentity: &resourcepb.BoundIdentitySelector{Self: true}}
	namedAndBound := &resourcepb.EnvironmentSelector{
		Environment: &resourcepb.EnvironmentTarget{Uid: testTarget}, BoundIdentity: &resourcepb.BoundIdentitySelector{Uid: otherUID},
	}
	for name, tc := range map[string]struct {
		selectors   []*resourcepb.EnvironmentSelector
		identity    string
		identityUID string
		want        Grant
	}{
		"an Environment selector":                           {selectors: []*resourcepb.EnvironmentSelector{byUID}, identity: "test-worker", want: Granted},
		"a bound Identity selector":                         {selectors: []*resourcepb.EnvironmentSelector{bound}, identity: "test-worker", want: GrantedViaBoundIdentity},
		"boundIdentity:self":                                {selectors: []*resourcepb.EnvironmentSelector{self}, identity: testCaller, want: GrantedViaBoundIdentity},
		"an Environment selector that also names the bound": {selectors: []*resourcepb.EnvironmentSelector{namedAndBound}, identity: "test-worker", want: GrantedViaBoundIdentity},
		"a bound selector then an Environment selector":     {selectors: []*resourcepb.EnvironmentSelector{bound, byUID}, identity: "test-worker", want: Granted},
		"a bound selector beside an unmatched Environment":  {selectors: []*resourcepb.EnvironmentSelector{bound, otherPin}, identity: "test-worker", want: GrantedViaBoundIdentity},
		"no matching selector":                              {selectors: []*resourcepb.EnvironmentSelector{bound, otherPin}, identity: "test-other", identityUID: testUID, want: Denied},
	} {
		t.Run(name, func(t *testing.T) {
			index := indexFor(t, tc.selectors...)
			target := environment("test-target", testTarget, tc.identity)
			if tc.identityUID != "" && target.Identity != nil {
				target.Identity.UID = tc.identityUID
			}
			if got := Evaluate(index, caller(), resourcepb.EnvironmentAccess_OPERATION_RESUME, target); got != tc.want {
				t.Errorf("Evaluate = %v, want %v", got, tc.want)
			}
		})
	}
}
