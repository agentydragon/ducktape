package sessionaccess

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"

	"github.com/agentydragon/ducktape/agentplane/policy/client/sessionaccess/sessionrule"

	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
)

func TestIdentityGrants(t *testing.T) {
	caller := reader.Identity{UID: "parent-uid"}
	worker := reader.Identity{UID: "00000000-0000-4000-8000-000000000001"}
	index := NewIndex()
	index.PutIdentity(caller.UID)
	check := func(want Permission) {
		t.Helper()
		scope := Resolve(index, caller)
		if scope[caller] != Read|Control|SendInboxMessage || scope[worker] != want ||
			scope[reader.Identity{UID: "replacement"}] != 0 {
			t.Fatalf("scope = %v, want worker permissions %d and only implicit self access", scope, want)
		}
	}
	bind := func(op string, retiredName bool) {
		target := &resourcepb.SessionIdentity{Uid: worker.UID}
		if retiredName {
			// An old writer supplied field 1 (name = "worker") alongside the UID.
			target.ProtoReflect().SetUnknown([]byte("\x0a\x06worker"))
		}
		identity := &policypb.PolicyResourceIdentity{Name: op, Namespace: "test", Uid: "uid-" + op}
		index.PutPolicySet(&policypb.PolicySet{
			Identity: identity,
			Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{
				{Permission: &resourcepb.Grant_Session{Session: &resourcepb.SessionAccess{Operations: []resourcepb.SessionAccess_Operation{map[string]resourcepb.SessionAccess_Operation{"read": resourcepb.SessionAccess_OPERATION_READ, "control": resourcepb.SessionAccess_OPERATION_CONTROL, "create": resourcepb.SessionAccess_OPERATION_CREATE, "send_inbox_message": resourcepb.SessionAccess_OPERATION_SEND_INBOX_MESSAGE}[op]}, TargetIdentity: target}}},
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
	bind("create", true)
	check(0)
	bind("control", false)
	check(0)
	index.PutIdentity(worker.UID)
	check(Control | Read)
	bind("create", false)
	check(Create | Control | Read)
	bind("send_inbox_message", false)
	check(Create | Control | Read | SendInboxMessage)
	bind("read", false)
	index.DeleteBinding("control")
	check(Create | Read | SendInboxMessage)
	index.DeleteIdentity(worker.UID)
	index.PutIdentity("replacement")
	check(0)
	index.DeleteBinding("read")
	check(0)
	index.DeleteIdentity(caller.UID)
	check(0)
}

func TestSelfTargetGrantsCreateOnEachSubjectOnly(t *testing.T) {
	first := reader.Identity{UID: "00000000-0000-4000-8000-000000000001"}
	second := reader.Identity{UID: "00000000-0000-4000-8000-000000000002"}
	index := NewIndex()
	index.PutIdentity(first.UID)
	index.PutIdentity(second.UID)
	set := &policypb.PolicyResourceIdentity{Name: "test-create-as-self", Namespace: "test", Uid: "uid-test-create-as-self"}
	index.PutPolicySet(&policypb.PolicySet{Identity: set, Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{
		{Permission: &resourcepb.Grant_Session{Session: &resourcepb.SessionAccess{Operations: []resourcepb.SessionAccess_Operation{resourcepb.SessionAccess_OPERATION_CREATE}, TargetIdentity: &resourcepb.SessionIdentity{Self: true}}}},
	}}})
	index.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-all-identities", Namespace: "test"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}}, PolicySetRefs: []*resourcepb.SetReference{{Uid: set.Uid}},
		},
	})
	for _, caller := range []reader.Identity{first, second} {
		scope := Resolve(index, caller)
		if len(scope) != 1 || scope[caller] != Read|Control|SendInboxMessage|Create {
			t.Errorf("Resolve(%v) = %v, want only create, read, control and send on itself", caller, scope)
		}
	}
}

func TestRejectsIncompleteOrAmbiguousRules(t *testing.T) {
	for _, ops := range [][]resourcepb.SessionAccess_Operation{nil, {resourcepb.SessionAccess_OPERATION_READ, 999}, {resourcepb.SessionAccess_OPERATION_CREATE, resourcepb.SessionAccess_OPERATION_CREATE}} {
		if _, err := sessionrule.ParseRule(&resourcepb.Grant{Permission: &resourcepb.Grant_Session{Session: &resourcepb.SessionAccess{Operations: ops, TargetIdentity: &resourcepb.SessionIdentity{Uid: "00000000-0000-4000-8000-000000000001"}}}}); err == nil {
			t.Errorf("accepted %v", ops)
		}
	}
	if _, err := sessionrule.ParseRule(&resourcepb.Grant{Permission: &resourcepb.Grant_Session{Session: &resourcepb.SessionAccess{Operations: []resourcepb.SessionAccess_Operation{resourcepb.SessionAccess_OPERATION_CONTROL}, TargetIdentity: &resourcepb.SessionIdentity{}}}}); err == nil {
		t.Error("accepted an empty target")
	}
	create := []resourcepb.SessionAccess_Operation{resourcepb.SessionAccess_OPERATION_CREATE}
	for name, tc := range map[string]struct {
		operations []resourcepb.SessionAccess_Operation
		target     *resourcepb.SessionIdentity
	}{
		"self with UID":       {create, &resourcepb.SessionIdentity{Self: true, Uid: "00000000-0000-4000-8000-000000000001"}},
		"self read":           {[]resourcepb.SessionAccess_Operation{resourcepb.SessionAccess_OPERATION_READ}, &resourcepb.SessionIdentity{Self: true}},
		"self create+control": {[]resourcepb.SessionAccess_Operation{resourcepb.SessionAccess_OPERATION_CREATE, resourcepb.SessionAccess_OPERATION_CONTROL}, &resourcepb.SessionIdentity{Self: true}},
		"self send":           {[]resourcepb.SessionAccess_Operation{resourcepb.SessionAccess_OPERATION_SEND_INBOX_MESSAGE}, &resourcepb.SessionIdentity{Self: true}},
	} {
		if _, err := sessionrule.ParseRule(&resourcepb.Grant{Permission: &resourcepb.Grant_Session{Session: &resourcepb.SessionAccess{Operations: tc.operations, TargetIdentity: tc.target}}}); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}
