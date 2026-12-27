package sandboxcontroller

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sandboxclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type testFirecrackerStatus struct {
	state FirecrackerState
	err   error
}

func (s *testFirecrackerStatus) Read(context.Context, *corev1.Pod) (FirecrackerState, error) {
	return s.state, s.err
}

func firecrackerTemplate() *recordstore.Template {
	template := testTemplate("launcher:v1")
	template.Spec.Pod.Spec.Containers[0].VolumeMounts = nil
	template.Spec.Firecracker = &templatespec.FirecrackerTemplate{
		Pod:       *template.Spec.Pod,
		BootImage: "boot:v1", RunnerImage: "runner:v1", VCPUCount: 2, MemoryMiB: 2048,
	}
	template.Spec.Pod = nil
	template.Spec.StateVolume.Layout = templatespec.VolumeLayout{Type: templatespec.RawDiskImage, Filesystem: "ext4"}
	template.Spec.RuntimeVolume.Layout = template.Spec.StateVolume.Layout
	template.Spec.WorkspaceVolume = &templatespec.WorkspaceVolume{
		Name: "workspace", Claim: *template.Spec.StateVolume.Claim.DeepCopy(),
		Layout: templatespec.VolumeLayout{Type: templatespec.RawDiskImage, Filesystem: "ext4"},
	}
	return template
}

func TestFirecrackerRenderAndLayout(t *testing.T) {
	t.Parallel()
	template := firecrackerTemplate()
	sandbox := &sandboxapi.Sandbox{ObjectMeta: metav1.ObjectMeta{Name: sandboxName, Namespace: namespace, UID: sandboxUID}}
	pod, blocked := render(sandbox, template, requester.Issued{ID: "0123456789abcdef0123456789abcdef", SecretName: runtimeCredentialTestSecret})
	if blocked != nil {
		t.Fatalf("render blocked: %v", blocked)
	}
	if pod.Labels[EnvironmentBackendLabel] != "firecracker" || pod.Annotations[FirecrackerRunningAnnotation] != "true" {
		t.Fatalf("launcher identity/intent missing: labels=%v annotations=%v", pod.Labels, pod.Annotations)
	}
	if !slices.ContainsFunc(pod.Spec.Volumes, func(v corev1.Volume) bool { return v.Image != nil && v.Image.Reference == "boot:v1" }) ||
		!slices.ContainsFunc(pod.Spec.Volumes, func(v corev1.Volume) bool { return v.Image != nil && v.Image.Reference == "runner:v1" }) {
		t.Fatal("launcher lacks both immutable image volumes")
	}
	c := pod.Spec.Containers[0]
	for _, path := range []string{FirecrackerIntentMountPath, FirecrackerStateMountPath, FirecrackerRuntimeMountPath, FirecrackerBootMountPath, FirecrackerRunnerMountPath, LaunchMountPath, EnvironmentRuntimeTLSMountPath} {
		if !slices.ContainsFunc(c.VolumeMounts, func(m corev1.VolumeMount) bool { return m.MountPath == path }) {
			t.Errorf("missing mount %s", path)
		}
	}
	if validTemplate(template) != nil {
		t.Fatal("valid Firecracker state layout rejected")
	}
	template.Spec.StateVolume.Layout = templatespec.VolumeLayout{Type: templatespec.DirectoryTree}
	if validTemplate(template) == nil {
		t.Fatal("DirectoryTree Firecracker state accepted")
	}
}

func TestFirecrackerSuspendResumeKeepsPodAndChecksSupervisorUID(t *testing.T) {
	t.Parallel()
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: sandboxName, Namespace: namespace, UID: "pod-one", Labels: map[string]string{EnvironmentBackendLabel: "firecracker"}, Annotations: map[string]string{FirecrackerRunningAnnotation: "true"}}}
	r, c := newReconciler(t, true, nil, pod)
	status := &testFirecrackerStatus{state: FirecrackerState{PodUID: "wrong", Phase: "suspended"}}
	r.FirecrackerStatus = status
	sandbox := getSandbox(t, r)
	blocked, err := r.convergeFirecracker(context.Background(), sandbox, pod, false)
	if err != nil || blocked == nil || blocked.reason != "FirecrackerPending" {
		t.Fatalf("stop intent = %v, %v", blocked, err)
	}
	var current corev1.Pod
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(pod), &current); err != nil {
		t.Fatal(err)
	}
	if current.UID != pod.UID || current.Annotations[FirecrackerRunningAnnotation] != "false" {
		t.Fatalf("launcher replaced or intent not set: %+v", current)
	}
	blocked, err = r.convergeFirecracker(context.Background(), sandbox, &current, false)
	if err != nil || blocked == nil || blocked.reason != "FirecrackerStatusMismatch" {
		t.Fatalf("foreign status accepted: %v, %v", blocked, err)
	}
	status.state.PodUID = string(pod.UID)
	blocked, err = r.convergeFirecracker(context.Background(), sandbox, &current, false)
	if err != nil || blocked == nil || blocked.stage != observedstate.StopStageStopped {
		t.Fatalf("matching checkpoint not accepted: %v, %v", blocked, err)
	}
	for _, tc := range []struct {
		name   string
		state  FirecrackerState
		err    error
		reason string
	}{
		{name: "running", state: FirecrackerState{PodUID: string(pod.UID), Phase: "running"}, reason: "FirecrackerPending"},
		{name: "suspending", state: FirecrackerState{PodUID: string(pod.UID), Phase: "suspending"}, reason: "FirecrackerPending"},
		{name: "unavailable", err: errors.New("proxy unavailable"), reason: "FirecrackerStatusUnavailable"},
		{name: "wrong pod", state: FirecrackerState{PodUID: "wrong", Phase: "suspended"}, reason: "FirecrackerStatusMismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status.state, status.err = tc.state, tc.err
			blocked, err := r.convergeFirecracker(context.Background(), sandbox, &current, true)
			if err != nil || blocked == nil || blocked.reason != tc.reason {
				t.Fatalf("pending suspension = %v, %v", blocked, err)
			}
			if err := c.Get(context.Background(), client.ObjectKeyFromObject(pod), &current); err != nil {
				t.Fatal(err)
			}
			if current.Annotations[FirecrackerRunningAnnotation] != "false" {
				t.Fatal("resume cancelled an unacknowledged suspension")
			}
		})
	}
	status.state = FirecrackerState{PodUID: string(pod.UID), Phase: "suspended"}
	status.err = nil
	blocked, err = r.convergeFirecracker(context.Background(), sandbox, &current, true)
	if err != nil || blocked == nil || blocked.reason != "FirecrackerPending" {
		t.Fatalf("resume intent = %v, %v", blocked, err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(pod), &current); err != nil {
		t.Fatal(err)
	}
	if current.Annotations[FirecrackerRunningAnnotation] != "true" || current.UID != pod.UID {
		t.Fatal("acknowledged suspension did not resume the same Pod")
	}
	status.state.Phase = "running"
	blocked, err = r.convergeFirecracker(context.Background(), sandbox, &current, true)
	if err != nil || blocked != nil {
		t.Fatalf("resume remained blocked: %v, %v", blocked, err)
	}
}

func TestFirecrackerReconcileSuspendsWithoutQuiescingOrDeletingPod(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, firecrackerTemplate())
	status := &testFirecrackerStatus{state: FirecrackerState{PodUID: "uid-pod", Phase: "running"}}
	r.FirecrackerStatus = status
	for attempt := 0; attempt < 8 && getPod(t, c) == nil; attempt++ {
		issueCredential(t, r, sandboxKey)
		if _, err := r.Reconcile(context.Background(), request); err != nil {
			t.Fatal(err)
		}
	}
	pod := getPod(t, c)
	if pod == nil {
		t.Fatal("Firecracker launcher was not created")
	}
	uid := pod.UID
	setRunning(t, r, false)
	if _, err := r.Reconcile(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if got := getPod(t, c); got == nil || got.UID != uid || got.Annotations[FirecrackerRunningAnnotation] != "false" {
		t.Fatalf("suspend replaced launcher or failed to request checkpoint: %v", got)
	}
	if calls := r.Quiescer.(*fakeQuiescer).calls; calls != 0 {
		t.Fatalf("suspend quiesced the RAM-preserved Environment Runtime %d times", calls)
	}
	status.state.Phase = "suspended"
	if _, err := r.Reconcile(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if stage := getSandbox(t, r).Status.StopStage; stage != observedstate.StopStageStopped {
		t.Fatalf("stop stage = %s, want Stopped after checkpoint", stage)
	}
	setRunning(t, r, true)
	// A checkpoint must not thaw before the issuer accepts the launcher.
	if _, err := r.Reconcile(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	if getPod(t, c).Annotations[FirecrackerRunningAnnotation] != "false" {
		t.Fatal("resumed with a pending credential")
	}
	issueCredential(t, r, sandboxKey)
	if _, err := r.Reconcile(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	status.state.Phase = "running"
	if _, err := r.Reconcile(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if got := getPod(t, c); got == nil || got.UID != uid || got.Annotations[FirecrackerRunningAnnotation] != "true" {
		t.Fatalf("resume replaced launcher or failed to wake it: %v", got)
	}
	if calls := r.Quiescer.(*fakeQuiescer).calls; calls != 0 {
		t.Fatalf("suspend/resume quiesced Environment Runtime %d times", calls)
	}
	credential := *getSandbox(t, r).Status.RunnerCredential
	current := getPod(t, c)
	if err := c.Delete(context.Background(), current); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if getPod(t, c) != nil {
		t.Fatal("lost launcher was cold booted on retained state")
	}
	stopped := getSandbox(t, r)
	if *stopped.Status.RunnerCredential != credential || runningReason(t, r) != "FirecrackerLauncherLost" {
		t.Fatalf("lost launcher changed credential or escaped recovery hold: %s", runningReason(t, r))
	}
}

func TestFirecrackerDeletionWaitsForFreshRuntimeStateAfterResume(t *testing.T) {
	t.Parallel()
	r, c, now, status, _ := firecrackerIdleController(t)
	pod := getPod(t, c)
	firecrackerToResumingAfterWake(t, r, now, status)
	reconcileResult(t, r)
	status.state.Phase = "running"
	reconcileResult(t, r)
	if snapshot := r.States.Snapshot(getSandbox(t, r), string(pod.UID)); snapshot.BootID != "" {
		t.Fatalf("Runtime snapshot survived Firecracker checkpoint/resume: %+v", snapshot)
	}
	deleteSandbox(t, r)
	reconcileOnce(t, r)
	if calls := r.Quiescer.(*fakeQuiescer).calls; calls != 0 {
		t.Fatalf("quiesced before a post-resume Runtime snapshot: %d calls", calls)
	}
	if current := getPod(t, c); current == nil || current.UID != pod.UID {
		t.Fatal("deletion removed the retained launcher while waiting for fresh Runtime state")
	}
	publishSnapshot(t, r, string(pod.UID), EnvironmentRuntimeFacts{})
	reconcileOnce(t, r)
	if calls := r.Quiescer.(*fakeQuiescer).calls; calls != 1 {
		t.Fatalf("post-resume Runtime state made %d Quiesce calls, want one", calls)
	}
	if getPod(t, c) == nil {
		t.Fatal("launcher deleted before recording the seal")
	}
}

func TestFirecrackerDeletionRetainsUnsealedStateWhenLauncherIsLost(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	sandbox := getSandbox(t, r)
	sandbox.Status.Volumes.State.Layout = templatespec.VolumeLayout{Type: templatespec.RawDiskImage, Filesystem: "ext4"}
	if err := r.Rows.WriteStatus(context.Background(), sandbox); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(context.Background(), getPod(t, c)); err != nil {
		t.Fatal(err)
	}
	deleteSandbox(t, r)
	reconcileOnce(t, r)
	if runningReason(t, r) != "FirecrackerLauncherLost" || getPVC(t, c) == nil {
		t.Fatal("unsealed launcher loss discarded its retained state")
	}
}

func TestFirecrackerIdleRequiresFreshRuntimeSnapshotAfterResume(t *testing.T) {
	t.Parallel()
	r, c, now, status, _ := firecrackerIdleController(t)
	pod := getPod(t, c)
	firecrackerToResumingAfterWake(t, r, now, status)
	reconcileResult(t, r)
	status.state.Phase = "running"
	reconcileResult(t, r)
	if snapshot := r.States.Snapshot(getSandbox(t, r), string(pod.UID)); snapshot.BootID != "" {
		t.Fatalf("Runtime snapshot survived Firecracker checkpoint/resume: %+v", snapshot)
	}
	publishIdleSince(t, r, &runtimeIdleSince)
	check, err := r.suspendIfIdle(context.Background(), getSandbox(t, r), workload{pod: getPod(t, c)})
	if err != nil || check.recheck != idleSuspendAfter {
		t.Fatalf("a resumed guest's first fresh state did not restart the idle timer: %+v, %v", check, err)
	}
	if calls := r.Quiescer.(*fakeQuiescer).calls; calls != 0 {
		t.Fatalf("Firecracker idle called Quiesce %d times", calls)
	}
}

func TestFirecrackerLauncherLossAfterStatusConflictRetainsState(t *testing.T) {
	t.Parallel()
	for _, deleting := range []bool{false, true} {
		name := "running"
		if deleting {
			name = "deleting"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			r, c := newReconciler(t, true, firecrackerTemplate())
			concurrentWrites := 0
			credentials := r.Credentials
			r.Credentials = racingBind{Lifecycle: credentials, race: func(context.Context) error {
				// A concurrent Sandbox writer races the final status update after the launcher is
				// created and its credential is bound, before publication.
				concurrentWrites++
				changeSpec(t, r, func(spec *sandboxapi.SandboxSpec) { spec.WakeGeneration++ })
				return nil
			}}
			conflicted := false
			for range 5 {
				issueCredential(t, r, sandboxKey)
				_, err := r.Reconcile(ctx, request)
				if errors.Is(err, recordstore.ErrChanged) {
					conflicted = true
					break
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if !conflicted || concurrentWrites != 1 {
				t.Fatalf("launcher status did not conflict: conflicted=%v writes=%d", conflicted, concurrentWrites)
			}
			pod := getPod(t, c)
			if pod == nil || !isFirecrackerPod(pod) {
				t.Fatal("no Firecracker launcher was created")
			}
			if getSandbox(t, r).Status.Incarnation != nil {
				t.Fatal("launcher was published before the failed status update")
			}
			pvc := getPVC(t, c)
			if pvc == nil {
				t.Fatal("no retained state PVC")
			}
			if err := c.Delete(ctx, pod); err != nil {
				t.Fatal(err)
			}
			if deleting {
				deleteSandbox(t, r)
			}
			restarted := &Reconciler{Ownership: r.Ownership, Claims: sandboxclaims.Disabled(), Kube: NewKubernetesBackend(c, c, true, r.Rows), Credentials: credentials, Identities: r.Identities, States: NewRuntimeStates(nil, r.Now), Now: r.Now, Quiescer: &fakeQuiescer{}, Rows: r.Rows, Namespace: r.Namespace, Templates: r.Templates}
			if _, err := restarted.Reconcile(ctx, request); err != nil {
				t.Fatal(err)
			}
			if reason := runningReason(t, r); reason != "FirecrackerLauncherLost" {
				t.Fatalf("missing launcher reason = %s", reason)
			}
			if getPod(t, c) != nil {
				t.Fatal("missing launcher was replaced")
			}
			retained := getPVC(t, c)
			if retained == nil || retained.UID != pvc.UID || !retained.DeletionTimestamp.IsZero() {
				t.Fatal("lost launcher released its retained state PVC")
			}
		})
	}
}

// racingBind is a Lifecycle that runs race once an Ensure has bound the record to a new Pod.
type racingBind struct {
	requester.Lifecycle
	race func(context.Context) error
}

func (r racingBind) Ensure(ctx context.Context, request requester.Request) (requester.Credential, error) {
	before, err := r.Inspect(ctx, request.Owner)
	if err != nil {
		return nil, err
	}
	credential, err := r.Lifecycle.Ensure(ctx, request)
	if err != nil {
		return nil, err
	}
	after, err := r.Inspect(ctx, request.Owner)
	if err != nil {
		return nil, err
	}
	if before != nil && after != nil && after.RequestedPodUID != "" && after.RequestedPodUID != before.RequestedPodUID {
		return credential, r.race(ctx)
	}
	return credential, nil
}
