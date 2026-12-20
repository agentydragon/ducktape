package sessionaccess

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/policy/sessionaccess/sessionrule"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/reader"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestIdentityGrants(t *testing.T) {
	caller := reader.Identity{Name: "parent", UID: "parent-uid"}
	worker := reader.Identity{Name: "worker", UID: "00000000-0000-4000-8000-000000000001"}
	index := NewIndex()
	index.PutIdentity(auth.Identity(caller))
	check := func(want Permission) {
		t.Helper()
		scope := Resolve(index, caller)
		if scope[caller] != Read|Control || scope[worker] != want ||
			scope[reader.Identity{Name: worker.Name, UID: "replacement"}] != 0 {
			t.Fatalf("scope = %v, want worker permissions %d and only implicit self access", scope, want)
		}
	}
	bind := func(op, name string) {
		meta := metav1.ObjectMeta{Name: op, Namespace: "test", UID: types.UID("uid-" + op)}
		index.PutPolicySet(&policyapi.PolicySet{ObjectMeta: meta, Spec: policyapi.PolicySetSpec{Rules: []policyapi.Rule{
			{Type: RuleType, Operations: []string{op}, TargetIdentity: &policyapi.SessionIdentity{Name: name, UID: types.UID(worker.UID)}},
		}}})
		index.PutBinding(&policyapi.PolicyBinding{ObjectMeta: meta, Spec: policyapi.PolicyBindingSpec{
			Subject: policyapi.Subject{Identity: &policyapi.IdentityRef{Name: caller.Name, UID: caller.UID}}, PolicySetRefs: []policyapi.SetReference{{Name: op, UID: string(meta.UID)}},
		}})
	}
	check(0)
	bind("create", worker.Name)
	check(0)
	bind("control", "")
	check(0)
	index.PutIdentity(auth.Identity(worker))
	check(Control | Read)
	bind("create", "")
	check(Create | Control | Read)
	bind("read", "")
	index.DeleteBinding("control")
	check(Create | Read)
	index.DeleteIdentity(worker.Name)
	index.PutIdentity(auth.Identity{Name: worker.Name, UID: "replacement"})
	check(0)
	index.DeleteBinding("read")
	check(0)
	index.DeleteIdentity(caller.Name)
	check(0)
}

func TestRejectsIncompleteOrAmbiguousRules(t *testing.T) {
	for _, ops := range [][]string{nil, {"read", "other"}, {"create", "create"}} {
		if _, err := sessionrule.ParseRule(policyapi.Rule{Type: RuleType, Operations: ops, TargetIdentity: &policyapi.SessionIdentity{Name: "worker", UID: "00000000-0000-4000-8000-000000000001"}}); err == nil {
			t.Errorf("accepted %v", ops)
		}
	}
	if _, err := sessionrule.ParseRule(policyapi.Rule{Type: RuleType, Operations: []string{"control"}, TargetIdentity: &policyapi.SessionIdentity{Name: "worker"}}); err == nil {
		t.Error("accepted a name-only target")
	}
}
