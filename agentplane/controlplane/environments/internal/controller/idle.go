package sandboxcontroller

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// idleTimers records, per Sandbox, when the controller first observed its Runtime idle, measured
// from the instant the Runtime publishes. Elapsed time uses the controller's clock, so a skewed
// Runtime clock cannot suspend a Sandbox early; a restarted controller starts every timer over.
type idleTimers struct {
	mu        sync.Mutex
	sightings map[types.NamespacedName]idleSighting
}

type idleSighting struct {
	// The Runtime's `idle-since` fact: a different value is a new idle period.
	idleSince  time.Time
	connection string
	firstSeen  time.Time
	// No suspend is attempted before this, after an attempt that did not take.
	notBefore time.Time
}

// observe is the sighting of the idle period that began at idleSince, started at now if it is new.
func (t *idleTimers) observe(key types.NamespacedName, connection string, idleSince, now time.Time) idleSighting {
	t.mu.Lock()
	defer t.mu.Unlock()
	sighting, ok := t.sightings[key]
	if !ok || !sighting.idleSince.Equal(idleSince) || sighting.connection != connection {
		sighting = idleSighting{idleSince: idleSince, firstSeen: now, connection: connection}
		if t.sightings == nil {
			t.sightings = map[types.NamespacedName]idleSighting{}
		}
		t.sightings[key] = sighting
	}
	return sighting
}

func (t *idleTimers) holdUntil(key types.NamespacedName, until time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if sighting, ok := t.sightings[key]; ok {
		sighting.notBefore = until
		t.sightings[key] = sighting
	}
}

func (t *idleTimers) forget(key types.NamespacedName) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.sightings, key)
}

// idleCheck holds the Environment Runtime facts used to decide when to stop a running Sandbox.
type idleCheck struct {
	// The Environment Runtime has entered lameduck, so it refuses every Session, though nothing records why: the
	// controller's suspension write failed, or it restarted before making one. The Sandbox takes the stop
	// path, which seals the incarnation and, as it is to run, replaces it.
	lameduck bool
	// When the idle timer next matters; zero where no event will end the wait.
	recheck time.Duration
	// The next attempt to suspend this idle Sandbox, absent when no attempt is scheduled.
	suspendAt *metav1.Time
}

// suspendIfIdle suspends a Sandbox after its Environment Runtime has been idle for
// `spec.idleSuspendAfter`. It asks the Runtime in a Pod or VM to quiesce only if it has remained
// idle since the timer started. Work that arrives after that check makes the Runtime refuse instead
// of draining a Sandbox with new work. Once the Runtime accepts, suspension is set in memory for
// the following write, using the wake generation read before the call. A concurrent wake makes
// that write fail on the stale resource version; the next reconcile finds the Runtime in lameduck
// and replaces it rather than leaving the wake unanswered.
// Firecracker instead persists an attempt before convergence conditionally fences Runtime admission
// and checkpoints RAM, preserving Sessions through the matching resume.
func (r *Reconciler) suspendIfIdle(ctx context.Context, sandbox *sandboxapi.Sandbox, w workload) (idleCheck, error) {
	key := client.ObjectKeyFromObject(sandbox)
	pod := w.incarnation()
	if pod == nil {
		r.idle.forget(key)
		return idleCheck{}, nil
	}
	snapshot := r.States.Snapshot(sandbox, string(pod.UID))
	if !snapshot.fresh(r.Now()) {
		r.idle.forget(key)
		return idleCheck{}, nil
	}
	if isFirecrackerPod(w.pod) {
		if firecrackerSuspending(sandbox) {
			return idleCheck{}, nil
		}
		// The supervisor must confirm the guest is running before observed idle facts
		// can start a new suspension timer after restore.
		if w.pod.Annotations[FirecrackerRunningAnnotation] != "true" {
			r.idle.forget(key)
			return idleCheck{}, nil
		}
		if r.FirecrackerStatus == nil {
			r.idle.forget(key)
			return idleCheck{}, nil
		}
		state, err := r.FirecrackerStatus.Read(ctx, w.pod)
		if err != nil || state.PodUID != string(w.pod.UID) || state.Phase != "running" {
			r.idle.forget(key)
			return idleCheck{}, nil
		}
	}
	facts := snapshot.Facts
	if facts.Stage != QuiesceNone {
		r.idle.forget(key)
		return idleCheck{lameduck: true}, nil
	}
	if facts.IdleSince == nil {
		r.idle.forget(key)
		return idleCheck{}, nil
	}
	now := r.Now()
	sighting := r.idle.observe(key, fmt.Sprintf("%s/%s/%d", snapshot.PodUID, snapshot.BootID, snapshot.Generation), *facts.IdleSince, now)
	if sandbox.Spec.IdleSuspendAfter == nil {
		return idleCheck{}, nil
	}
	after := sandbox.Spec.IdleSuspendAfter.Duration
	due := idleSuspendDeadline(sighting, after)
	if remaining := due.Sub(now); remaining > 0 {
		deadline := idleSuspendStatusTime(due)
		return idleCheck{recheck: remaining, suspendAt: &deadline}, nil
	}
	if isFirecrackerPod(w.pod) {
		return idleCheck{}, r.beginFirecrackerSuspend(ctx, sandbox, *facts.IdleSince)
	}
	logger := ctrl.LoggerFrom(ctx)
	if attempt := sandbox.Status.QuiesceAttempt; attempt != nil && attempt.RunnerPodUID == string(pod.UID) {
		if remaining := attempt.AttemptedAt.Add(quiesceDeadline).Sub(now); remaining > 0 {
			return idleCheck{recheck: remaining}, nil
		}
	}
	if err := r.recordQuiesce(ctx, sandbox, w, string(pod.UID), snapshot); err != nil {
		return idleCheck{}, err
	}
	result, err := r.sendQuiesce(ctx, sandbox, facts.IdleSince)
	switch {
	case status.Code(err) == codes.Aborted:
		sandbox.Status.QuiesceAttempt = nil
		// The Environment Runtime is busy again, or idle since another instant: its next fact, which enqueues the
		// Sandbox, says which. Otherwise the timer starts over.
		notBefore := now.Add(after)
		r.idle.holdUntil(key, notBefore)
		deadline := idleSuspendStatusTime(notBefore)
		return idleCheck{recheck: after, suspendAt: &deadline}, nil
	case err != nil:
		logger.Error(err, "asking an idle Environment Runtime to quiesce", "sandbox", key.String())
		notBefore := now.Add(quiesceDeadline)
		r.idle.holdUntil(key, notBefore)
		deadline := idleSuspendStatusTime(notBefore)
		return idleCheck{recheck: quiesceDeadline, suspendAt: &deadline}, nil
	}
	logger.Info("suspending an idle Sandbox", "sandbox", key.String(), "idleSince", facts.IdleSince, "idleSuspendAfter", after.String())
	idle, generation := observedstate.SuspendedByIdle, sandbox.Spec.WakeGeneration
	sandbox.Status.SuspendedBy, sandbox.Status.SuspendedAtWakeGeneration = &idle, &generation
	// The accepted request is the quiesce's first attempt, so the stop path does not repeat it at once.
	runtimeUID := string(pod.UID)
	if !result.Quiescing {
		sandbox.Status.QuiesceAttempt = nil
		sandbox.Status.QuiescedIncarnation = &runtimeUID
	}
	return idleCheck{}, nil
}

// idleSuspendDeadline is the next attempt, after both the full idle period and any retry hold.
func idleSuspendDeadline(sighting idleSighting, after time.Duration) time.Time {
	due := sighting.firstSeen.Add(after)
	if sighting.notBefore.After(due) {
		return sighting.notBefore
	}
	return due
}

// idleSuspendStatusTime uses Kubernetes' whole-second wire precision so a readback compares equal.
func idleSuspendStatusTime(at time.Time) metav1.Time {
	return metav1.NewTime(at.Truncate(time.Second))
}
