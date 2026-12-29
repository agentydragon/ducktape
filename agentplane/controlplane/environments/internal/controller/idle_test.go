package controller

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const idleSuspendAfter = 10 * time.Minute

// The Environment Runtime's clock is an hour behind the controller's, which the idle timer must not read.
var runtimeIdleSince = testNow.Add(-time.Hour)

// publishIdleSince simulates the Environment Runtime's idle fact in a fresh Runtime snapshot.
func publishIdleSince(t *testing.T, r *Reconciler, at *time.Time) {
	t.Helper()
	updateRuntimeFacts(t, r, func(facts *EnvironmentRuntimeFacts) {
		facts.IdleSince = at
	})
}

// reconnectRuntimeSnapshot simulates a successful Runtime watch reconnect. The facts, including
// idle-since and boot ID, are unchanged; a new watch generation must start a fresh idle countdown.
func reconnectRuntimeSnapshot(t *testing.T, r *Reconciler) {
	t.Helper()
	environment := getEnvironment(t, r)
	key := environment.Key()
	r.States.mu.Lock()
	defer r.States.mu.Unlock()
	observation := r.States.active[key]
	if observation == nil {
		t.Fatal("no Runtime observation to reconnect")
	}
	generation := r.States.nextGeneration
	if generation < observation.snapshot.Generation {
		generation = observation.snapshot.Generation
	}
	generation++
	r.States.nextGeneration = generation
	observation.generation = generation
	observation.snapshot.Generation = generation
	observation.snapshot.LastSeen = r.Now()
	observation.snapshot.Connected = true
}

func setIdleSuspendAfter(t *testing.T, r *Reconciler, after *time.Duration) {
	t.Helper()
	changeSpec(t, r, func(spec *environmentapi.EnvironmentSpec) {
		spec.IdleSuspendAfter = nil
		if after != nil {
			spec.IdleSuspendAfter = &metav1.Duration{Duration: *after}
		}
	})
}

// idleRuntime is a running Environment whose Environment Runtime has gone idle, with a clock the test advances through now.
func idleRuntime(t *testing.T, after *time.Duration) (r *Reconciler, c client.Client, now *time.Time) {
	t.Helper()
	r, c = runningWithRuntime(t)
	setPodReady(t, c, getPod(t, c), corev1.ConditionTrue)
	now = new(time.Time)
	*now = testNow
	r.Now = func() time.Time { return *now }
	setIdleSuspendAfter(t, r, after)
	publishIdleSince(t, r, &runtimeIdleSince)
	return r, c, now
}

func reconcileResult(t *testing.T, r *Reconciler) ctrl.Result {
	t.Helper()
	result, err := r.Reconcile(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func durationPtr(d time.Duration) *time.Duration { return &d }

func expectedIdleRecheck(r *Reconciler, remaining time.Duration) time.Duration {
	return min(remaining, runtimeStateTimeout+runtimeDisconnectGrace, r.Ownership.Duration/3)
}

func TestARuntimeIdleForIdleSuspendAfterSuspendsItsEnvironment(t *testing.T) {
	t.Parallel()
	r, c, now := idleRuntime(t, durationPtr(idleSuspendAfter))
	quiescer := r.Quiescer.(*fakeQuiescer)
	quiescer.result = QuiesceResult{Quiescing: true}

	if result := reconcileResult(t, r); quiescer.calls != 0 || result.RequeueAfter != expectedIdleRecheck(r, idleSuspendAfter) {
		t.Fatalf("first sight of the idle Environment Runtime: quiesce calls = %d, requeue = %v; want 0 and the next idle, connection or renewal check", quiescer.calls, result.RequeueAfter)
	}
	if got, want := getEnvironment(t, r).Status.IdleSuspendAt, metav1.NewTime(testNow.Add(idleSuspendAfter)); got == nil || !got.Equal(&want) {
		t.Fatalf("idleSuspendAt = %v, want %v", got, want)
	}
	*now = now.Add(idleSuspendAfter - time.Minute)
	publishIdleSince(t, r, &runtimeIdleSince)
	if result := reconcileResult(t, r); quiescer.calls != 0 || result.RequeueAfter != expectedIdleRecheck(r, time.Minute) {
		t.Fatalf("a minute early: quiesce calls = %d, requeue = %v; want 0 and the next idle, connection or renewal check", quiescer.calls, result.RequeueAfter)
	}

	*now = now.Add(time.Minute)
	publishIdleSince(t, r, &runtimeIdleSince)
	reconcileOnce(t, r)
	if quiescer.calls != 1 || quiescer.ifIdleSince == nil || !quiescer.ifIdleSince.Equal(runtimeIdleSince) {
		t.Fatalf("quiesce calls = %d, ifIdleSince = %v; want one request carrying the Environment Runtime's idle-since", quiescer.calls, quiescer.ifIdleSince)
	}
	suspended := getEnvironment(t, r)
	if suspended.Status.SuspendedBy == nil || *suspended.Status.SuspendedBy != observedstate.SuspendedByIdle ||
		suspended.Status.SuspendedAtWakeGeneration == nil || *suspended.Status.SuspendedAtWakeGeneration != suspended.Spec.WakeGeneration {
		t.Fatalf("suspendedBy = %v at generation %v, want Idle at generation %d", suspended.Status.SuspendedBy, suspended.Status.SuspendedAtWakeGeneration, suspended.Spec.WakeGeneration)
	}
	if suspended.Status.OperatingMode != environmentapi.OperatingModeSuspended || getEnvironment(t, r).Status.StopStage != observedstate.StopStageQuiescing || getPod(t, c) == nil {
		t.Fatalf("mode = %s, stopStage = %q, Pod present = %v; want Suspended while the Pod waits for the seal", suspended.Status.OperatingMode, getEnvironment(t, r).Status.StopStage, getPod(t, c) != nil)
	}
	if suspended.Status.IdleSuspendAt != nil {
		t.Fatalf("idleSuspendAt = %v after suspension began, want absent", suspended.Status.IdleSuspendAt)
	}

	quiescer.result = QuiesceResult{}
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("the idle Environment kept its Pod after its Environment Runtime sealed")
	}
	if getPVC(t, c) == nil {
		t.Fatal("suspending an idle Environment deleted its state PVC")
	}
}

func TestIdleSuspensionIsOffUnlessTheEnvironmentAsksForIt(t *testing.T) {
	t.Parallel()
	r, _, now := idleRuntime(t, durationPtr(idleSuspendAfter))
	reconcileOnce(t, r)
	if getEnvironment(t, r).Status.IdleSuspendAt == nil {
		t.Fatal("an enabled idle timer did not publish its deadline")
	}
	setIdleSuspendAfter(t, r, nil)
	reconcileOnce(t, r)
	*now = now.Add(24 * time.Hour)
	publishIdleSince(t, r, &runtimeIdleSince)
	reconcileOnce(t, r)
	if calls := r.Quiescer.(*fakeQuiescer).calls; calls != 0 || getEnvironment(t, r).Status.OperatingMode != environmentapi.OperatingModeRunning {
		t.Fatalf("an idle Environment with no idleSuspendAfter was asked to quiesce %d times", calls)
	}
	if got := getEnvironment(t, r).Status.IdleSuspendAt; got != nil {
		t.Fatalf("idleSuspendAt = %v after suspension was disabled, want absent", got)
	}
}

func TestIdleSuspendAtDoesNotCauseStatusWritesAsTheCountdownAdvances(t *testing.T) {
	t.Parallel()
	r, _, now := idleRuntime(t, durationPtr(idleSuspendAfter))
	*now = now.Add(123 * time.Millisecond)

	reconcileOnce(t, r)
	first := getEnvironment(t, r)
	wantDeadline := metav1.NewTime(now.Add(idleSuspendAfter).Truncate(time.Second))
	if first.Status.IdleSuspendAt == nil || !first.Status.IdleSuspendAt.Equal(&wantDeadline) || first.Status.IdleSuspendAt.Nanosecond() != 0 {
		t.Fatalf("published idleSuspendAt = %v, want whole-second %v", first.Status.IdleSuspendAt, wantDeadline)
	}
	resourceVersion := first.Revision

	*now = now.Add(time.Minute)
	publishIdleSince(t, r, &runtimeIdleSince)
	if result := reconcileResult(t, r); result.RequeueAfter != expectedIdleRecheck(r, idleSuspendAfter-time.Minute) {
		t.Fatalf("countdown requeue = %v, want the next idle, connection or renewal check", result.RequeueAfter)
	}
	second := getEnvironment(t, r)
	if second.Status.IdleSuspendAt == nil || !second.Status.IdleSuspendAt.Equal(&wantDeadline) {
		t.Fatalf("idleSuspendAt changed during countdown: got %v", second.Status.IdleSuspendAt)
	}
	if second.Revision != resourceVersion {
		t.Fatalf("countdown wrote the Environment record: resourceVersion %q -> %q", resourceVersion, second.Revision)
	}
}

func TestIdleSuspendDeadlineRestartsWithControllerMemoryTimer(t *testing.T) {
	t.Parallel()
	r, _, now := idleRuntime(t, durationPtr(idleSuspendAfter))
	*now = now.Add(123 * time.Millisecond)
	reconcileOnce(t, r)
	firstDeadline := getEnvironment(t, r).Status.IdleSuspendAt
	wantFirstDeadline := metav1.NewTime(now.Add(idleSuspendAfter).Truncate(time.Second))
	if firstDeadline == nil || !firstDeadline.Equal(&wantFirstDeadline) {
		t.Fatalf("initial idleSuspendAt = %v, want %v", firstDeadline, wantFirstDeadline)
	}

	*now = now.Add(3 * time.Minute)
	restarted := &Reconciler{
		Ownership: r.Ownership,
		Claims:    environmentclaims.Disabled(),
		Kube:      r.Kube,
		Quiescer:  r.Quiescer, Credentials: r.Credentials, Identities: r.Identities, Now: r.Now,
		States: NewRuntimeStates(nil, r.Now), Rows: r.Rows, Namespace: r.Namespace, PodSetup: r.PodSetup, VMSetup: r.VMSetup,
	}
	reconcileOnce(t, restarted)
	got := getEnvironment(t, r).Status.IdleSuspendAt
	if got != nil {
		t.Fatalf("idleSuspendAt = %v after controller restart without a snapshot, want absent", got)
	}
	publishIdleSince(t, restarted, &runtimeIdleSince)
	reconcileOnce(t, restarted)
	got = getEnvironment(t, r).Status.IdleSuspendAt
	wantRestartDeadline := metav1.NewTime(now.Add(idleSuspendAfter).Truncate(time.Second))
	if got == nil || !got.Equal(&wantRestartDeadline) {
		t.Fatalf("idleSuspendAt after controller restart = %v, want %v", got, wantRestartDeadline)
	}
}

func TestRuntimeReconnectWithSameIdleSinceRestartsTheFullIdleCountdown(t *testing.T) {
	t.Parallel()
	r, _, now := idleRuntime(t, durationPtr(idleSuspendAfter))
	quiescer := r.Quiescer.(*fakeQuiescer)
	reconcileOnce(t, r)
	firstDeadline := getEnvironment(t, r).Status.IdleSuspendAt
	wantFirstDeadline := metav1.NewTime(now.Add(idleSuspendAfter).Truncate(time.Second))
	if firstDeadline == nil || !firstDeadline.Equal(&wantFirstDeadline) {
		t.Fatalf("initial idleSuspendAt = %v, want %v", firstDeadline, wantFirstDeadline)
	}

	*now = now.Add(8 * time.Minute)
	reconnectRuntimeSnapshot(t, r)
	if result := reconcileResult(t, r); quiescer.calls != 0 || result.RequeueAfter != expectedIdleRecheck(r, idleSuspendAfter) {
		t.Fatalf("reconnected Environment Runtime with the same idle-since: quiesce calls = %d, requeue = %v; want 0 and a full countdown", quiescer.calls, result.RequeueAfter)
	}
	got := getEnvironment(t, r).Status.IdleSuspendAt
	wantReconnectDeadline := metav1.NewTime(now.Add(idleSuspendAfter).Truncate(time.Second))
	if got == nil || !got.Equal(&wantReconnectDeadline) {
		t.Fatalf("idleSuspendAt after reconnect = %v, want %v", got, wantReconnectDeadline)
	}

	*now = now.Add(idleSuspendAfter - time.Second)
	publishIdleSince(t, r, &runtimeIdleSince)
	if result := reconcileResult(t, r); quiescer.calls != 0 || result.RequeueAfter != expectedIdleRecheck(r, time.Second) {
		t.Fatalf("one second before the reconnected countdown: quiesce calls = %d, requeue = %v; want 0 and one second", quiescer.calls, result.RequeueAfter)
	}
	*now = now.Add(time.Second)
	publishIdleSince(t, r, &runtimeIdleSince)
	reconcileOnce(t, r)
	if quiescer.calls != 1 || quiescer.ifIdleSince == nil || !quiescer.ifIdleSince.Equal(runtimeIdleSince) {
		t.Fatalf("quiesce calls = %d, ifIdleSince = %v; want one request after the full reconnected countdown", quiescer.calls, quiescer.ifIdleSince)
	}
}

func TestIdleSuspendAtClearsWhenConvergenceIsBlocked(t *testing.T) {
	t.Parallel()
	r, c, _ := idleRuntime(t, durationPtr(idleSuspendAfter))
	reconcileOnce(t, r)
	environment := getEnvironment(t, r)
	if environment.Status.IdleSuspendAt == nil {
		t.Fatal("the running idle Environment has no published deadline")
	}

	deadline := environment.Status.IdleSuspendAt.DeepCopy()
	if _, err := r.updateStatus(context.Background(), environment, workload{pod: getPod(t, c)}, &unready{reason: "Blocked", message: "test blocker"}, deadline); err != nil {
		t.Fatal(err)
	}
	if got := getEnvironment(t, r).Status.IdleSuspendAt; got != nil {
		t.Fatalf("idleSuspendAt = %v while blocked, want absent", got)
	}
}

func TestSettingIdleSuspendAfterOnAnAlreadyIdleEnvironmentCountsFromWhenTheControllerFirstSawItIdle(t *testing.T) {
	t.Parallel()
	r, _, now := idleRuntime(t, nil)
	reconcileOnce(t, r)
	*now = now.Add(time.Hour)
	setIdleSuspendAfter(t, r, durationPtr(idleSuspendAfter))
	publishIdleSince(t, r, &runtimeIdleSince)
	reconcileOnce(t, r)
	if calls := r.Quiescer.(*fakeQuiescer).calls; calls != 1 {
		t.Fatalf("quiesce calls = %d, want 1: the Environment Runtime had been idle longer than the new setting", calls)
	}
}

func TestARuntimeThatWorksAgainRestartsTheIdleTimer(t *testing.T) {
	t.Parallel()
	r, _, now := idleRuntime(t, durationPtr(idleSuspendAfter))
	quiescer := r.Quiescer.(*fakeQuiescer)
	reconcileOnce(t, r)

	*now = now.Add(idleSuspendAfter - time.Minute)
	publishIdleSince(t, r, &runtimeIdleSince)
	publishIdleSince(t, r, nil)
	reconcileOnce(t, r)
	if got := getEnvironment(t, r).Status.IdleSuspendAt; got != nil {
		t.Fatalf("idleSuspendAt = %v while the Environment Runtime is busy, want absent", got)
	}
	workDone := now.Add(-time.Second)
	publishIdleSince(t, r, &workDone)
	reconcileOnce(t, r)
	if got, want := getEnvironment(t, r).Status.IdleSuspendAt, metav1.NewTime(now.Add(idleSuspendAfter).Truncate(time.Second)); got == nil || !got.Equal(&want) {
		t.Fatalf("idleSuspendAt = %v after the Environment Runtime became idle again, want %v", got, want)
	}

	*now = now.Add(idleSuspendAfter - time.Second)
	publishIdleSince(t, r, &workDone)
	reconcileOnce(t, r)
	if quiescer.calls != 0 {
		t.Fatal("the timer ran on from before the Environment Runtime worked")
	}
	*now = now.Add(time.Second)
	publishIdleSince(t, r, &workDone)
	reconcileOnce(t, r)
	if quiescer.calls != 1 || quiescer.ifIdleSince == nil || !quiescer.ifIdleSince.Equal(workDone) {
		t.Fatalf("quiesce calls = %d, ifIdleSince = %v; want one request for the new idle period", quiescer.calls, quiescer.ifIdleSince)
	}
}

func TestARuntimeThatRefusesToQuiesceKeepsItsEnvironmentRunningAndTheTimerStartsOver(t *testing.T) {
	t.Parallel()
	r, _, now := idleRuntime(t, durationPtr(idleSuspendAfter))
	quiescer := r.Quiescer.(*fakeQuiescer)
	quiescer.err = status.Error(codes.Aborted, "the Environment is busy")
	reconcileOnce(t, r)
	*now = now.Add(idleSuspendAfter)
	publishIdleSince(t, r, &runtimeIdleSince)

	result := reconcileResult(t, r)
	if quiescer.calls != 1 || result.RequeueAfter != expectedIdleRecheck(r, idleSuspendAfter) {
		t.Fatalf("quiesce calls = %d, requeue = %v; want one refused request and the next idle, connection or renewal check", quiescer.calls, result.RequeueAfter)
	}
	if got := getEnvironment(t, r); got.Status.OperatingMode != environmentapi.OperatingModeRunning || got.Status.SuspendedBy != nil {
		t.Fatalf("mode = %s, suspendedBy = %v after a refusal, want Running and none", got.Status.OperatingMode, got.Status.SuspendedBy)
	}
	if got, want := getEnvironment(t, r).Status.IdleSuspendAt, metav1.NewTime(now.Add(idleSuspendAfter).Truncate(time.Second)); got == nil || !got.Equal(&want) {
		t.Fatalf("idleSuspendAt after a busy refusal = %v, want %v", got, want)
	}
	reconcileOnce(t, r)
	if quiescer.calls != 1 {
		t.Fatal("the refused request was repeated before the timer ran again")
	}
	*now = now.Add(idleSuspendAfter)
	publishIdleSince(t, r, &runtimeIdleSince)
	reconcileOnce(t, r)
	if quiescer.calls != 2 {
		t.Fatalf("quiesce calls = %d, want 2 once the timer ran again", quiescer.calls)
	}
}

func TestAnUnreachableIdleRuntimeIsAskedAgainAtTheQuiesceDeadline(t *testing.T) {
	t.Parallel()
	r, _, now := idleRuntime(t, durationPtr(idleSuspendAfter))
	quiescer := r.Quiescer.(*fakeQuiescer)
	quiescer.err = errors.New("Environment Runtime unreachable")
	reconcileOnce(t, r)
	*now = now.Add(idleSuspendAfter)
	publishIdleSince(t, r, &runtimeIdleSince)

	if result := reconcileResult(t, r); quiescer.calls != 1 || result.RequeueAfter != quiesceDeadline {
		t.Fatalf("quiesce calls = %d, requeue = %v; want one failed request and a retry at the deadline", quiescer.calls, result.RequeueAfter)
	}
	if got, want := getEnvironment(t, r).Status.IdleSuspendAt, metav1.NewTime(now.Add(quiesceDeadline).Truncate(time.Second)); got == nil || !got.Equal(&want) {
		t.Fatalf("idleSuspendAt after an unreachable Environment Runtime = %v, want %v", got, want)
	}
	if getEnvironment(t, r).Status.OperatingMode != environmentapi.OperatingModeRunning {
		t.Fatal("a failed request suspended the Environment")
	}
	reconcileOnce(t, r)
	if quiescer.calls != 1 {
		t.Fatal("watch events bypassed the retry deadline")
	}
	*now = now.Add(quiesceDeadline)
	publishIdleSince(t, r, &runtimeIdleSince)
	quiescer.err = nil
	quiescer.result = QuiesceResult{Quiescing: true}
	reconcileOnce(t, r)
	if quiescer.calls != 2 || getEnvironment(t, r).Status.OperatingMode != environmentapi.OperatingModeSuspended {
		t.Fatalf("quiesce calls = %d, mode = %s; want a second request that suspended the Environment", quiescer.calls, getEnvironment(t, r).Status.OperatingMode)
	}
	if got := getEnvironment(t, r).Status.IdleSuspendAt; got != nil {
		t.Fatalf("idleSuspendAt = %v after the Environment Runtime accepted suspension, want absent", got)
	}
}

// A wake that lands while the Environment Runtime enters lameduck leaves it refusing every Session, so it is sealed
// and replaced rather than recorded as an idle suspension the wake would never end.
func TestAWakeDuringTheIdleQuiesceReplacesTheIncarnation(t *testing.T) {
	t.Parallel()
	r, c, now := idleRuntime(t, durationPtr(idleSuspendAfter))
	quiescer := r.Quiescer.(*fakeQuiescer)
	quiescer.result = QuiesceResult{Quiescing: true}
	quiescer.before = func() {
		quiescer.before = nil
		woken := getEnvironment(t, r)
		woken.Spec.WakeGeneration++
		if err := r.Rows.WriteSpec(context.Background(), woken); err != nil {
			t.Fatal(err)
		}
	}
	reconcileOnce(t, r)
	*now = now.Add(idleSuspendAfter)
	publishIdleSince(t, r, &runtimeIdleSince)

	if _, err := r.Reconcile(context.Background(), request); err == nil {
		t.Fatal("the suspension was written over a wake")
	}
	if got := getEnvironment(t, r); got.Status.SuspendedBy != nil || got.Status.OperatingMode != environmentapi.OperatingModeRunning {
		t.Fatalf("suspendedBy = %v, mode = %s; want no suspension recorded", got.Status.SuspendedBy, got.Status.OperatingMode)
	}

	publishQuiesceStage(t, r, QuiesceDraining)
	reconcileOnce(t, r)
	if getEnvironment(t, r).Status.StopStage != observedstate.StopStageQuiescing || getPod(t, c) == nil {
		t.Fatalf("an Environment Runtime in lameduck was not sealed before it was replaced: stopStage = %q", getEnvironment(t, r).Status.StopStage)
	}
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	if pod := getPod(t, c); pod != nil && string(pod.UID) == "uid-pod" {
		t.Fatal("the woken Environment kept the incarnation whose Environment Runtime quiesced")
	}
}

func TestSuspendedBySaysWhoStoppedTheEnvironment(t *testing.T) {
	t.Parallel()
	r, _, now := idleRuntime(t, durationPtr(idleSuspendAfter))
	if by := getEnvironment(t, r).Status.SuspendedBy; by != nil {
		t.Fatalf("a running Environment is suspended by %s", *by)
	}
	reconcileOnce(t, r)
	*now = now.Add(idleSuspendAfter)
	publishIdleSince(t, r, &runtimeIdleSince)
	reconcileOnce(t, r)
	if by := getEnvironment(t, r).Status.SuspendedBy; by == nil || *by != observedstate.SuspendedByIdle {
		t.Fatalf("suspendedBy = %v, want Idle", by)
	}

	// A requester that stops the Environment itself takes over the reason.
	setRunning(t, r, false)
	reconcileOnce(t, r)
	stopped := getEnvironment(t, r)
	if stopped.Status.SuspendedBy == nil || *stopped.Status.SuspendedBy != observedstate.SuspendedByRequested || stopped.Status.SuspendedAtWakeGeneration != nil {
		t.Fatalf("suspendedBy = %v at generation %v, want Requested and no generation", stopped.Status.SuspendedBy, stopped.Status.SuspendedAtWakeGeneration)
	}

	resumed := getEnvironment(t, r)
	resumed.Spec.Running, resumed.Spec.WakeGeneration = true, resumed.Spec.WakeGeneration+1
	if err := r.Rows.WriteSpec(context.Background(), resumed); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if got := getEnvironment(t, r); got.Status.SuspendedBy != nil || got.Status.OperatingMode != environmentapi.OperatingModeRunning {
		t.Fatalf("suspendedBy = %v, mode = %s after the resume, want none and Running", got.Status.SuspendedBy, got.Status.OperatingMode)
	}
}

func TestIdleProbePublishesDrainAndAttemptTogether(t *testing.T) {
	t.Parallel()
	r, _ := runningWithRuntime(t)
	environment := getEnvironment(t, r)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: environment.Namespace, Labels: map[string]string{environmentapi.EnvironmentRuntimeCredentialMetadataKey: "credential"}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.1.2.3"},
	}
	w := workload{pod: pod, runtimeIncarnationPublished: true}
	w.pod.Name = environment.Name
	w.pod.UID = "uid-pod"
	snap := RuntimeSnapshot{Target: runtimeTarget(environment, w.pod, "credential"), BootID: "boot", Connected: true, LastSeen: testNow}
	if err := r.recordQuiesce(t.Context(), environment, w, "uid-pod", snap); err != nil {
		t.Fatal(err)
	}
	stored := getEnvironment(t, r)
	a := stored.Status.RuntimeAssignment
	if a == nil || a.Admission != environmentapi.RuntimeDraining || a.AcceptedBootID != "boot" ||
		stored.Status.QuiesceAttempt == nil || !environmentRunning(stored) {
		t.Fatalf("idle probe did not publish a conditional drain: %+v", a)
	}
}
