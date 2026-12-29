package controller

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// viewChange is what happens to the Identity view the Environment's Identity is read through. A same-name successor
// replaces the Identity in PolicyService too, since a registration names only an Identity PolicyService holds.
type viewChange struct {
	name  string
	apply func(*testing.T, *Reconciler, *controllableView)
}

var viewChanges = []viewChange{
	{"Identity live", func(*testing.T, *Reconciler, *controllableView) {}},
	{"Identity deleted", func(_ *testing.T, _ *Reconciler, v *controllableView) { v.removeIdentity(defaultTestIdentity) }},
	{"same-name successor", func(t *testing.T, r *Reconciler, v *controllableView) {
		successor := policyOf(t, r).ReplaceIdentityAndWait(t, defaultIdentityOf(t, r))
		v.setIdentity(successor.Name, successor.UID)
	}},
	{"view stale", func(_ *testing.T, _ *Reconciler, v *controllableView) { v.setStale(true) }},
}

// newViewReconciler is an Environment acting as defaultTestIdentity, read through a hand-driven view that holds it.
func newViewReconciler(t *testing.T, running bool) (*Reconciler, client.Client, *controllableView) {
	t.Helper()
	r, c := newReconciler(t, running, podSetupConfigMap("test-image:v1"))
	view := newControllableView(t)
	view.setIdentity(defaultTestIdentity, defaultIdentityOf(t, r).UID)
	r.Identities = view.Cache
	return r, c, view
}

// suspend takes a running Environment with a Pod to Stopped with no Pod.
func suspend(t *testing.T, r *Reconciler, c client.Client) {
	t.Helper()
	setRunning(t, r, false)
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("the Environment kept its Pod after it was suspended")
	}
	if getPVC(t, c) == nil {
		t.Fatal("suspending deleted the state PVC")
	}
}

// A running workload is never replaced, stopped or stripped of its credential for the view being stale
// or the exact Identity being gone, including when its name is reused.
func TestARunningWorkloadUnderEachChangeOfItsIdentityView(t *testing.T) {
	t.Parallel()
	for _, change := range viewChanges {
		t.Run(change.name, func(t *testing.T) {
			r, c, view := newViewReconciler(t, true)
			reconcileOnce(t, r)
			pod := getPod(t, c)
			if pod == nil {
				t.Fatalf("no Pod: %s", runningReason(t, r))
			}
			reasonBefore := runningReason(t, r)

			change.apply(t, r, view)
			for range 6 {
				reconcileOnce(t, r)
			}

			current := getPod(t, c)
			if current == nil || current.UID != pod.UID || !current.DeletionTimestamp.IsZero() {
				t.Fatalf("Pod = %v, want the running incarnation %s kept", current, pod.UID)
			}
			if !registered(t, r, environmentKey) {
				t.Fatal("the running incarnation's WorkloadCredential was revoked")
			}
			if subject := recordSubject(t, r); string(subject.UID) != defaultIdentityOf(t, r).UID {
				t.Errorf("WorkloadCredential subject = %+v, want the incarnation's own", subject)
			}
			if reason := runningReason(t, r); reason != reasonBefore {
				t.Errorf("Running reason = %s, want %s unchanged: an Identity the running workload no longer needs gates no lifecycle", reason, reasonBefore)
			}
		})
	}
}

// An Environment that starts needs a live Identity: with a stale view it is refused with its own reason,
// creating nothing, and it starts when the view answers.
func TestAStartUnderEachChangeOfTheIdentityView(t *testing.T) {
	t.Parallel()
	for _, history := range []string{"never started", "suspended"} {
		for _, change := range viewChanges {
			t.Run(history+"/"+change.name, func(t *testing.T) {
				r, c, view := newViewReconciler(t, true)
				if history == "suspended" {
					reconcileOnce(t, r)
					suspend(t, r, c)
				}
				change.apply(t, r, view)
				setRunning(t, r, true)
				for range 3 {
					reconcileOnce(t, r)
				}

				pod := getPod(t, c)
				switch change.name {
				case "Identity live":
					want := view.identities[defaultTestIdentity]
					if pod == nil {
						t.Fatalf("no Pod: %s", runningReason(t, r))
					}
					if subject := recordSubject(t, r); string(subject.UID) != want {
						t.Errorf("WorkloadCredential subject = %+v, want UID %s", subject, want)
					}
				case "Identity deleted", "same-name successor", "view stale":
					want := "IdentityMissing"
					if change.name == "view stale" {
						want = "IdentityUnknown"
					}
					if pod != nil {
						t.Fatalf("Pod %s started without a live Identity", pod.Name)
					}
					if reason := runningReason(t, r); reason != want {
						t.Errorf("Running reason = %s, want %s", reason, want)
					}
					if registered(t, r, environmentKey) {
						t.Error("a WorkloadCredential was requested for a start that is refused")
					}
					if stage := getEnvironment(t, r).Status.StopStage; stage != observedstate.StopStageStopped {
						t.Errorf("stopStage = %q, want Stopped: nothing runs", stage)
					}
					if change.name == "same-name successor" {
						setIdentity(t, r, defaultTestIdentity)
					} else {
						view.setStale(false)
						view.setIdentity(defaultTestIdentity, defaultIdentityOf(t, r).UID)
					}
					reconcileOnce(t, r)
					if getPod(t, c) == nil {
						t.Fatalf("no Pod once the Identity is live: %s", runningReason(t, r))
					}
				}
			})
		}
	}
}

// The whole point of a stale view gating only starts: suspending proceeds through the outage, then the
// start that follows waits for the view, then recovers.
func TestAStaleViewStillSuspendsARunningEnvironmentAndOnlyRefusesTheNextStart(t *testing.T) {
	t.Parallel()
	r, c, view := newViewReconciler(t, true)
	reconcileOnce(t, r)
	view.setStale(true)

	suspend(t, r, c)
	reconcileOnce(t, r)
	if reason := runningReason(t, r); reason != "Stopped" {
		t.Errorf("Running reason = %s after suspending under a stale view, want Stopped", reason)
	}

	setRunning(t, r, true)
	reconcileOnce(t, r)
	if getPod(t, c) != nil || runningReason(t, r) != "IdentityUnknown" {
		t.Fatalf("Pod = %v, reason %s; want the start refused as IdentityUnknown", getPod(t, c), runningReason(t, r))
	}

	before := view.Snapshot().Version
	view.setStale(false)
	if view.Snapshot().Version <= before {
		t.Fatal("the view did not bump its version when it became current")
	}
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatalf("no Pod after the view recovered: %s", runningReason(t, r))
	}
}

func TestAStaleViewStillSuspendsAnIdleEnvironment(t *testing.T) {
	t.Parallel()
	r, c, now := idleRuntime(t, durationPtr(idleSuspendAfter))
	view := newControllableView(t)
	view.setIdentity(defaultTestIdentity, defaultIdentityOf(t, r).UID)
	r.Identities = view.Cache
	view.setStale(true)
	quiescer := r.Quiescer.(*fakeQuiescer)
	quiescer.result = QuiesceResult{Quiescing: true}

	reconcileOnce(t, r)
	*now = now.Add(idleSuspendAfter + time.Second)
	publishIdleSince(t, r, &runtimeIdleSince)
	reconcileOnce(t, r)
	if quiescer.calls != 1 {
		t.Fatalf("quiesce calls = %d, want the idle Environment suspended through a stale view", quiescer.calls)
	}
	if suspended := getEnvironment(t, r); suspended.Status.SuspendedBy == nil || *suspended.Status.SuspendedBy != observedstate.SuspendedByIdle {
		t.Fatalf("suspendedBy = %v, want Idle", suspended.Status.SuspendedBy)
	}
	if getPod(t, c) == nil {
		t.Fatal("the Pod went before the Environment Runtime sealed")
	}
}

func TestAStaleViewStillDeletesARunningEnvironment(t *testing.T) {
	t.Parallel()
	r, c, view := newViewReconciler(t, true)
	reconcileOnce(t, r)
	connect(t, r, string(getPod(t, c).UID))
	view.setStale(true)

	deleteEnvironment(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatal("deletion removed the Pod before the Sessions were sealed")
	}
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	reconcileOnce(t, r)
	if _, err := r.Rows.Get(context.Background(), environmentKey); !errors.Is(err, recordstore.ErrNotFound) {
		t.Fatalf("Environment still present after its finalizer's work under a stale view: %v", err)
	}
}
