package inboxaccess

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
)

const (
	testNamespace = "test-namespace"
	currentUID    = "00000000-0000-4000-8000-000000000001"
	formerUID     = "00000000-0000-4000-8000-000000000002"
)

var (
	sender = reader.ServiceAccount{Namespace: testNamespace, Name: "test-sender"}
	other  = reader.ServiceAccount{Namespace: testNamespace, Name: "test-other"}
)

// recipient is the current incarnation of the test recipient, holding the inbox tags.
func recipient(tags ...string) Recipient {
	return Recipient{Name: "test-recipient", UID: currentUID, InboxTags: tags}
}

func sendRule(targets *resourcepb.SandboxTargets) *resourcepb.Rule {
	return &resourcepb.Rule{Type: ruleType, Operations: []string{sendMessage}, Targets: targets}
}

// policyOf is an index holding one set of the rules, bound to sender.
func policyOf(rules ...*resourcepb.Rule) *reader.Index[Rule] {
	policy := NewRules()
	policy.PutPolicySet(&policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Namespace: testNamespace, Name: "test-set", Uid: "set-uid"},
		Spec:     &resourcepb.PolicySetSpec{Rules: rules},
	})
	policy.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Namespace: testNamespace, Name: "test-binding"},
		Spec:     &resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Namespace: sender.Namespace, Name: sender.Name}, PolicySetRefs: []*resourcepb.SetReference{{Uid: "set-uid"}}},
	})
	return policy
}

func TestASendIsPermittedOnlyToTheEnvironmentsARuleTargets(t *testing.T) {
	named := func(target *resourcepb.SandboxTarget) *resourcepb.SandboxTargets {
		return &resourcepb.SandboxTargets{Sandboxes: []*resourcepb.SandboxTarget{target}}
	}
	cases := []struct {
		name        string
		targets     *resourcepb.SandboxTargets
		environment Recipient
		want        bool
	}{
		{"UID only", named(&resourcepb.SandboxTarget{Uid: currentUID}), recipient(), true},
		{"replaced UID", named(&resourcepb.SandboxTarget{Uid: formerUID}), recipient(), false},
		{"empty selector", named(&resourcepb.SandboxTarget{}), recipient(), false},
		{"named without a UID", named(&resourcepb.SandboxTarget{Name: "test-recipient"}), recipient(), false},
		{"named with its UID", named(&resourcepb.SandboxTarget{Name: "test-recipient", Uid: currentUID}), recipient(), true},
		{"named with another incarnation's UID", named(&resourcepb.SandboxTarget{Name: "test-recipient", Uid: formerUID}), recipient(), false},
		{"another Sandbox named", named(&resourcepb.SandboxTarget{Name: "test-elsewhere"}), recipient(), false},
		{"every Sandbox", &resourcepb.SandboxTargets{AllSandboxes: true}, recipient(), true},
		{"a tag it holds", &resourcepb.SandboxTargets{InboxTags: []string{"test-other-group", "test-group"}}, recipient("test-group"), true},
		{"a tag it does not hold", &resourcepb.SandboxTargets{InboxTags: []string{"test-other-group"}}, recipient("test-group"), false},
		{"a tag, to an untagged Sandbox", &resourcepb.SandboxTargets{InboxTags: []string{"test-group"}}, recipient(), false},
		{
			"a tag it no longer holds beside its UID",
			&resourcepb.SandboxTargets{InboxTags: []string{"test-group"}, Sandboxes: []*resourcepb.SandboxTarget{{Uid: currentUID}}},
			recipient(), true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Permits(policyOf(sendRule(c.targets)), sender, c.environment); got != c.want {
				t.Errorf("PermitsSend = %v, want %v", got, c.want)
			}
		})
	}
}

func TestOnlyTheBoundAccountMaySend(t *testing.T) {
	policy := policyOf(sendRule(&resourcepb.SandboxTargets{AllSandboxes: true}))
	if Permits(policy, other, recipient()) {
		t.Error("an account no binding names may send")
	}
	policy.DeleteBinding("test-binding")
	if Permits(policy, sender, recipient()) {
		t.Error("the account may still send once its binding is gone")
	}
}

func TestOtherReadersRulesGrantNoSend(t *testing.T) {
	policy := policyOf(&resourcepb.Rule{Type: "egress", Hosts: []string{"inbox-access-test.invalid"}})
	if Permits(policy, sender, recipient()) {
		t.Error("an egress rule allows a send")
	}
}

func TestARuleThisServiceCannotEnforceIsRefused(t *testing.T) {
	for name, rule := range map[string]*resourcepb.Rule{
		"no operation":      {Type: ruleType, Targets: &resourcepb.SandboxTargets{AllSandboxes: true}},
		"unknown operation": {Type: ruleType, Operations: []string{"read_transcript"}, Targets: &resourcepb.SandboxTargets{AllSandboxes: true}},
		"no targets":        {Type: ruleType, Operations: []string{sendMessage}},
		"empty targets":     {Type: ruleType, Operations: []string{sendMessage}, Targets: &resourcepb.SandboxTargets{}},
	} {
		if _, err := ParseRule(rule); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
}

// A binding naming an Identity lets exactly the incarnation live under that name send: not a deleted
// predecessor's credential, and not a ServiceAccount of the same name.
func TestABindingNamingAnIdentityLetsItsLiveIncarnationSend(t *testing.T) {
	policy := NewRules()
	policy.PutPolicySet(&policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Namespace: testNamespace, Name: "test-set", Uid: "set-uid"},
		Spec:     &resourcepb.PolicySetSpec{Rules: []*resourcepb.Rule{sendRule(&resourcepb.SandboxTargets{AllSandboxes: true})}},
	})
	policy.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Namespace: testNamespace, Name: "test-binding"},
		Spec:     &resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: currentUID}}}, PolicySetRefs: []*resourcepb.SetReference{{Uid: "set-uid"}}},
	})
	policy.PutIdentity(auth.Identity{Name: "test-agent", UID: currentUID})
	if !Permits(policy, reader.Identity{Name: "test-agent", UID: currentUID}, recipient()) {
		t.Error("the bound Identity may not send")
	}
	if Permits(policy, reader.Identity{Name: "test-agent", UID: formerUID}, recipient()) {
		t.Error("a predecessor incarnation of the bound Identity may send")
	}
	if Permits(policy, reader.ServiceAccount{Namespace: testNamespace, Name: "test-agent"}, recipient()) {
		t.Error("a ServiceAccount named like the bound Identity may send")
	}
}
