package reader

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	kubernetespb "github.com/agentydragon/ducktape/agentplane/proto/kubernetes"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestResolveSeparatesMissingRefusedAndGranting(t *testing.T) {
	index := NewIndex(testRuleType, parseHosts)
	index.PutPolicySet(testSet("test-web", 2))
	index.PutPolicySet(&policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{UID: "uid-test-broken", Name: "test-broken", Generation: 7},
		Spec:       policyapi.PolicySetSpec{Rules: []policyapi.Rule{{Type: testRuleType}}},
	})
	got := index.Resolve([]string{"test-web", "test-late", "test-broken"})
	if got.Rules() != 2 || !slices.Equal(got.Missing, []string{"test-late"}) || len(got.Refused) != 1 ||
		got.Refused[0].Set != "test-broken" || got.Refused[0].Generation != 7 {
		t.Errorf("Resolve = %+v", got)
	}

	index.PutPolicySet(testSet("test-broken", 1))
	index.PutPolicySet(testSet("test-late", 1))
	if got := index.Resolve([]string{"test-web", "test-late", "test-broken"}); got.Rules() != 4 || got.Missing != nil || got.Refused != nil {
		t.Errorf("Resolve after the sets were fixed or added = %+v", got)
	}
	index.DeletePolicySet("test-late")
	if got := index.Resolve([]string{"test-late"}); !slices.Equal(got.Missing, []string{"test-late"}) {
		t.Errorf("Resolve after delete = %+v", got)
	}
}

func TestGrantsAreTheCallersBindingsWithRulesOfTheType(t *testing.T) {
	index := NewIndex(testRuleType, parseHosts)
	index.PutPolicySet(testSet("test-own", 1))
	// Another reader's rule sits beside this reader's, and keeps its position in the numbering.
	index.PutPolicySet(&policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{UID: "uid-test-mixed", Name: "test-mixed"},
		Spec: policyapi.PolicySetSpec{Rules: []policyapi.Rule{
			{Type: "kubernetes_cluster_role_binding", ClusterRole: "test-role"}, testRule(),
		}},
	})
	index.PutPolicySet(&policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{UID: "uid-test-other-reader", Name: "test-other-reader"},
		Spec:       policyapi.PolicySetSpec{Rules: []policyapi.Rule{{Type: "kubernetes_cluster_role_binding", ClusterRole: "test-role"}}},
	})
	other := policyapi.Subject{Namespace: subject.Namespace, Name: "test-other-workload"}
	// An Identity subject never answers a ServiceAccount lookup.
	identity := policyapi.Subject{Identity: &policyapi.IdentityRef{Name: "test-agent", UID: "test-uid"}}
	for name, binding := range map[string]policyapi.PolicyBindingSpec{
		"test-b":           {Subject: bindingSubject, PolicySetRefs: testRefs("test-mixed", "test-missing", "test-own")},
		"test-a":           {Subject: bindingSubject, PolicySetRefs: testRefs("test-own")},
		"test-other-sets":  {Subject: bindingSubject, PolicySetRefs: testRefs("test-other-reader")},
		"test-other-agent": {Subject: other, PolicySetRefs: testRefs("test-own")},
		"test-identity":    {Subject: identity, PolicySetRefs: testRefs("test-own")},
	} {
		index.PutBinding(&policyapi.PolicyBinding{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: binding})
	}

	var got []string
	for _, grant := range index.Grants(subject) {
		for _, set := range grant.Sets {
			for _, rule := range set.Rules {
				got = append(got, fmt.Sprintf("%s/%s/%d", grant.Binding, set.Name, rule.Number))
			}
		}
	}
	if want := []string{"test-a/test-own/0", "test-b/test-mixed/1", "test-b/test-own/0"}; !slices.Equal(got, want) {
		t.Errorf("Grants = %v, want %v", got, want)
	}
}

func TestBindingsAreEveryBindingNamingTheSubjectWithEachSetsStanding(t *testing.T) {
	index := NewIndex(testRuleType, parseHosts)
	index.PutPolicySet(testSet("test-own", 1))
	index.PutPolicySet(&policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{UID: "uid-test-other-reader", Name: "test-other-reader", Generation: 3},
		Spec:       policyapi.PolicySetSpec{Rules: []policyapi.Rule{{Type: "kubernetes_cluster_role_binding", ClusterRole: "test-role"}}},
	})
	index.PutPolicySet(&policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{UID: "uid-test-broken", Name: "test-broken"},
		Spec:       policyapi.PolicySetSpec{Rules: []policyapi.Rule{{Type: testRuleType}}},
	})
	other := policyapi.Subject{Namespace: subject.Namespace, Name: "test-other-workload"}
	// An Identity subject never answers a ServiceAccount lookup.
	identity := policyapi.Subject{Identity: &policyapi.IdentityRef{Name: "test-agent", UID: "test-uid"}}
	for name, binding := range map[string]policyapi.PolicyBindingSpec{
		"test-b":           {Subject: bindingSubject, PolicySetRefs: testRefs("test-broken", "test-own", "test-missing")},
		"test-a":           {Subject: bindingSubject, PolicySetRefs: testRefs("test-other-reader")},
		"test-other-agent": {Subject: other, PolicySetRefs: testRefs("test-own")},
		"test-identity":    {Subject: identity, PolicySetRefs: testRefs("test-own")},
	} {
		index.PutBinding(&policyapi.PolicyBinding{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: binding})
	}

	got := index.Bindings(subject)
	if len(got) != 2 || got[0].Binding.Name != "test-a" || got[1].Binding.Name != "test-b" {
		t.Fatalf("Bindings = %+v", got)
	}
	if got := index.Bindings(ServiceAccount{}); len(got) != 0 {
		t.Errorf("Bindings of the zero ServiceAccount = %+v, want none", got)
	}
	// A set of another reader's rules still stands, with what it grants this one: nothing.
	if sets := got[0].Sets; len(sets) != 1 || sets[0].Name != "test-other-reader" || sets[0].Generation != 3 || len(sets[0].Rules) != 0 {
		t.Errorf("a binding of another reader's set: %+v", got[0])
	}
	if b := got[1]; len(b.Sets) != 1 || b.Sets[0].Name != "test-own" || !slices.Equal(b.Missing, []string{"test-missing"}) ||
		len(b.Refused) != 1 || b.Refused[0].Set != "test-broken" {
		t.Errorf("a binding of a set that parses, one that is missing and one that is refused: %+v", b)
	}
	// What a reader gets is its own copy.
	got[1].Binding.Spec.PolicySetRefs[0].Name = "test-changed"
	if again := index.Bindings(subject); again[1].Binding.Spec.PolicySetRefs[0].Name != "test-broken" {
		t.Errorf("changing a returned binding changed the index: %+v", again[1].Binding)
	}
}

// A binding past its expiresAt stops granting under a live index, though nothing deletes it: the
// controller may be down.
func TestExpiredBindingStopsGrantingWithoutADelete(t *testing.T) {
	index := NewIndex(testRuleType, parseHosts)
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	index.now = func() time.Time { return now }
	index.PutPolicySet(testSet("test-own", 1))
	expiresAt := metav1.NewTime(now.Add(time.Hour))
	index.PutBinding(&policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "test-expiring"},
		Spec:       policyapi.PolicyBindingSpec{Subject: bindingSubject, PolicySetRefs: testRefs("test-own"), ExpiresAt: &expiresAt},
	})
	if got := index.Grants(subject); len(got) != 1 || len(index.Bindings(subject)) != 1 {
		t.Fatalf("before expiry: Grants = %+v", got)
	}
	now = expiresAt.Add(time.Second)
	if got := index.Grants(subject); len(got) != 0 {
		t.Errorf("after expiry: Grants = %+v, want none", got)
	}
	if got := index.Bindings(subject); len(got) != 0 {
		t.Errorf("after expiry: Bindings = %+v, want none", got)
	}
}

// Watchers of the index learn of an expiry at its deadline, with no event from the API server.
func TestExpiryNotifiesWatchers(t *testing.T) {
	index := NewIndex(testRuleType, parseHosts)
	index.PutPolicySet(testSet("test-own", 1))
	expiresAt := metav1.NewTime(time.Now().Add(100 * time.Millisecond))
	index.PutBinding(&policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "test-expiring"},
		Spec:       policyapi.PolicyBindingSpec{Subject: bindingSubject, PolicySetRefs: testRefs("test-own"), ExpiresAt: &expiresAt},
	})
	changed := index.Changed()
	select {
	case <-changed:
	case <-time.After(10 * time.Second):
		t.Fatal("no change at the binding's expiresAt")
	}
	if got := index.Grants(subject); len(got) != 0 {
		t.Errorf("Grants after the expiry notification = %+v, want none", got)
	}
}

// An identity binding expires the way a ServiceAccount one does: at its deadline, watchers learn of
// it, and it stops granting with no delete.
func TestAnExpiredIdentityBindingStopsGrantingWithoutADelete(t *testing.T) {
	index := NewIndex(testRuleType, parseHosts)
	index.PutPolicySet(testSet("test-own", 1))
	agent := Identity{Name: "test-agent", UID: "test-uid"}
	index.PutIdentity(auth.Identity(agent))
	expiresAt := metav1.NewTime(time.Now().Add(time.Second))
	index.PutBinding(&policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "test-expiring"},
		Spec: policyapi.PolicyBindingSpec{
			Subject:       policyapi.Subject{Identity: &policyapi.IdentityRef{Name: agent.Name, UID: agent.UID}},
			PolicySetRefs: testRefs("test-own"), ExpiresAt: &expiresAt,
		},
	})
	changed := index.Changed()
	if got := index.Grants(agent); len(got) != 1 {
		t.Fatalf("before expiry: Grants = %+v", got)
	}
	select {
	case <-changed:
	case <-time.After(10 * time.Second):
		t.Fatal("no change at the binding's expiresAt")
	}
	if got := index.Grants(agent); len(got) != 0 {
		t.Errorf("after expiry: Grants = %+v, want none", got)
	}
	if got := index.Bindings(agent); len(got) != 0 {
		t.Errorf("after expiry: Bindings = %+v, want none", got)
	}
}

func TestAnIdentityChangeSignalsReaders(t *testing.T) {
	index := NewIndex(testRuleType, parseHosts)
	index.PutPolicySet(testSet("test-own", 1))
	index.PutBinding(&policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "test-identity"},
		Spec: policyapi.PolicyBindingSpec{
			Subject: policyapi.Subject{Identity: &policyapi.IdentityRef{Name: "test-agent", UID: "test-uid"}}, PolicySetRefs: testRefs("test-own"),
		},
	})
	agent := Identity{Name: "test-agent", UID: "test-uid"}

	changed := index.Changed()
	index.PutIdentity(auth.Identity(agent))
	if !closed(changed) || len(index.Grants(agent)) != 1 {
		t.Errorf("after the Identity appeared: signalled %v, grants %+v", closed(changed), index.Grants(agent))
	}
	changed = index.Changed()
	index.DeleteIdentity(agent.Name)
	if !closed(changed) || len(index.Grants(agent)) != 0 {
		t.Errorf("after the Identity was deleted: signalled %v, grants %+v", closed(changed), index.Grants(agent))
	}
}

func closed(changed <-chan struct{}) bool {
	select {
	case <-changed:
		return true
	default:
		return false
	}
}

func testSet(name string, rules int) *policyapi.PolicySet {
	set := &policyapi.PolicySet{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID("uid-" + name)}}
	for range rules {
		set.Spec.Rules = append(set.Spec.Rules, testRule())
	}
	return set
}

func TestRetiredIdentityOwnerReferenceDoesNotGrantByName(t *testing.T) {
	index := NewIndex(testRuleType, parseHosts)
	index.PutPolicySet(testSet("test-own", 1))
	original := Identity{Name: "test-agent", UID: "first-identity"}
	index.PutIdentity(auth.Identity(original))
	binding := &policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "test-launcher", OwnerReferences: []metav1.OwnerReference{
			{APIVersion: policyapi.SchemeGroupVersion.String(), Kind: "Sandbox", Name: "target", UID: "target-uid"},
			{APIVersion: policyapi.SchemeGroupVersion.String(), Kind: "Identity", Name: original.Name, UID: types.UID(original.UID)},
		}},
		Spec: policyapi.PolicyBindingSpec{
			Subject: policyapi.Subject{Identity: &policyapi.IdentityRef{Name: original.Name, UID: original.UID}}, PolicySetRefs: testRefs("test-own"),
		},
	}
	index.PutBinding(binding)
	if len(index.Grants(original)) != 0 {
		t.Fatal("a retired Identity owner reference granted access")
	}
	replacement := Identity{Name: original.Name, UID: "replacement-identity"}
	index.PutIdentity(auth.Identity(replacement))
	if len(index.Grants(replacement)) != 0 || len(index.Bindings(replacement)) != 0 {
		t.Fatal("a same-named successor inherited a grant through a retired Identity owner reference")
	}
}

func TestLabelOwnedBindingDoesNotGrantToASameNamedSuccessor(t *testing.T) {
	index := NewIndex(testRuleType, parseHosts)
	index.PutPolicySet(testSet("test-own", 1))
	original := Identity{Name: "test-agent", UID: "first-identity"}
	index.PutIdentity(auth.Identity(original))
	index.PutBinding(&policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "test-grant", Labels: map[string]string{policyapi.IdentityUIDLabel: original.UID}},
		Spec: policyapi.PolicyBindingSpec{
			Subject: policyapi.Subject{Identity: &policyapi.IdentityRef{Name: original.Name, UID: original.UID}}, PolicySetRefs: testRefs("test-own"),
		},
	})
	if len(index.Grants(original)) != 1 {
		t.Fatal("original Identity did not receive its grant")
	}
	replacement := Identity{Name: original.Name, UID: "replacement-identity"}
	index.PutIdentity(auth.Identity(replacement))
	if len(index.Grants(replacement)) != 0 || len(index.Bindings(replacement)) != 0 {
		t.Fatal("a retained binding granted after its owning Identity was replaced")
	}
}

func TestUIDOnlyBindingDoesNotFollowReplacements(t *testing.T) {
	index := NewIndex(testRuleType, parseHosts)
	agent := Identity{Name: "agent", UID: "original"}
	index.PutIdentity(auth.Identity(agent))
	set := testSet("test-own", 1)
	index.PutPolicySet(set)
	binding := &policyapi.PolicyBinding{ObjectMeta: metav1.ObjectMeta{Name: "grant"}, Spec: policyapi.PolicyBindingSpec{
		Subject:       policyapi.Subject{Identity: &policyapi.IdentityRef{UID: agent.UID}},
		PolicySetRefs: []policyapi.SetReference{{UID: string(set.UID)}},
	}}
	index.PutBinding(binding)
	if len(index.Grants(agent)) != 1 {
		t.Fatal("live UID-only binding did not grant")
	}
	replacement := Identity{Name: agent.Name, UID: "replacement"}
	index.PutIdentity(auth.Identity(replacement))
	if len(index.Grants(replacement)) != 0 || len(index.Grants(agent)) != 0 {
		t.Fatal("grant survived subject replacement")
	}
	index.PutIdentity(auth.Identity(agent))
	original := string(set.UID)
	set.UID = "new-set"
	index.PutPolicySet(set)
	found := index.Bindings(agent)
	if len(index.Grants(agent)) != 0 || len(found) != 1 || len(found[0].Missing) != 1 || found[0].Missing[0] != original {
		t.Fatalf("replacement resolution: %v", found)
	}
}

func TestPolicyServiceWatchBindingOwnerReferenceMustMatchUIDLabel(t *testing.T) {
	original := Identity{Name: "test-agent", UID: "identity-uid"}
	for _, test := range []struct {
		name       string
		ownerName  string
		ownerUID   string
		apiVersion string
		wantGrant  bool
	}{
		{name: "matching synthetic reference", ownerName: original.Name, ownerUID: original.UID, apiVersion: policyapi.SchemeGroupVersion.String(), wantGrant: true},
		{name: "conflicting Identity UID", ownerName: original.Name, ownerUID: "previous-identity-uid", apiVersion: policyapi.SchemeGroupVersion.String()},
		{name: "missing Identity UID", ownerName: original.Name, apiVersion: policyapi.SchemeGroupVersion.String()},
		{name: "wrong Identity name", ownerName: "other-agent", ownerUID: original.UID, apiVersion: policyapi.SchemeGroupVersion.String()},
		{name: "malformed Identity API version", ownerName: original.Name, ownerUID: original.UID, apiVersion: "v1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			watchBinding := &policypb.PolicyBinding{
				Identity: &policypb.PolicyResourceIdentity{Namespace: "policies", Name: "test-launcher", Uid: "binding-uid"},
				Labels:   map[string]string{policyapi.IdentityUIDLabel: original.UID},
				OwnerReferences: []*kubernetespb.OwnerReference{{
					ApiVersion: test.apiVersion, Kind: "Identity", Name: test.ownerName, Uid: test.ownerUID,
				}},
				Spec: &resourcepb.PolicyBindingSpec{
					Subject:       &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Name: original.Name, Uid: original.UID}},
					PolicySetRefs: []*resourcepb.SetReference{{Name: "test-own", Uid: "uid-test-own"}},
				},
			}
			// This is the PolicyBinding wire shape emitted by the PolicyService watch. Feed it through
			// the same conversion the live reader uses before asking the index for authorization.
			fed, err := policyBinding(watchBinding)
			if err != nil {
				t.Fatal(err)
			}

			index := NewIndex(testRuleType, parseHosts)
			index.PutPolicySet(testSet("test-own", 1))
			index.PutIdentity(auth.Identity(original))
			index.PutBinding(fed.value)
			if got := len(index.Grants(original)) == 1; got != test.wantGrant {
				t.Fatalf("grant from watch binding = %v, want %v", got, test.wantGrant)
			}
			if test.wantGrant {
				replacement := Identity{Name: original.Name, UID: "replacement-identity-uid"}
				index.PutIdentity(auth.Identity(replacement))
				if len(index.Grants(replacement)) != 0 {
					t.Fatal("same-named successor inherited the watch binding")
				}
			}
		})
	}
}

func TestBindingPinsSubjectAndEachSetIndependently(t *testing.T) {
	index := NewIndex(testRuleType, parseHosts)
	caller := Identity{Name: "agent", UID: "first"}
	index.PutIdentity(auth.Identity(caller))
	set := testSet("web", 1)
	set.UID = "old"
	index.PutPolicySet(set)
	sibling := testSet("sibling", 1)
	sibling.UID = "kept"
	index.PutPolicySet(sibling)
	index.PutBinding(&policyapi.PolicyBinding{ObjectMeta: metav1.ObjectMeta{Name: "grant"}, Spec: policyapi.PolicyBindingSpec{
		Subject:       policyapi.Subject{Identity: &policyapi.IdentityRef{Name: caller.Name, UID: caller.UID}},
		PolicySetRefs: []policyapi.SetReference{{Name: "web", UID: "old"}, {Name: "sibling", UID: "kept"}, {Name: "late"}},
	}})
	if grants := index.Grants(caller); len(grants) != 1 || len(grants[0].Sets) != 2 {
		t.Fatalf("initial grants: %+v", grants)
	}
	set.UID = "replacement"
	index.PutPolicySet(set)
	late := testSet("late", 1)
	late.UID = "new"
	index.PutPolicySet(late)
	if grants := index.Grants(caller); len(grants) != 1 || len(grants[0].Sets) != 1 || grants[0].Sets[0].Name != "sibling" {
		t.Fatalf("after replacement: %+v", grants)
	}
	if bindings := index.Bindings(caller); len(bindings) != 1 || !slices.Equal(bindings[0].Missing, []string{"web", "late"}) {
		t.Fatalf("diagnostics: %+v", bindings)
	}
	index.PutIdentity(auth.Identity{Name: caller.Name, UID: "second"})
	if len(index.Grants(Identity{Name: caller.Name, UID: "second"})) != 0 {
		t.Fatal("replacement inherited a grant")
	}
}

func testRefs(names ...string) []policyapi.SetReference {
	refs := make([]policyapi.SetReference, len(names))
	for i, name := range names {
		refs[i] = policyapi.SetReference{Name: name, UID: "uid-" + name}
	}
	return refs
}

func TestMissingPinsNeverGrant(t *testing.T) {
	caller := Identity{Name: "agent", UID: "current"}
	index := NewIndex(testRuleType, parseHosts)
	index.PutIdentity(auth.Identity(caller))
	index.PutPolicySet(testSet("web", 1))
	for _, tc := range []struct {
		subject string
		refs    []policyapi.SetReference
	}{
		{"", testRefs("web")},
		{caller.UID, nil},
		{caller.UID, []policyapi.SetReference{}},
		{caller.UID, []policyapi.SetReference{{Name: "web"}}},
		{caller.UID, []policyapi.SetReference{{Name: "web", UID: policyapi.UnresolvedCredentialUID}}},
		{caller.UID, []policyapi.SetReference{{Name: "web", UID: "stale"}}},
	} {
		index.PutBinding(&policyapi.PolicyBinding{
			ObjectMeta: metav1.ObjectMeta{Name: "binding", Labels: map[string]string{policyapi.IdentityUIDLabel: caller.UID}},
			Spec: policyapi.PolicyBindingSpec{
				Subject:       policyapi.Subject{Identity: &policyapi.IdentityRef{Name: caller.Name, UID: tc.subject}},
				PolicySetRefs: tc.refs,
			},
		})
		if grants := index.Grants(caller); len(grants) != 0 {
			t.Errorf("subject %q references %v granted %+v", tc.subject, tc.refs, grants)
		}
	}
}
