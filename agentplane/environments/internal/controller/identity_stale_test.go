package sandboxcontroller

import (
	"context"
	"testing"
	"time"

	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// viewIdentityUID is the UID the hand-driven view holds for defaultTestIdentity; it is not PolicyService's.
const (
	viewIdentityUID      = "00000000-0000-4000-8000-00000000000a"
	successorIdentityUID = "00000000-0000-4000-8000-00000000000c"
)

// viewChange is what happens to the Identity view the Sandbox's Identity is read through.
type viewChange struct {
	name  string
	apply func(*controllableView)
}

var viewChanges = []viewChange{
	{"Identity live", func(*controllableView) {}},
	{"Identity deleted", func(v *controllableView) { v.removeIdentity(defaultTestIdentity) }},
	{"same-name successor", func(v *controllableView) { v.setIdentity(defaultTestIdentity, successorIdentityUID) }},
	{"view stale", func(v *controllableView) { v.setStale(true) }},
}

// newViewReconciler is a Sandbox acting as defaultTestIdentity, read through a view that holds it.
func newViewReconciler(t *testing.T, running bool) (*Reconciler, client.Client, *controllableView) {
	t.Helper()
	r, c := newReconciler(t, running, testTemplate("test-image:v1"))
	view := newControllableView(t)
	view.setIdentity(defaultTestIdentity, viewIdentityUID)
	r.Identities = view.Cache
	return r, c, view
}

func recordExists(t *testing.T, c client.Client) bool {
	t.Helper()
	err := c.Get(context.Background(), sandboxKey, &workloadapi.WorkloadCredential{})
	if err != nil && !apierrors.IsNotFound(err) {
		t.Fatal(err)
	}
	return err == nil
}

// suspend takes a running Sandbox with a Pod to Stopped with no Pod.
func suspend(t *testing.T, r *Reconciler, c client.Client) {
	t.Helper()
	setRunning(t, c, false)
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("the Sandbox kept its Pod after it was suspended")
	}
	if getPVC(t, c) == nil {
		t.Fatal("suspending deleted the state PVC")
	}
}

// A running workload is never replaced, stopped or stripped of its credential for the view being stale
// or the Identity being gone; only a successor of the same name replaces it.
func TestARunningWorkloadUnderEachChangeOfItsIdentityView(t *testing.T) {
	for _, change := range viewChanges {
		t.Run(change.name, func(t *testing.T) {
			r, c, view := newViewReconciler(t, true)
			reconcileOnce(t, r)
			pod := getPod(t, c)
			if pod == nil {
				t.Fatalf("no Pod: %s", runningReason(t, c))
			}
			reasonBefore := runningReason(t, c)

			change.apply(view)
			for range 6 {
				reconcileOnce(t, r)
			}

			current := getPod(t, c)
			if change.name == "same-name successor" {
				if current == nil || current.UID == pod.UID {
					t.Fatalf("Pod = %v, want the incarnation acting as the earlier Identity replaced", current)
				}
				if subject := recordSubject(t, c); subject.Identity == nil || subject.Identity.UID != successorIdentityUID {
					t.Errorf("WorkloadCredential subject = %+v, want the successor", subject)
				}
				return
			}
			if current == nil || current.UID != pod.UID || !current.DeletionTimestamp.IsZero() {
				t.Fatalf("Pod = %v, want the running incarnation %s kept", current, pod.UID)
			}
			if !recordExists(t, c) {
				t.Fatal("the running incarnation's WorkloadCredential was revoked")
			}
			if subject := recordSubject(t, c); subject.Identity == nil || subject.Identity.UID != viewIdentityUID {
				t.Errorf("WorkloadCredential subject = %+v, want the incarnation's own", subject)
			}
			if reason := runningReason(t, c); reason != reasonBefore {
				t.Errorf("Running reason = %s, want %s unchanged: an Identity the running workload no longer needs gates no lifecycle", reason, reasonBefore)
			}
		})
	}
}

// A Sandbox that starts needs a live Identity: with a stale view it is refused with its own reason,
// creating nothing, and it starts when the view answers.
func TestAStartUnderEachChangeOfTheIdentityView(t *testing.T) {
	for _, history := range []string{"never started", "suspended"} {
		for _, change := range viewChanges {
			t.Run(history+"/"+change.name, func(t *testing.T) {
				r, c, view := newViewReconciler(t, true)
				if history == "suspended" {
					reconcileOnce(t, r)
					suspend(t, r, c)
				}
				change.apply(view)
				setRunning(t, c, true)
				// A successor takes a further pass: the old subject's unbound record is revoked first.
				for range 3 {
					reconcileOnce(t, r)
				}

				pod := getPod(t, c)
				switch change.name {
				case "Identity live", "same-name successor":
					want := viewIdentityUID
					if change.name == "same-name successor" {
						want = successorIdentityUID
					}
					if pod == nil {
						t.Fatalf("no Pod: %s", runningReason(t, c))
					}
					if subject := recordSubject(t, c); subject.Identity == nil || string(subject.Identity.UID) != want {
						t.Errorf("WorkloadCredential subject = %+v, want UID %s", subject, want)
					}
				case "Identity deleted", "view stale":
					want := "IdentityMissing"
					if change.name == "view stale" {
						want = "IdentityUnknown"
					}
					if pod != nil {
						t.Fatalf("Pod %s started without a live Identity", pod.Name)
					}
					if reason := runningReason(t, c); reason != want {
						t.Errorf("Running reason = %s, want %s", reason, want)
					}
					if recordExists(t, c) {
						t.Error("a WorkloadCredential was requested for a start that is refused")
					}
					if stage := getSandbox(t, c).Status.StopStage; stage != sandboxapi.StopStageStopped {
						t.Errorf("stopStage = %q, want Stopped: nothing runs", stage)
					}
					view.setStale(false)
					view.setIdentity(defaultTestIdentity, viewIdentityUID)
					reconcileOnce(t, r)
					if getPod(t, c) == nil {
						t.Fatalf("no Pod once the Identity is live: %s", runningReason(t, c))
					}
				}
			})
		}
	}
}

// The whole point of a stale view gating only starts: suspending proceeds through the outage, then the
// start that follows waits for the view, then recovers.
func TestAStaleViewStillSuspendsARunningSandboxAndOnlyRefusesTheNextStart(t *testing.T) {
	r, c, view := newViewReconciler(t, true)
	reconcileOnce(t, r)
	view.setStale(true)

	suspend(t, r, c)
	reconcileOnce(t, r)
	if reason := runningReason(t, c); reason != "Stopped" {
		t.Errorf("Running reason = %s after suspending under a stale view, want Stopped", reason)
	}

	setRunning(t, c, true)
	reconcileOnce(t, r)
	if getPod(t, c) != nil || runningReason(t, c) != "IdentityUnknown" {
		t.Fatalf("Pod = %v, reason %s; want the start refused as IdentityUnknown", getPod(t, c), runningReason(t, c))
	}

	before := view.Snapshot().Version
	view.setStale(false)
	if view.Snapshot().Version <= before {
		t.Fatal("the view did not bump its version when it became current")
	}
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatalf("no Pod after the view recovered: %s", runningReason(t, c))
	}
}

func TestAStaleViewStillSuspendsAnIdleSandbox(t *testing.T) {
	r, c, now := idleRuntime(t, durationPtr(idleSuspendAfter))
	view := newControllableView(t)
	view.setIdentity(defaultTestIdentity, viewIdentityUID)
	r.Identities = view.Cache
	view.setStale(true)
	quiescer := r.Quiescer.(*fakeQuiescer)
	quiescer.result = QuiesceResult{Quiescing: true}

	reconcileOnce(t, r)
	*now = now.Add(idleSuspendAfter + time.Second)
	publishIdleSince(t, r, &runtimeIdleSince)
	reconcileOnce(t, r)
	if quiescer.calls != 1 {
		t.Fatalf("quiesce calls = %d, want the idle Sandbox suspended through a stale view", quiescer.calls)
	}
	if suspended := getSandbox(t, c); suspended.Status.SuspendedBy == nil || *suspended.Status.SuspendedBy != sandboxapi.SuspendedByIdle {
		t.Fatalf("suspendedBy = %v, want Idle", suspended.Status.SuspendedBy)
	}
	if getPod(t, c) == nil {
		t.Fatal("the Pod went before the Environment Runtime sealed")
	}
}

func TestAStaleViewStillDeletesARunningSandbox(t *testing.T) {
	r, c, view := newViewReconciler(t, true)
	reconcileOnce(t, r)
	connect(t, r, string(getPod(t, c).UID))
	view.setStale(true)

	deleteSandbox(t, c)
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatal("deletion removed the Pod before the Sessions were sealed")
	}
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	reconcileOnce(t, r)
	var sandbox sandboxapi.Sandbox
	if err := c.Get(context.Background(), sandboxKey, &sandbox); !apierrors.IsNotFound(err) {
		t.Fatalf("Sandbox still present after its finalizer's work under a stale view: %v", err)
	}
}
