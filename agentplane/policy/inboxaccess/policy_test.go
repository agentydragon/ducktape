package inboxaccess

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/reader"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	testNamespace = "test-namespace"
	currentUID    = "00000000-0000-4000-8000-000000000001"
	formerUID     = "00000000-0000-4000-8000-000000000002"
)

var (
	sender = policyapi.ServiceAccountRef{Namespace: testNamespace, Name: "test-sender"}
	other  = policyapi.ServiceAccountRef{Namespace: testNamespace, Name: "test-other"}
)

// recipient is the current incarnation of the test recipient, holding the inbox tags.
func recipient(tags ...string) Recipient {
	return Recipient{Name: "test-recipient", UID: currentUID, InboxTags: tags}
}

func sendRule(targets policyapi.SandboxTargets) policyapi.Rule {
	return policyapi.Rule{Type: ruleType, Operations: []string{sendMessage}, Targets: &targets}
}

// policyOf is an index holding one set of the rules, bound to sender.
func policyOf(rules ...policyapi.Rule) *reader.Index[Rule] {
	policy := NewRules()
	policy.PutPolicySet(&policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "test-set", UID: "set-uid"},
		Spec:       policyapi.PolicySetSpec{Rules: rules},
	})
	policy.PutBinding(&policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "test-binding"},
		Spec:       policyapi.PolicyBindingSpec{Subject: policyapi.Subject{Namespace: sender.Namespace, Name: sender.Name}, PolicySetRefs: []policyapi.SetReference{{Name: "test-set", UID: "set-uid"}}},
	})
	return policy
}

func TestASendIsPermittedOnlyToTheSandboxesARuleTargets(t *testing.T) {
	named := func(target policyapi.SandboxTarget) policyapi.SandboxTargets {
		return policyapi.SandboxTargets{Sandboxes: []policyapi.SandboxTarget{target}}
	}
	cases := []struct {
		name    string
		targets policyapi.SandboxTargets
		sandbox Recipient
		want    bool
	}{
		{"UID only", named(policyapi.SandboxTarget{UID: currentUID}), recipient(), true},
		{"replaced UID", named(policyapi.SandboxTarget{UID: formerUID}), recipient(), false},
		{"empty selector", named(policyapi.SandboxTarget{}), recipient(), false},
		{"named without a UID", named(policyapi.SandboxTarget{Name: "test-recipient"}), recipient(), true},
		{"named with its UID", named(policyapi.SandboxTarget{Name: "test-recipient", UID: currentUID}), recipient(), true},
		{"named with another incarnation's UID", named(policyapi.SandboxTarget{Name: "test-recipient", UID: formerUID}), recipient(), false},
		{"another Sandbox named", named(policyapi.SandboxTarget{Name: "test-elsewhere"}), recipient(), false},
		{"every Sandbox", policyapi.SandboxTargets{AllSandboxes: true}, recipient(), true},
		{"a tag it holds", policyapi.SandboxTargets{InboxTags: []string{"test-other-group", "test-group"}}, recipient("test-group"), true},
		{"a tag it does not hold", policyapi.SandboxTargets{InboxTags: []string{"test-other-group"}}, recipient("test-group"), false},
		{"a tag, to an untagged Sandbox", policyapi.SandboxTargets{InboxTags: []string{"test-group"}}, recipient(), false},
		{
			"a tag it no longer holds beside its name",
			policyapi.SandboxTargets{InboxTags: []string{"test-group"}, Sandboxes: []policyapi.SandboxTarget{{Name: "test-recipient"}}},
			recipient(), true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Permits(policyOf(sendRule(c.targets)), reader.ServiceAccount(sender), c.sandbox); got != c.want {
				t.Errorf("PermitsSend = %v, want %v", got, c.want)
			}
		})
	}
}

func TestOnlyTheBoundAccountMaySend(t *testing.T) {
	policy := policyOf(sendRule(policyapi.SandboxTargets{AllSandboxes: true}))
	if Permits(policy, reader.ServiceAccount(other), recipient()) {
		t.Error("an account no binding names may send")
	}
	policy.DeleteBinding("test-binding")
	if Permits(policy, reader.ServiceAccount(sender), recipient()) {
		t.Error("the account may still send once its binding is gone")
	}
}

func TestOtherReadersRulesGrantNoSend(t *testing.T) {
	policy := policyOf(policyapi.Rule{Type: "egress", Hosts: []string{"inbox-access-test.invalid"}})
	if Permits(policy, reader.ServiceAccount(sender), recipient()) {
		t.Error("an egress rule allows a send")
	}
}

func TestARuleThisServiceCannotEnforceIsRefused(t *testing.T) {
	for name, rule := range map[string]policyapi.Rule{
		"no operation":      {Type: ruleType, Targets: &policyapi.SandboxTargets{AllSandboxes: true}},
		"unknown operation": {Type: ruleType, Operations: []string{"read_transcript"}, Targets: &policyapi.SandboxTargets{AllSandboxes: true}},
		"no targets":        {Type: ruleType, Operations: []string{sendMessage}},
		"empty targets":     {Type: ruleType, Operations: []string{sendMessage}, Targets: &policyapi.SandboxTargets{}},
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
	policy.PutPolicySet(&policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "test-set", UID: "set-uid"},
		Spec:       policyapi.PolicySetSpec{Rules: []policyapi.Rule{sendRule(policyapi.SandboxTargets{AllSandboxes: true})}},
	})
	policy.PutBinding(&policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "test-binding"},
		Spec:       policyapi.PolicyBindingSpec{Subject: policyapi.Subject{Identity: &policyapi.IdentityRef{Name: "test-agent", UID: currentUID}}, PolicySetRefs: []policyapi.SetReference{{Name: "test-set", UID: "set-uid"}}},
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
