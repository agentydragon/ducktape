package reader

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	kubernetespb "github.com/agentydragon/ducktape/agentplane/proto/kubernetes"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestResolveSeparatesMissingRefusedAndGranting(t *testing.T) {
	index := NewIndex(testRuleType, parseHosts)
	index.PutPolicySet(testSet("test-web", 2))
	index.PutPolicySet(&policypb.PolicySet{
		Identity:   &policypb.PolicyResourceIdentity{Uid: "uid-test-broken", Name: "test-broken"},
		Generation: 7,
		Spec:       &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{}}}}},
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

func TestUnknownConstraintWithdrawsPreviousBinding(t *testing.T) {
	index := NewIndex(testRuleType, parseHosts)
	index.PutPolicySet(testSet("test-own", 1))
	binding := &policypb.PolicyBinding{Identity: &policypb.PolicyResourceIdentity{Name: "test-binding"}, Spec: &resourcepb.PolicyBindingSpec{Subject: bindingSubject, PolicySetRefs: testRefs("test-own")}}
	index.PutBinding(binding)
	if len(index.Grants(subject)) != 1 {
		t.Fatal("valid binding did not grant")
	}
	binding.Spec.PolicySetRefs[0].ProtoReflect().SetUnknown([]byte{0x78, 1})
	index.PutBinding(binding)
	if len(index.Grants(subject)) != 0 {
		t.Fatal("binding with unknown pin constraint still grants")
	}
}

func TestGrantsAreTheCallersBindingsWithRulesOfTheType(t *testing.T) {
	index := NewIndex(testRuleType, parseHosts)
	index.PutPolicySet(testSet("test-own", 1))
	// Another reader's rule sits beside this reader's, and keeps its position in the numbering.
	index.PutPolicySet(&policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Uid: "uid-test-mixed", Name: "test-mixed"},
		Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{
			{Permission: &resourcepb.Grant_ReadStoragePoolInventory{ReadStoragePoolInventory: &resourcepb.ReadStoragePoolInventory{}}}, testRule(),
		}},
	})
	index.PutPolicySet(&policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Uid: "uid-test-other-reader", Name: "test-other-reader"},
		Spec:     &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_ReadStoragePoolInventory{ReadStoragePoolInventory: &resourcepb.ReadStoragePoolInventory{}}}}},
	})
	other := &resourcepb.Subject{Namespace: subject.Namespace, Name: "test-other-workload"}
	// An Identity subject never answers a ServiceAccount lookup.
	identity := &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: "test-uid"}}}
	for name, binding := range map[string]*resourcepb.PolicyBindingSpec{
		"test-b":           {Subject: bindingSubject, PolicySetRefs: testRefs("test-mixed", "test-missing", "test-own")},
		"test-a":           {Subject: bindingSubject, PolicySetRefs: testRefs("test-own")},
		"test-other-sets":  {Subject: bindingSubject, PolicySetRefs: testRefs("test-other-reader")},
		"test-other-agent": {Subject: other, PolicySetRefs: testRefs("test-own")},
		"test-identity":    {Subject: identity, PolicySetRefs: testRefs("test-own")},
	} {
		index.PutBinding(&policypb.PolicyBinding{Identity: &policypb.PolicyResourceIdentity{Name: name}, Spec: binding})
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
	index.PutPolicySet(&policypb.PolicySet{
		Identity:   &policypb.PolicyResourceIdentity{Uid: "uid-test-other-reader", Name: "test-other-reader"},
		Generation: 3,
		Spec:       &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_ReadStoragePoolInventory{ReadStoragePoolInventory: &resourcepb.ReadStoragePoolInventory{}}}}},
	})
	index.PutPolicySet(&policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Uid: "uid-test-broken", Name: "test-broken"},
		Spec:     &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{}}}}},
	})
	other := &resourcepb.Subject{Namespace: subject.Namespace, Name: "test-other-workload"}
	// An Identity subject never answers a ServiceAccount lookup.
	identity := &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: "test-uid"}}}
	for name, binding := range map[string]*resourcepb.PolicyBindingSpec{
		"test-b":           {Subject: bindingSubject, PolicySetRefs: testRefs("test-broken", "test-own", "test-missing")},
		"test-a":           {Subject: bindingSubject, PolicySetRefs: testRefs("test-other-reader")},
		"test-other-agent": {Subject: other, PolicySetRefs: testRefs("test-own")},
		"test-identity":    {Subject: identity, PolicySetRefs: testRefs("test-own")},
	} {
		index.PutBinding(&policypb.PolicyBinding{Identity: &policypb.PolicyResourceIdentity{Name: name}, Spec: binding})
	}

	got := index.Bindings(subject)
	if len(got) != 2 || got[0].Binding.GetIdentity().GetName() != "test-a" || got[1].Binding.GetIdentity().GetName() != "test-b" {
		t.Fatalf("Bindings = %+v", got)
	}
	if got := index.Bindings(ServiceAccount{}); len(got) != 0 {
		t.Errorf("Bindings of the zero ServiceAccount = %+v, want none", got)
	}
	// A set of another reader's rules still stands, with what it grants this one: nothing.
	if sets := got[0].Sets; len(sets) != 1 || sets[0].Name != "test-other-reader" || sets[0].Generation != 3 || len(sets[0].Rules) != 0 {
		t.Errorf("a binding of another reader's set: %+v", got[0])
	}
	if b := got[1]; len(b.Sets) != 1 || b.Sets[0].Name != "test-own" || !slices.Equal(b.Missing, []string{"uid-test-missing"}) ||
		len(b.Refused) != 1 || b.Refused[0].Set != "test-broken" {
		t.Errorf("a binding of a set that parses, one that is missing and one that is refused: %+v", b)
	}
	// What a reader gets is its own copy.
	got[1].Binding.Spec.PolicySetRefs[0].Uid = "test-changed"
	if again := index.Bindings(subject); again[1].Binding.Spec.PolicySetRefs[0].Uid != "uid-test-broken" {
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
	expiresAt := timestamppb.New(now.Add(time.Hour))
	index.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-expiring"},
		Spec:     &resourcepb.PolicyBindingSpec{Subject: bindingSubject, PolicySetRefs: testRefs("test-own"), ExpiresAt: expiresAt},
	})
	if got := index.Grants(subject); len(got) != 1 || len(index.Bindings(subject)) != 1 {
		t.Fatalf("before expiry: Grants = %+v", got)
	}
	now = expiresAt.AsTime().Add(time.Second)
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
	expiresAt := timestamppb.New(time.Now().Add(100 * time.Millisecond))
	index.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-expiring"},
		Spec:     &resourcepb.PolicyBindingSpec{Subject: bindingSubject, PolicySetRefs: testRefs("test-own"), ExpiresAt: expiresAt},
	})
	changed := index.Changed()
	channeltest.ClosedWithin(t, 10*time.Second, changed, "binding expiry notification")
	if got := index.Grants(subject); len(got) != 0 {
		t.Errorf("Grants after the expiry notification = %+v, want none", got)
	}
}

// An identity binding expires the way a ServiceAccount one does: at its deadline, watchers learn of
// it, and it stops granting with no delete.
func TestAnExpiredIdentityBindingStopsGrantingWithoutADelete(t *testing.T) {
	index := NewIndex(testRuleType, parseHosts)
	index.PutPolicySet(testSet("test-own", 1))
	agent := Identity{UID: "test-uid"}
	index.PutIdentity(agent.UID)
	expiresAt := timestamppb.New(time.Now().Add(time.Second))
	index.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-expiring"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: agent.UID}}},
			PolicySetRefs: testRefs("test-own"), ExpiresAt: expiresAt,
		},
	})
	changed := index.Changed()
	if got := index.Grants(agent); len(got) != 1 {
		t.Fatalf("before expiry: Grants = %+v", got)
	}
	channeltest.ClosedWithin(t, 10*time.Second, changed, "binding expiry notification")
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
	index.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-identity"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: "test-uid"}}}, PolicySetRefs: testRefs("test-own"),
		},
	})
	agent := Identity{UID: "test-uid"}

	changed := index.Changed()
	index.PutIdentity(agent.UID)
	if !closed(changed) || len(index.Grants(agent)) != 1 {
		t.Errorf("after the Identity appeared: signalled %v, grants %+v", closed(changed), index.Grants(agent))
	}
	changed = index.Changed()
	index.DeleteIdentity(agent.UID)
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

func testSet(name string, rules int) *policypb.PolicySet {
	set := &policypb.PolicySet{Identity: &policypb.PolicyResourceIdentity{Name: name, Uid: "uid-" + name}, Spec: &resourcepb.PolicySetSpec{}}
	for range rules {
		set.Spec.Grants = append(set.Spec.Grants, testRule())
	}
	return set
}

func TestRetiredIdentityOwnerReferenceDoesNotGrantByName(t *testing.T) {
	index := NewIndex(testRuleType, parseHosts)
	index.PutPolicySet(testSet("test-own", 1))
	original := Identity{UID: "first-identity"}
	index.PutIdentity(original.UID)
	binding := &policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-launcher"},
		OwnerReferences: []*kubernetespb.OwnerReference{
			{ApiVersion: resolution.IdentityOwnerAPIVersion, Kind: "Identity", Name: "test-agent", Uid: original.UID},
		},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: original.UID}}}, PolicySetRefs: testRefs("test-own"),
		},
	}
	index.PutBinding(binding)
	if len(index.Grants(original)) != 0 {
		t.Fatal("a retired Identity owner reference granted access")
	}
	replacement := Identity{UID: "replacement-identity"}
	index.PutIdentity(replacement.UID)
	if len(index.Grants(replacement)) != 0 || len(index.Bindings(replacement)) != 0 {
		t.Fatal("a same-named successor inherited a grant through a retired Identity owner reference")
	}
}

func TestLabelOwnedBindingDoesNotGrantToASameNamedSuccessor(t *testing.T) {
	index := NewIndex(testRuleType, parseHosts)
	index.PutPolicySet(testSet("test-own", 1))
	original := Identity{UID: "first-identity"}
	index.PutIdentity(original.UID)
	index.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-grant"},
		Labels:   map[string]string{resolution.IdentityUIDLabel: original.UID},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: original.UID}}}, PolicySetRefs: testRefs("test-own"),
		},
	})
	if len(index.Grants(original)) != 1 {
		t.Fatal("original Identity did not receive its grant")
	}
	replacement := Identity{UID: "replacement-identity"}
	index.PutIdentity(replacement.UID)
	if len(index.Grants(replacement)) != 0 || len(index.Bindings(replacement)) != 0 {
		t.Fatal("a retained binding granted after its owning Identity was replaced")
	}
}

func TestAllIdentitiesBinding(t *testing.T) {
	index := NewIndex(testRuleType, parseHosts)
	set := testSet("shared", 1)
	index.PutPolicySet(set)
	binding := &policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "all"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: set.Identity.Uid}},
		},
	}
	index.PutBinding(binding)
	check := func(caller Subject, want int) {
		t.Helper()
		if len(index.Grants(caller)) != want || len(index.Bindings(caller)) != want {
			t.Fatalf("caller %v: grants %v, bindings %v, want %d", caller, index.Grants(caller), index.Bindings(caller), want)
		}
	}
	original := Identity{UID: "old"}
	check(original, 0)
	index.PutIdentity(original.UID)
	check(original, 1)
	check(ServiceAccount{}, 0)
	check(ServiceAccount{Namespace: "ns", Name: "agent"}, 0)
	next := Identity{UID: "replacement"}
	index.DeleteIdentity(original.UID)
	index.PutIdentity(next.UID)
	check(original, 0)
	check(next, 1)
	shared := binding.Spec.Subject
	binding.Spec.Subject = &resourcepb.Subject{Namespace: "ns", Name: "agent", Selector: &resourcepb.Subject_AllIdentities{AllIdentities: false}}
	index.PutBinding(binding)
	check(next, 0)
	check(ServiceAccount{Namespace: "ns", Name: "agent"}, 0)
	binding.Spec.Subject = shared
	binding.Spec.Subject.Name = "mixed"
	index.PutBinding(binding)
	check(next, 0)
	binding.Spec.Subject.Name = ""
	binding.Labels = map[string]string{resolution.IdentityUIDLabel: next.UID}
	index.PutBinding(binding)
	check(next, 0)
	binding.Labels = nil
	binding.Spec.ExpiresAt = timestamppb.New(time.Unix(1, 0))
	index.PutBinding(binding)
	check(next, 0)
	binding.Spec.ExpiresAt = nil
	index.PutBinding(binding)
	check(next, 1)
	index.DeleteBinding("all")
	check(next, 0)
	index.PutBinding(binding)
	set.Identity.Uid = "replacement-set"
	index.PutPolicySet(set)
	if len(index.Grants(next)) != 0 {
		t.Fatal("binding followed a replacement PolicySet")
	}
}

func TestUIDOnlyBindingDoesNotFollowReplacements(t *testing.T) {
	index := NewIndex(testRuleType, parseHosts)
	agent := Identity{UID: "original"}
	index.PutIdentity(agent.UID)
	set := testSet("test-own", 1)
	index.PutPolicySet(set)
	binding := &policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "grant"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: agent.UID}}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: string(set.GetIdentity().GetUid())}},
		},
	}
	index.PutBinding(binding)
	if len(index.Grants(agent)) != 1 {
		t.Fatal("live UID-only binding did not grant")
	}
	replacement := Identity{UID: "replacement"}
	index.DeleteIdentity(agent.UID)
	index.PutIdentity(replacement.UID)
	if len(index.Grants(replacement)) != 0 || len(index.Grants(agent)) != 0 {
		t.Fatal("grant survived subject replacement")
	}
	index.PutIdentity(agent.UID)
	original := string(set.GetIdentity().GetUid())
	set.Identity.Uid = "new-set"
	index.PutPolicySet(set)
	found := index.Bindings(agent)
	if len(index.Grants(agent)) != 0 || len(found) != 1 || len(found[0].Missing) != 1 || found[0].Missing[0] != original {
		t.Fatalf("replacement resolution: %v", found)
	}
}

func TestPolicyServiceWatchBindingOwnerReferenceMustMatchUIDLabel(t *testing.T) {
	original := Identity{UID: "identity-uid"}
	for _, test := range []struct {
		name       string
		ownerName  string
		ownerUID   string
		apiVersion string
		wantGrant  bool
	}{
		{name: "matching synthetic reference", ownerName: "test-agent", ownerUID: original.UID, apiVersion: resolution.IdentityOwnerAPIVersion, wantGrant: true},
		{name: "conflicting Identity UID", ownerName: "test-agent", ownerUID: "previous-identity-uid", apiVersion: resolution.IdentityOwnerAPIVersion},
		{name: "missing Identity UID", ownerName: "test-agent", apiVersion: resolution.IdentityOwnerAPIVersion},
		{name: "owner name is not consulted", ownerName: "other-agent", ownerUID: original.UID, apiVersion: resolution.IdentityOwnerAPIVersion, wantGrant: true},
		{name: "malformed Identity API version", ownerName: "test-agent", ownerUID: original.UID, apiVersion: "v1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			watchBinding := &policypb.PolicyBinding{
				Identity: &policypb.PolicyResourceIdentity{Namespace: "policies", Name: "test-launcher", Uid: "binding-uid"},
				Labels:   map[string]string{resolution.IdentityUIDLabel: original.UID},
				OwnerReferences: []*kubernetespb.OwnerReference{{
					ApiVersion: test.apiVersion, Kind: "Identity", Name: test.ownerName, Uid: test.ownerUID,
				}},
				Spec: &resourcepb.PolicyBindingSpec{
					Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: original.UID}}},
					PolicySetRefs: []*resourcepb.SetReference{{Uid: "uid-test-own"}},
				},
			}
			// This is the PolicyBinding wire shape emitted by the PolicyService watch, which the live
			// reader puts as it arrives.
			index := NewIndex(testRuleType, parseHosts)
			index.PutPolicySet(testSet("test-own", 1))
			index.PutIdentity(original.UID)
			index.PutBinding(watchBinding)
			if got := len(index.Grants(original)) == 1; got != test.wantGrant {
				t.Fatalf("grant from watch binding = %v, want %v", got, test.wantGrant)
			}
			if test.wantGrant {
				replacement := Identity{UID: "replacement-identity-uid"}
				index.PutIdentity(replacement.UID)
				if len(index.Grants(replacement)) != 0 {
					t.Fatal("same-named successor inherited the watch binding")
				}
			}
		})
	}
}

func TestBindingPinsSubjectAndEachSetIndependently(t *testing.T) {
	index := NewIndex(testRuleType, parseHosts)
	caller := Identity{UID: "first"}
	index.PutIdentity(caller.UID)
	set := testSet("web", 1)
	set.Identity.Uid = "old"
	index.PutPolicySet(set)
	sibling := testSet("sibling", 1)
	sibling.Identity.Uid = "kept"
	index.PutPolicySet(sibling)
	index.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "grant"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: caller.UID}}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: "old"}, {Uid: "kept"}, {Name: "late"}},
		},
	})
	if grants := index.Grants(caller); len(grants) != 1 || len(grants[0].Sets) != 2 {
		t.Fatalf("initial grants: %+v", grants)
	}
	set.Identity.Uid = "replacement"
	index.PutPolicySet(set)
	late := testSet("late", 1)
	late.Identity.Uid = "new"
	index.PutPolicySet(late)
	if grants := index.Grants(caller); len(grants) != 1 || len(grants[0].Sets) != 1 || grants[0].Sets[0].Name != "sibling" {
		t.Fatalf("after replacement: %+v", grants)
	}
	if bindings := index.Bindings(caller); len(bindings) != 1 || !slices.Equal(bindings[0].Missing, []string{"old", "late"}) {
		t.Fatalf("diagnostics: %+v", bindings)
	}
	index.PutIdentity("second")
	if len(index.Grants(Identity{UID: "second"})) != 0 {
		t.Fatal("replacement inherited a grant")
	}
}

func testRefs(names ...string) []*resourcepb.SetReference {
	refs := make([]*resourcepb.SetReference, len(names))
	for i, name := range names {
		refs[i] = &resourcepb.SetReference{Uid: "uid-" + name}
	}
	return refs
}

func TestMissingPinsNeverGrant(t *testing.T) {
	caller := Identity{UID: "current"}
	index := NewIndex(testRuleType, parseHosts)
	index.PutIdentity(caller.UID)
	index.PutPolicySet(testSet("web", 1))
	for _, tc := range []struct {
		subject string
		refs    []*resourcepb.SetReference
	}{
		{"", testRefs("web")},
		{caller.UID, []*resourcepb.SetReference{{Name: "web", Uid: "uid-web"}}},
		{caller.UID, nil},
		{caller.UID, []*resourcepb.SetReference{}},
		{caller.UID, []*resourcepb.SetReference{{Name: "web"}}},
		{caller.UID, []*resourcepb.SetReference{{Uid: resolution.UnresolvedCredentialUID}}},
		{caller.UID, []*resourcepb.SetReference{{Uid: "stale"}}},
	} {
		index.PutBinding(&policypb.PolicyBinding{
			Identity: &policypb.PolicyResourceIdentity{Name: "binding"},
			Labels:   map[string]string{resolution.IdentityUIDLabel: caller.UID},
			Spec: &resourcepb.PolicyBindingSpec{
				Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: tc.subject}}},
				PolicySetRefs: tc.refs,
			},
		})
		if grants := index.Grants(caller); len(grants) != 0 {
			t.Errorf("subject %q references %v granted %+v", tc.subject, tc.refs, grants)
		}
	}
}

func TestEnvironmentGrantRejectsUnsupportedWatchUpdate(t *testing.T) {
	index := NewIndex(testRuleType, parseHosts)
	index.PutPolicySet(testSet("test-own", 1))
	subject := Identity{UID: "subject-uid"}
	index.PutIdentity(subject.UID)
	binding := &policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-grant"},
		Labels:   map[string]string{resolution.IdentityUIDLabel: subject.UID},
		Spec:     &resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: subject.UID}}}, PolicySetRefs: testRefs("test-own")},
	}
	owner := &policypb.PolicyEnvironmentOwner{Uid: "11111111-2222-4333-8444-555555555555"}
	for _, mixed := range []bool{false, true} {
		binding.EnvironmentOwner, binding.OwnerReferences = owner, nil
		index.PutBinding(binding)
		if len(index.Grants(subject)) != 1 {
			t.Fatal("typed Environment grant missing")
		}
		binding.OwnerReferences = []*kubernetespb.OwnerReference{{Kind: "Sandbox", Name: "target", Uid: owner.Uid}}
		if !mixed {
			binding.EnvironmentOwner = nil
		}
		index.PutBinding(binding)
		if len(index.Grants(subject)) != 0 {
			t.Fatalf("retired ownership left the previous grant active (mixed=%t)", mixed)
		}
	}
}
