package reader

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestRelistRemovesNamesThatVanishedWhileTheWatchWasDown(t *testing.T) {
	f := newFixture(t)
	f.Create(f.policySet("test-stays", testRule()))
	vanishes := f.policySet("test-vanishes", testRule())
	f.Create(vanishes)
	f.start()
	names := []string{"test-stays", "test-vanishes", "test-arrives"}
	f.eventually("the first list", func() bool {
		got := f.index.Resolve(names)
		return got.Rules() == 2 && slices.Equal(got.Missing, []string{"test-arrives"})
	})

	// A disconnected stream must reconcile objects missing from the replacement snapshot.
	release := f.faults.holdSets()
	f.faults.severSets()
	f.Delete(vanishes)
	f.Create(f.policySet("test-arrives", testRule()))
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

func TestTheConditionFollowsTheSetsABindingNames(t *testing.T) {
	f := newFixture(t)
	f.Create(f.policySet("test-early", testRule(), testRule()))
	f.Create(f.policyBinding("test-grant", "test-early", "test-late"))
	// Another reader's condition, which this one must leave alone.
	grant := f.binding("test-grant")
	grant.Status.Conditions = []metav1.Condition{{
		Type: "KubernetesReady", Status: metav1.ConditionTrue, Reason: "Applied", Message: "test-message", LastTransitionTime: metav1.Now(),
	}}
	if err := apiClient.Status().Update(context.Background(), grant); err != nil {
		t.Fatal(err)
	}
	f.start()

	missing := f.eventuallyCondition("test-grant", func(*metav1.Condition) bool { return true })
	if missing.Status != metav1.ConditionFalse || missing.Reason != policyapi.PolicySetUnavailable ||
		!strings.Contains(missing.Message, "test-late") || strings.Contains(missing.Message, "test-early") {
		t.Errorf("a binding naming a set that does not exist: %+v", missing)
	}
	written := f.binding("test-grant")
	if other := meta.FindStatusCondition(written.Status.Conditions, "KubernetesReady"); other == nil || other.Message != "test-message" {
		t.Errorf("another reader's condition did not survive: %+v", written.Status.Conditions)
	}

	late := f.policySet("test-late", testRule())
	f.Create(late)
	ready := f.eventuallyCondition("test-grant", func(c *metav1.Condition) bool { return c.Status == metav1.ConditionTrue })
	if ready.Reason != testCondition.Reason || ready.ObservedGeneration != written.Generation {
		t.Errorf("a binding whose sets all exist: %+v", ready)
	}

	// Another rule changes what is enforced, not whether it is: the message follows, the transition does not.
	late.Spec.Rules = append(late.Spec.Rules, testRule())
	f.Update(late)
	recounted := f.eventuallyCondition("test-grant", func(c *metav1.Condition) bool { return c.Message != ready.Message })
	if recounted.Status != metav1.ConditionTrue || !recounted.LastTransitionTime.Equal(&ready.LastTransitionTime) {
		t.Errorf("a set that changed without changing readiness: %+v", recounted)
	}

	f.Delete(late)
	f.eventuallyCondition("test-grant", func(c *metav1.Condition) bool { return c.Status == metav1.ConditionFalse })
}

func TestTheConditionIsNotWrittenBeforeEveryKindHasListed(t *testing.T) {
	f := newFixture(t)
	f.Create(f.policySet("test-set", testRule()))
	f.Create(f.policyBinding("test-grant", "test-set"))
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	watcher, err := client.NewWithWatch(apiConfig, client.Options{Scheme: apiScheme})
	if err != nil {
		t.Fatal(err)
	}
	events, err := watcher.Watch(ctx, &policyapi.PolicyBindingList{}, client.InNamespace(f.namespace))
	if err != nil {
		t.Fatal(err)
	}
	defer events.Stop()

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
	f.eventuallyCondition("test-grant", func(*metav1.Condition) bool { return true })

	for event := range events.ResultChan() {
		if binding, ok := event.Object.(*policyapi.PolicyBinding); ok {
			if first := meta.FindStatusCondition(binding.Status.Conditions, testCondition.Type); first != nil {
				if first.Status != metav1.ConditionTrue {
					t.Errorf("the first condition written was %+v", first)
				}
				return
			}
		}
	}
	t.Error("no condition was written")
}

func TestTheConditionIsNotRewrittenWhenUnchanged(t *testing.T) {
	f := newFixture(t)
	f.Create(f.policySet("test-set", testRule()))
	f.Create(f.policyBinding("test-first", "test-set"))
	f.start()
	f.eventuallyCondition("test-first", func(c *metav1.Condition) bool { return c.Status == metav1.ConditionTrue })
	f.eventually("the reader to see its own write", func() bool {
		f.index.mu.RLock()
		defer f.index.mu.RUnlock()
		binding := f.index.bindings["test-first"]
		return meta.FindStatusCondition(binding.Status.Conditions, testCondition.Type) != nil
	})
	written := f.faults.reportCount("test-first")

	// The queue is in order, so the second binding is judged after the first is judged again.
	set := &policyapi.PolicySet{}
	f.Get(f.namespace, "test-set", set)
	set.Spec.Rules[0].Hosts[0] = "changed-reader-test.invalid"
	f.Update(set)
	f.eventually("the set change to apply", func() bool {
		got := f.index.Resolve([]string{"test-set"})
		return got.Rules() == 1 && slices.Equal(got.Sets[0].Rules[0].Rule, []string{"changed-reader-test.invalid"})
	})
	f.Create(f.policyBinding("test-second", "test-set"))
	f.eventuallyCondition("test-second", func(c *metav1.Condition) bool { return c.Status == metav1.ConditionTrue })

	if got := f.faults.reportCount("test-first"); got != written {
		t.Errorf("a binding already carrying its condition was written %d more times", got-written)
	}
}

func TestAnIdentityBindingAnswersOnlyALookupOfItsLiveIdentity(t *testing.T) {
	f := newFixture(t)
	f.Create(f.policySet("test-set", testRule()))
	agent := f.identity("test-agent")
	f.Create(agent)
	f.Create(f.policyBinding("test-account-grant", "test-set"))
	identityGrant := f.policyBinding("test-identity-grant", "test-set")
	identityGrant.Spec.Subject = policyapi.Subject{Identity: &policyapi.IdentityRef{Name: agent.Name}}
	f.Create(identityGrant)
	f.start()
	live := Identity{Name: agent.Name, UID: agent.UID}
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
	if got := f.index.Bindings(live); len(got) != 1 || got[0].Binding.Name != "test-identity-grant" || got[0].Rules() != 1 {
		t.Errorf("Bindings of the Identity = %+v", got)
	}
	if got := f.index.Grants(Identity{Name: agent.Name}); len(got) != 0 {
		t.Errorf("a lookup naming no UID found %v", grantedBindings(got))
	}

	// PolicyService refuses to delete an Identity a PolicyBinding it does not own names; Flux pruning or kubectl would not.
	f.policy.DeleteOutOfBandAndWait(t, auth.Identity{Name: agent.Name, UID: string(agent.UID)})
	f.eventually("the deleted Identity to grant nothing", func() bool { return len(f.index.Grants(live)) == 0 })

	// A same-named Identity is another incarnation: what the deleted one's UID could do, it still
	// cannot, while the new one's UID holds the binding that names the name.
	recreated := f.policy.CreateIdentityAndWait(t, agent.Name)
	f.eventually("the recreated Identity to grant", func() bool {
		return slices.Equal(grantedBindings(f.index.Grants(Identity{Name: recreated.Name, UID: types.UID(recreated.UID)})), []string{"test-identity-grant"})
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
