package sessionaccess

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"

	"github.com/agentydragon/ducktape/agentplane/policy/client/sessionaccess/sessionrule"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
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
		identity := &policypb.PolicyResourceIdentity{Name: op, Namespace: "test", Uid: "uid-" + op}
		index.PutPolicySet(&policypb.PolicySet{
			Identity: identity,
			Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{
				{Permission: &resourcepb.Grant_Session{Session: &resourcepb.SessionAccess{Operations: []resourcepb.SessionAccess_Operation{map[string]resourcepb.SessionAccess_Operation{"read": resourcepb.SessionAccess_OPERATION_READ, "control": resourcepb.SessionAccess_OPERATION_CONTROL, "create": resourcepb.SessionAccess_OPERATION_CREATE}[op]}, TargetIdentity: &resourcepb.SessionIdentity{Name: name, Uid: worker.UID}}}},
			}},
		})
		index.PutBinding(&policypb.PolicyBinding{
			Identity: identity,
			Spec: &resourcepb.PolicyBindingSpec{
				Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: caller.UID}}}, PolicySetRefs: []*resourcepb.SetReference{{Uid: identity.Uid}},
			},
		})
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
	for _, ops := range [][]resourcepb.SessionAccess_Operation{nil, {resourcepb.SessionAccess_OPERATION_READ, 999}, {resourcepb.SessionAccess_OPERATION_CREATE, resourcepb.SessionAccess_OPERATION_CREATE}} {
		if _, err := sessionrule.ParseRule(&resourcepb.Grant{Permission: &resourcepb.Grant_Session{Session: &resourcepb.SessionAccess{Operations: ops, TargetIdentity: &resourcepb.SessionIdentity{Name: "worker", Uid: "00000000-0000-4000-8000-000000000001"}}}}); err == nil {
			t.Errorf("accepted %v", ops)
		}
	}
	if _, err := sessionrule.ParseRule(&resourcepb.Grant{Permission: &resourcepb.Grant_Session{Session: &resourcepb.SessionAccess{Operations: []resourcepb.SessionAccess_Operation{resourcepb.SessionAccess_OPERATION_CONTROL}, TargetIdentity: &resourcepb.SessionIdentity{Name: "worker"}}}}); err == nil {
		t.Error("accepted a name-only target")
	}
}
