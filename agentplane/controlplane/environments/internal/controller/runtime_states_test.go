package controller

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	environmentruntimestatepb "github.com/agentydragon/ducktape/agentplane/proto/environmentruntimestatepb"
	"google.golang.org/protobuf/types/known/timestamppb"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func runtimeStateWorkload() (*environmentapi.Environment, *corev1.Pod) {
	return &environmentapi.Environment{Namespace: "test", Name: "environment", UID: "environment-uid"},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "test", Name: "runner", UID: "pod-uid"}, Status: corev1.PodStatus{PodIP: "10.1.2.3"}}
}

func startControlledRuntimeStates(t *testing.T, environment *environmentapi.Environment, pod *corev1.Pod) (*RuntimeStates, *controlledRuntimeWatcher, func()) {
	t.Helper()
	watcher := &controlledRuntimeWatcher{calls: make(chan *runtimeStateWatchAttempt, 8)}
	states := NewRuntimeStates(watcher, time.Now)
	// Reconciliation can discover the Pod before the local runnable starts.
	states.Track(runtimeTarget(environment, pod, "credential-id"))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- states.Start(ctx) }()
	return states, watcher, func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("RuntimeStates shutdown: %v", err)
		}
	}
}

func runtimeStateResponse(attempt *runtimeStateWatchAttempt, bootID string) *environmentruntimepb.WatchStateResponse {
	return &environmentruntimepb.WatchStateResponse{
		EnvironmentUid: attempt.target.EnvironmentUID, IncarnationUid: attempt.target.IncarnationUID, EnvironmentRuntimeBootId: bootID,
		Facts: &environmentruntimestatepb.EnvironmentRuntimeFacts{
			IdleSince: timestamppb.New(time.Now().Add(-time.Hour)),
		},
	}
}

func publishRuntimeState(t *testing.T, attempt *runtimeStateWatchAttempt, response *environmentruntimepb.WatchStateResponse) {
	t.Helper()
	if err := attempt.publish(response); err != nil {
		t.Fatalf("publish Runtime state: %v", err)
	}
}

func TestRuntimeStatesInitialSnapshotHeartbeatAndFreshness(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		environment, pod := runtimeStateWorkload()
		states, watcher, stop := startControlledRuntimeStates(t, environment, pod)
		defer stop()
		attempt := <-watcher.calls
		if snapshot := states.Snapshot(environment, string(pod.UID)); snapshot.fresh(time.Now()) || snapshot.BootID != "" {
			t.Fatalf("snapshot before authenticated response = %+v", snapshot)
		}
		if attempt.target.CredentialID != "credential-id" || states.NeedLeaderElection() {
			t.Fatalf("observation credential = %q, leader-only = %t", attempt.target.CredentialID, states.NeedLeaderElection())
		}
		response := runtimeStateResponse(attempt, "boot-1")
		publishRuntimeState(t, attempt, response)
		first := states.Snapshot(environment, string(pod.UID))
		if !first.fresh(time.Now()) || first.Generation == 0 || first.Facts.IdleSince == nil {
			t.Fatalf("first snapshot = %+v", first)
		}
		if req := <-states.requests; req.Namespace != environment.Namespace || req.Name != environment.Name {
			t.Fatalf("enqueued %v", req)
		}
		time.Sleep(10 * time.Second)
		publishRuntimeState(t, attempt, response)
		heartbeat := states.Snapshot(environment, string(pod.UID))
		if !heartbeat.LastSeen.After(first.LastSeen) || heartbeat.Generation != first.Generation {
			t.Fatalf("heartbeat = %+v, first = %+v", heartbeat, first)
		}
		select {
		case event := <-states.requests:
			t.Fatalf("unchanged heartbeat enqueued reconciliation: %v", event)
		default:
		}
		time.Sleep(runtimeStateTimeout)
		if states.Snapshot(environment, string(pod.UID)).fresh(time.Now()) {
			t.Fatal("snapshot remained fresh at heartbeat deadline")
		}
	})
}

func TestRuntimeStatesRejectsInvalidResponseWithoutPublishing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		environment, pod := runtimeStateWorkload()
		states, watcher, stop := startControlledRuntimeStates(t, environment, pod)
		defer stop()
		attempt := <-watcher.calls
		for _, mutate := range []func(*environmentruntimepb.WatchStateResponse){
			func(r *environmentruntimepb.WatchStateResponse) { r.EnvironmentUid = "another-environment" },
			func(r *environmentruntimepb.WatchStateResponse) { r.IncarnationUid = "old-pod" },
			func(r *environmentruntimepb.WatchStateResponse) { r.EnvironmentRuntimeBootId = "" },
			func(r *environmentruntimepb.WatchStateResponse) { r.Facts = nil },
		} {
			response := runtimeStateResponse(attempt, "boot-1")
			mutate(response)
			if err := attempt.publish(response); err == nil {
				t.Fatalf("accepted invalid response: %v", response)
			}
			if snapshot := states.Snapshot(environment, string(pod.UID)); snapshot.Connected || snapshot.BootID != "" {
				t.Fatalf("invalid response published %+v", snapshot)
			}
		}
	})
}

func TestRuntimeStatesReplacementFencesOldCallbacks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		environment, pod := runtimeStateWorkload()
		states, watcher, stop := startControlledRuntimeStates(t, environment, pod)
		defer stop()
		first := <-watcher.calls
		publishRuntimeState(t, first, runtimeStateResponse(first, "old-boot"))
		replacement := pod.DeepCopy()
		replacement.UID = "replacement-pod"
		states.Track(runtimeTarget(environment, replacement, "replacement-credential"))
		second := <-watcher.calls
		if first.ctx.Err() == nil {
			t.Fatal("replacement did not cancel old observation")
		}
		if err := first.publish(runtimeStateResponse(first, "late-old-boot")); !errors.Is(err, context.Canceled) {
			t.Fatalf("old callback error = %v", err)
		}
		if snapshot := states.Snapshot(environment, string(pod.UID)); snapshot.Connected {
			t.Fatalf("old Pod still has state: %+v", snapshot)
		}
		if snapshot := states.Snapshot(environment, string(replacement.UID)); snapshot.Connected {
			t.Fatalf("replacement inherited old state: %+v", snapshot)
		}
		publishRuntimeState(t, second, runtimeStateResponse(second, "new-boot"))
		if snapshot := states.Snapshot(environment, string(replacement.UID)); snapshot.BootID != "new-boot" || !snapshot.fresh(time.Now()) {
			t.Fatalf("replacement state = %+v", snapshot)
		}
		// A recreated Environment with the same namespace/name cannot inherit the old UID's facts.
		newEnvironment := environment.DeepCopy()
		newEnvironment.UID = "recreated-environment"
		states.Track(runtimeTarget(newEnvironment, replacement, "replacement-credential"))
		third := <-watcher.calls
		if err := second.publish(runtimeStateResponse(second, "late-new-boot")); !errors.Is(err, context.Canceled) {
			t.Fatalf("deleted Environment callback error = %v", err)
		}
		publishRuntimeState(t, third, runtimeStateResponse(third, "recreated-boot"))
		if snapshot := states.Snapshot(environment, string(replacement.UID)); snapshot.Connected {
			t.Fatalf("deleted Environment read replacement facts: %+v", snapshot)
		}
		states.Track(runtimeTarget(newEnvironment, nil, ""))
		if snapshot := states.Snapshot(newEnvironment, string(replacement.UID)); snapshot.Connected {
			t.Fatalf("removed Pod retained facts: %+v", snapshot)
		}
		if err := third.publish(runtimeStateResponse(third, "late-recreated-boot")); !errors.Is(err, context.Canceled) {
			t.Fatalf("removed Pod callback error = %v", err)
		}
		states.Track(runtimeTarget(newEnvironment, replacement, "replacement-credential"))
		fourth := <-watcher.calls
		publishRuntimeState(t, fourth, runtimeStateResponse(fourth, "before-forget"))
		states.Forget(types.NamespacedName{Namespace: newEnvironment.Namespace, Name: newEnvironment.Name})
		if snapshot := states.Snapshot(newEnvironment, string(replacement.UID)); snapshot.Connected {
			t.Fatalf("deleted Environment retained facts: %+v", snapshot)
		}
		if err := fourth.publish(runtimeStateResponse(fourth, "after-forget")); !errors.Is(err, context.Canceled) {
			t.Fatalf("forgotten Environment callback error = %v", err)
		}
	})
}

func TestRuntimeStatesConnectionLossChangesGenerationAndRejectsOldAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		environment, pod := runtimeStateWorkload()
		states, watcher, stop := startControlledRuntimeStates(t, environment, pod)
		defer stop()
		first := <-watcher.calls
		response := runtimeStateResponse(first, "same-boot")
		publishRuntimeState(t, first, response)
		before := states.Snapshot(environment, string(pod.UID))
		first.finish <- errors.New("transport lost")
		synctest.Wait()
		lost := states.Snapshot(environment, string(pod.UID))
		if lost.Connected || lost.fresh(time.Now()) {
			t.Fatalf("disconnected watch remained usable: %+v", lost)
		}
		if err := first.publish(runtimeStateResponse(first, "late-boot")); !errors.Is(err, context.Canceled) {
			t.Fatalf("completed watch callback error = %v", err)
		}
		time.Sleep(time.Second)
		second := <-watcher.calls
		publishRuntimeState(t, second, response)
		after := states.Snapshot(environment, string(pod.UID))
		if !after.fresh(time.Now()) || after.Generation <= before.Generation || !after.Facts.IdleSince.Equal(*before.Facts.IdleSince) {
			t.Fatalf("reconnected snapshot = %+v, before = %+v", after, before)
		}
		if err := first.publish(runtimeStateResponse(first, "very-late-boot")); !errors.Is(err, context.Canceled) {
			t.Fatalf("superseded attempt callback error = %v", err)
		}
		if snapshot := states.Snapshot(environment, string(pod.UID)); snapshot.BootID != after.BootID || snapshot.Generation != after.Generation {
			t.Fatalf("late callback changed current observation: %+v", snapshot)
		}
	})
}

func TestRuntimeStatesLeaderTakeoverStartsWithoutFacts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		environment, pod := runtimeStateWorkload()
		oldStates, oldWatcher, stopOld := startControlledRuntimeStates(t, environment, pod)
		first := <-oldWatcher.calls
		publishRuntimeState(t, first, runtimeStateResponse(first, "old-leader-boot"))
		stopOld()
		if snapshot := oldStates.Snapshot(environment, string(pod.UID)); snapshot.Connected {
			t.Fatalf("stopped leader retained facts: %+v", snapshot)
		}
		states, watcher, stop := startControlledRuntimeStates(t, environment, pod)
		defer stop()
		second := <-watcher.calls
		if snapshot := states.Snapshot(environment, string(pod.UID)); snapshot.Connected || snapshot.Facts.IdleSince != nil {
			t.Fatalf("new leader inherited idle evidence: %+v", snapshot)
		}
		if err := first.publish(runtimeStateResponse(first, "old-leader-late")); !errors.Is(err, context.Canceled) {
			t.Fatalf("old leader callback error = %v", err)
		}
		publishRuntimeState(t, second, runtimeStateResponse(second, "new-leader-boot"))
		if snapshot := states.Snapshot(environment, string(pod.UID)); !snapshot.fresh(time.Now()) {
			t.Fatalf("new leader failed to establish fresh state: %+v", snapshot)
		}
	})
}

func TestRuntimeStatesAddressChangeResetsConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		environment, pod := runtimeStateWorkload()
		states, watcher, stop := startControlledRuntimeStates(t, environment, pod)
		defer stop()
		first := <-watcher.calls
		response := runtimeStateResponse(first, "boot-1")
		publishRuntimeState(t, first, response)
		before := states.Snapshot(environment, string(pod.UID))
		readdressed := pod.DeepCopy()
		readdressed.Status.PodIP = "10.1.2.4"
		states.Track(runtimeTarget(environment, readdressed, "credential-id"))
		second := <-watcher.calls
		if snapshot := states.Snapshot(environment, string(pod.UID)); snapshot.Connected || snapshot.Facts.IdleSince != nil {
			t.Fatalf("address change retained connection/idle evidence: %+v", snapshot)
		}
		publishRuntimeState(t, second, runtimeStateResponse(second, "boot-2"))
		if snapshot := states.Snapshot(environment, string(pod.UID)); snapshot.Generation <= before.Generation {
			t.Fatalf("address change reused attempt: %+v", snapshot)
		}
	})
}

func assignmentWorkload() (*environmentapi.Environment, workload, RuntimeSnapshot) {
	environment, pod := runtimeStateWorkload()
	environment.Spec.Running = true
	pod.Status.Phase = corev1.PodRunning
	pod.Labels = map[string]string{environmentapi.EnvironmentRuntimeCredentialMetadataKey: "credential"}
	w := workload{pod: pod, runtimeIncarnationPublished: true}
	snap := RuntimeSnapshot{Target: runtimeTarget(environment, pod, "credential"), BootID: "boot", Connected: true, LastSeen: time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)}
	return environment, w, snap
}

func TestDrainingAssignmentRequiresFreshMatchingBoot(t *testing.T) {
	environment, w, snap := assignmentWorkload()
	if starting := expectedRuntime(environment, w, snap, false, snap.LastSeen); starting.Admission != environmentapi.RuntimeObserveOnly || starting.AcceptedBootID != "" {
		t.Fatalf("unready workload before drain: %+v", starting)
	}
	environment.Status.RuntimeAssignment = expectedRuntime(environment, w, snap, true, snap.LastSeen)
	environment.Spec.Running = false
	drain := expectedRuntime(environment, w, snap, false, snap.LastSeen)
	if drain.Admission != environmentapi.RuntimeDraining || drain.AcceptedBootID != "boot" || drain.Generation != 2 {
		t.Fatalf("lost binding or reopened admission on drain: %+v", drain)
	}
	environment.Status.RuntimeAssignment = drain
	if ready := expectedRuntime(environment, w, snap, true, snap.LastSeen); *ready != *drain {
		t.Fatalf("readiness changed draining assignment: %+v", ready)
	}

	disconnected := snap
	disconnected.Connected = false
	replaced := snap
	replaced.Target.IncarnationUID = "other-pod"
	expired := snap
	expired.LastSeen = snap.LastSeen.Add(-runtimeStateTimeout)
	for reason, observation := range map[string]RuntimeSnapshot{
		"disconnect": disconnected, "replacement": replaced, "timeout": expired, "leader change": {},
	} {
		got := expectedRuntime(environment, w, observation, false, snap.LastSeen)
		if got.AcceptedBootID != "" || got.Admission != environmentapi.RuntimeDraining || got.Generation != 3 {
			t.Errorf("%s: expected boot withdrawal while draining, got %+v", reason, got)
		}
	}
}

func TestAssignmentFencesOldBootAndWithdrawal(t *testing.T) {
	environment, w, snap := assignmentWorkload()
	first := expectedRuntime(environment, w, snap, true, snap.LastSeen)
	if first == nil || first.Generation != 1 || first.Admission != environmentapi.RuntimeServing {
		t.Fatal(first)
	}
	legacyPort := *first
	legacyPort.Port = 0
	environment.Status.RuntimeAssignment = &legacyPort
	if same := expectedRuntime(environment, w, snap, true, snap.LastSeen); same.Generation != first.Generation {
		t.Fatalf("implicit legacy port advanced assignment generation: %v", same)
	}
	environment.Status.RuntimeAssignment = first
	w.pod.Status.PodIP = "10.1.2.4"
	next := expectedRuntime(environment, w, snap, true, snap.LastSeen)
	if next.Generation != 2 || next.AcceptedBootID != "" || next.Admission != environmentapi.RuntimeObserveOnly {
		t.Fatal(next)
	}
	environment.Status.RuntimeAssignment = next
	w.runtimeIncarnationPublished = false
	gone := expectedRuntime(environment, w, snap, true, snap.LastSeen)
	if gone.Generation != 3 || gone.Host != "" || gone.IncarnationUID != "" {
		t.Fatal(gone)
	}
	environment.Status.RuntimeAssignment = gone
	if again := expectedRuntime(environment, w, snap, true, snap.LastSeen); *again != *gone {
		t.Fatal(again)
	}
}
