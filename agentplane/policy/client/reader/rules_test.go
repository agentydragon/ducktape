package reader

import (
	"slices"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"google.golang.org/protobuf/proto"
)

func TestRelistRemovesNamesThatVanishedWhileTheWatchWasDown(t *testing.T) {
	f := newFixture(t)
	f.create(f.policySet("test-stays", testRule()))
	vanishes := f.policySet("test-vanishes", testRule())
	f.create(vanishes)
	f.start()
	names := []string{"test-stays", "test-vanishes", "test-arrives"}
	f.eventually("the first list", func() bool {
		got := f.index.Resolve(names)
		return got.Rules() == 2 && slices.Equal(got.Missing, []string{"test-arrives"})
	})

	// A disconnected stream must reconcile objects missing from the replacement snapshot.
	release := f.faults.holdSets()
	f.faults.severSets()
	f.policy.DeleteDatabasePolicySet(t, f.policy.DatabasePolicySet(t, vanishes.GetIdentity().GetName()))
	f.create(f.policySet("test-arrives", testRule()))
	release()

	f.eventually("the relist to be applied", func() bool {
		got := f.index.Resolve(names)
		return got.Rules() == 2 && slices.Equal(got.Missing, []string{"test-vanishes"})
	})
}

func TestAKindWhoseRequestsFailIsUnavailableUntilItsWatchResumes(t *testing.T) {
	f := newFixture(t)
	f.start()
	f.eventually("the first sync", f.health.Available)

	// Other PolicyService streams stay active while PolicySets is unavailable.
	restore := f.faults.failSets()
	f.faults.severSets()
	var status watchhealth.Status
	f.eventually("the view to turn unavailable", func() bool {
		status = f.health.Status()
		return !status.Available
	})
	if _, failing := status.Failing[PolicySets]; !status.Synced || !failing {
		t.Errorf("unavailable because of something else than the failing kind: %+v", status)
	}
	if _, failing := status.Failing[PolicyBindings]; failing {
		t.Errorf("policybindings failed although its requests kept succeeding: %+v", status)
	}

	restore()
	f.eventually("the view to recover once its requests succeed again", f.health.Available)
}

func TestTheConditionFollowsTheSetsABindingPins(t *testing.T) {
	f := newFixture(t)
	f.create(f.policySet("test-early", testRule(), testRule()))
	agent := f.policy.CreateIdentityAndWait(t, "test-agent")
	f.create(f.policySet("test-late", testRule()))
	old := f.policy.DatabasePolicySet(t, "test-late")
	early := f.policy.DatabasePolicySet(t, "test-early")
	grant := f.policyBinding("test-grant", "test-early", "test-late")
	grant.Spec.Subject = &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Name: agent.Name}}}
	f.create(grant)
	f.policy.DeleteDatabasePolicySet(t, old)
	// Another reader's condition, which this one must leave alone.
	f.policy.ReportBindingCondition(t, "test-grant", &resourcepb.Condition{
		Type: "EnvironmentReady", Status: "True", Reason: "Applied", Message: "another service report",
	})
	f.start()

	missing := f.eventuallyCondition("test-grant", func(c *resourcepb.Condition) bool { return c.Status == conditionFalse })
	if missing.Status != conditionFalse || missing.Reason != resolution.PolicySetUnavailable ||
		!strings.Contains(missing.Message, string(old.GetIdentity().GetUid())) || strings.Contains(missing.Message, string(early.GetIdentity().GetUid())) {
		t.Errorf("a binding pinned to a deleted set: %+v", missing)
	}
	written := f.binding("test-grant")

	late := f.policySet("test-late", testRule())
	f.create(late)
	// A set that appears after admission needs an explicit rebind.
	late = f.policy.DatabasePolicySet(t, late.GetIdentity().GetName())
	manager := f.policy.Manager()
	got, err := manager.GetPolicyBinding(t.Context(), &policypb.GetPolicyBindingRequest{Name: written.GetIdentity().GetName()})
	if err != nil {
		t.Fatal(err)
	}
	spec := got.GetBinding().GetSpec()
	for _, ref := range spec.PolicySetRefs {
		if ref.Uid == string(old.GetIdentity().GetUid()) {
			ref.Uid = string(late.GetIdentity().GetUid())
		}
	}
	if _, err := manager.UpdatePolicyBinding(t.Context(), &policypb.UpdatePolicyBindingRequest{
		RecordUid: string(written.GetIdentity().GetUid()), Spec: spec,
	}); err != nil {
		t.Fatal(err)
	}
	written = f.binding("test-grant")
	ready := f.eventuallyCondition("test-grant", func(c *resourcepb.Condition) bool { return c.Status == conditionTrue })
	if ready.Reason != testCondition.Reason || ready.ObservedGeneration != written.Generation {
		t.Errorf("a binding whose sets all exist: %+v", ready)
	}

	// Another rule changes what is enforced, not whether it is: the message follows, the transition does not.
	late = f.policy.DatabasePolicySet(t, late.GetIdentity().GetName())
	late.Spec.Grants = append(late.Spec.Grants, proto.CloneOf(late.Spec.Grants[0]))
	f.policy.UpdateDatabasePolicySet(t, late)
	recounted := f.eventuallyCondition("test-grant", func(c *resourcepb.Condition) bool { return c.Message != ready.Message })
	if recounted.Status != conditionTrue || !proto.Equal(recounted.GetLastTransitionTime(), ready.GetLastTransitionTime()) {
		t.Errorf("a set that changed without changing readiness: %+v", recounted)
	}

	f.policy.DeleteDatabasePolicySet(t, late)
	f.eventuallyCondition("test-grant", func(c *resourcepb.Condition) bool { return c.Status == conditionFalse })
}

func TestTheConditionIsNotWrittenBeforeEveryKindHasListed(t *testing.T) {
	f := newFixture(t)
	f.create(f.policySet("test-set", testRule()))
	f.create(f.policyBinding("test-grant", "test-set"))

	// With the sets unread, a binding naming one would be judged to name a set that does not exist.
	release := f.faults.holdSets()
	f.start()
	f.eventually("the binding to be read", func() bool {
		f.index.mu.RLock()
		defer f.index.mu.RUnlock()
		_, exists := f.index.bindings["test-grant"]
		return exists
	})
	release()
	f.eventuallyCondition("test-grant", func(*resourcepb.Condition) bool { return true })

	uid := f.binding("test-grant").GetIdentity().GetUid()
	f.faults.mu.Lock()
	defer f.faults.mu.Unlock()
	if reports := f.faults.reports[uid]; len(reports) == 0 || reports[0] != conditionTrue {
		t.Errorf("condition reports = %v; want the first report to be True", reports)
	}
}

func TestTheConditionIsNotRewrittenWhenUnchanged(t *testing.T) {
	f := newFixture(t)
	f.create(f.policySet("test-set", testRule()))
	f.create(f.policyBinding("test-first", "test-set"))
	f.start()
	f.eventuallyCondition("test-first", func(c *resourcepb.Condition) bool { return c.Status == conditionTrue })
	f.eventually("the reader to see its own write", func() bool {
		f.index.mu.RLock()
		defer f.index.mu.RUnlock()
		binding := f.index.bindings["test-first"]
		return testConditionOf(binding) != nil
	})
	uid := f.binding("test-first").GetIdentity().GetUid()
	written := f.faults.reportCount(uid)

	// The queue is in order, so the second binding is judged after the first is judged again.
	set := f.policy.DatabasePolicySet(t, "test-set")
	set.Spec.Grants[0].GetHttp().Hosts[0] = "changed-reader-test.invalid"
	f.policy.UpdateDatabasePolicySet(t, set)
	f.eventually("the set change to apply", func() bool {
		got := f.index.Resolve([]string{"test-set"})
		return got.Rules() == 1 && slices.Equal(got.Sets[0].Rules[0].Rule, []string{"changed-reader-test.invalid"})
	})
	f.create(f.policyBinding("test-second", "test-set"))
	f.eventuallyCondition("test-second", func(c *resourcepb.Condition) bool { return c.Status == conditionTrue })

	if got := f.faults.reportCount(uid); got != written {
		t.Errorf("a binding already carrying its condition was written %d more times", got-written)
	}
}

func TestAnIdentityBindingAnswersOnlyALookupOfItsLiveIdentity(t *testing.T) {
	f := newFixture(t)
	f.create(f.policySet("test-set", testRule()))
	agent := f.policy.CreateIdentityAndWait(t, "test-agent")
	f.create(f.policyBinding("test-account-grant", "test-set"))
	identityGrant := f.policyBinding("test-identity-grant", "test-set")
	identityGrant.Spec.Subject = &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Name: agent.Name}}}
	f.create(identityGrant)
	f.start()
	live := Identity{UID: agent.UID}
	f.eventually("the identity binding to grant", func() bool {
		return slices.Equal(grantedBindings(f.index.Grants(live)), []string{"test-identity-grant"})
	})

	// Neither kind of lookup finds the other kind's binding.
	if got := grantedBindings(f.index.Grants(subject)); !slices.Equal(got, []string{"test-account-grant"}) {
		t.Errorf("a ServiceAccount lookup found %v", got)
	}
	// A ServiceAccount whose name is the Identity's is still not the Identity.
	if got := f.index.Bindings(ServiceAccount{Namespace: f.namespace, Name: agent.Name}); len(got) != 0 {
		t.Errorf("a ServiceAccount lookup by the Identity's name found %+v", got)
	}
	if got := f.index.Bindings(live); len(got) != 1 || got[0].Binding.GetIdentity().GetName() != "test-identity-grant" || got[0].Rules() != 1 {
		t.Errorf("Bindings of the Identity = %+v", got)
	}
	if got := f.index.Grants(Identity{}); len(got) != 0 {
		t.Errorf("a lookup naming no UID found %v", grantedBindings(got))
	}

	// Remove the standing binding before deleting its subject. Recreate both for the successor.
	f.policy.DeleteDatabasePolicyBinding(t, identityGrant.GetIdentity().GetName())
	f.policy.DeleteIdentityAndWait(t, agent)
	f.eventually("the deleted Identity to grant nothing", func() bool { return len(f.index.Grants(live)) == 0 })

	recreated := f.policy.CreateIdentityAndWait(t, agent.Name)
	f.create(identityGrant)
	f.eventually("the recreated Identity to grant", func() bool {
		return slices.Equal(grantedBindings(f.index.Grants(Identity{UID: recreated.UID})), []string{"test-identity-grant"})
	})
	if got := f.index.Grants(live); len(got) != 0 {
		t.Errorf("the deleted incarnation inherited %v from the recreated one", grantedBindings(got))
	}
}

// grantedBindings is the names of the bindings among grants.
func grantedBindings(grants []Grant[[]string]) []string {
	var names []string
	for _, grant := range grants {
		names = append(names, grant.Binding)
	}
	return names
}
