package sandboxcontroller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/runtimecredentials"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/sandboxclaims"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/sethvargo/go-retry"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

const (
	// Seals a deleted Sandbox's Sessions, then deletes its Pod or VM; the state PVC goes by garbage
	// collection once the Sandbox does.
	StateVolumeFinalizer = "agentplane.allegedly.works/state-volume"
	// On the Pod or VirtualMachine: the JSON of the spec rendered from the template when it was
	// created or last started, so it can be diffed against what the template renders now. The
	// integration app reads this annotation to show the rendered workload differences.
	RenderedSpecAnnotation = "agentplane.allegedly.works/rendered-spec"

	templateIndex = "spec.template"
	identityIndex = "spec.identity"
	// Indexes Events by the UID of the object they are about.
	eventObjectUID = "involvedObject.uid"
	// How long a failed or unfinished quiesce is left alone before the idempotent Quiesce call is
	// repeated. Environment Runtime facts enqueue the Sandbox on progress; this deadline recovers a
	// lost event or a stuck Runtime without polling.
	quiesceDeadline = time.Minute
	// How long after an observation heartbeat timeout an Environment Runtime still counts as connected.
	// Lifecycle decisions require fresh state throughout this status grace.
	runtimeDisconnectGrace = time.Minute
)

// Reconciler converges one Sandbox at a time: its state PVC, its Pod or VirtualMachine, and its
// Running condition.
//
// +kubebuilder:object:generate=false
type Reconciler struct {
	client.Client
	// Uncached reads establish ownership even when a child lacks the cache's label.
	Objects client.Reader
	// Namespace holds the Sandboxes this controller owns; its Role grants nothing outside it.
	Namespace string
	// Whether the cluster serves KubeVirt's API. Without it VM Sandboxes stay unready and Pod
	// Sandboxes are unaffected.
	KubeVirt bool
	// Seals a Sandbox's Sessions through its Environment Runtime before it stops or is deleted.
	Quiescer Quiescer
	States   *RuntimeStates
	// Requests each incarnation's WorkloadCredential, which the Policy Controller issues.
	Credentials requester.Requester
	// Identities supplies whole Identity observations through PolicyService; required.
	Identities *identitycache.Cache
	// Claims holds the claim of each Sandbox on the Identity it names; required, and Disabled makes no claim.
	Claims *sandboxclaims.Owner
	// The current time, for observation freshness and idle timers.
	Now func() time.Time
	// FirecrackerStatus reads the launcher supervisor through the Kubernetes Pod proxy.
	FirecrackerStatus FirecrackerStatusReader
	// Suspender closes Runtime admission without sealing RAM-preserved Sessions.
	Suspender RuntimeSuspender
	// Rows, when set, holds the Sandbox records: Client is Rows, Objects reads Sandboxes from its rows, and each
	// Sandbox custom resource is the record's anchor (anchor.go). It needs Namespace.
	Rows *recordstore.Client

	idle idleTimers
}

// StateVolumeName is the Sandbox's state PVC.
func StateVolumeName(sandbox string) string { return sandbox + "-state" }

// WorkspaceVolumeName is the Sandbox's retained workspace PVC.
func WorkspaceVolumeName(sandbox string) string { return sandbox + "-workspace" }

// unready is why the Sandbox cannot run; its reason and message go on the Running condition.
//
// +kubebuilder:object:generate=false
type unready struct {
	reason, message string
	// The stage of stopping the workload this wait is, if any; readers see it as `status.stopStage`.
	stage sandboxapi.StopStage
	// Nonzero where no watch event will end the wait.
	retryAfter time.Duration
}

func (u *unready) retryAfterOrZero() time.Duration {
	if u == nil {
		return 0
	}
	return u.retryAfter
}

// workload is what runs the Sandbox, or ran it: its Pod, or its VirtualMachine with the VMI and
// virt-launcher Pod of the VM's current run. A start deletes the other kind's first, so only one
// kind is there unless someone else made it.
//
// +kubebuilder:object:generate=false
type workload struct {
	pod      *corev1.Pod
	vm       *kubevirtv1.VirtualMachine
	vmi      *kubevirtv1.VirtualMachineInstance
	launcher *corev1.Pod
	// credential is the one the current or next incarnation runs with, once issued.
	credential                  requester.Issued
	credentialBinding           *sandboxapi.RunnerCredential
	runtimeIncarnationPublished bool
}

// incarnation is the Pod the Environment Runtime runs in, if any.
func (w workload) incarnation() *corev1.Pod {
	if w.pod != nil {
		return w.pod
	}
	return w.launcher
}

func previouslyPublishedRuntimeIncarnation(sandbox *sandboxapi.Sandbox, w workload) bool {
	incarnation := w.incarnation()
	previous := sandbox.Status.Incarnation
	return incarnation != nil && incarnation.UID != "" && previous != nil &&
		previous.Name == incarnation.Name && previous.UID == string(incarnation.UID)
}

func (r *Reconciler) Reconcile(ctx context.Context, req reconcile.Request) (ctrl.Result, error) {
	var sandbox sandboxapi.Sandbox
	if err := r.Get(ctx, req.NamespacedName, &sandbox); err != nil {
		r.idle.forget(req.NamespacedName)
		if apierrors.IsNotFound(err) {
			if r.Rows != nil {
				if err := r.Rows.RemoveAnchor(ctx, req.NamespacedName); err != nil {
					return ctrl.Result{}, err
				}
			}
			r.States.Forget(req.NamespacedName)
			// The finalizer is off and the Sandbox is gone: only now does its claim go, because a deleted Sandbox
			// that must run once more to seal needs its Identity until then.
			return ctrl.Result{}, r.Claims.Drop(ctx, req.NamespacedName)
		}
		return ctrl.Result{}, err
	}
	if r.Rows != nil {
		if wrote, err := r.followAnchor(ctx, &sandbox); err != nil || wrote {
			return ctrl.Result{}, err
		}
	}
	w, err := r.workload(ctx, &sandbox)
	if err != nil {
		return ctrl.Result{}, err
	}
	r.trackRuntime(&sandbox, w)
	if !sandbox.DeletionTimestamp.IsZero() {
		r.idle.forget(req.NamespacedName)
		if !controllerutil.ContainsFinalizer(&sandbox, StateVolumeFinalizer) {
			return ctrl.Result{}, nil
		}
		w, blocked, err := r.finalize(ctx, &sandbox, w)
		if err != nil || blocked == nil {
			return ctrl.Result{}, err
		}
		return r.updateStatus(ctx, &sandbox, w, blocked, nil)
	}
	if controllerutil.AddFinalizer(&sandbox, StateVolumeFinalizer) {
		if err := r.Update(ctx, &sandbox); err != nil {
			return ctrl.Result{}, err
		}
	}
	priorFirecrackerPod := sandbox.Status.Incarnation != nil ||
		(sandbox.Status.RunnerCredential != nil && sandbox.Status.RunnerCredential.PodUID != "")
	if w.pod == nil && priorFirecrackerPod && sandbox.Status.Volumes != nil &&
		sandbox.Status.Volumes.State != nil && sandbox.Status.Volumes.State.Layout.Type == sandboxapi.RawDiskImage {
		return r.updateStatus(ctx, &sandbox, w, &unready{reason: "FirecrackerLauncherLost", message: "launcher Pod is missing; preserving the checkpoint for operator recovery", retryAfter: 5 * time.Second}, nil)
	}
	// Nothing may start without a live Identity, so nothing needs a credential.
	identityGate, err := r.identityGate(ctx, &sandbox, w)
	if err != nil {
		return ctrl.Result{}, err
	}
	w, credentialGate, err := r.ensureRuntimeCredential(ctx, &sandbox, w, sandboxRunning(&sandbox) && identityGate == nil)
	if err != nil {
		return ctrl.Result{}, err
	}
	r.trackRuntime(&sandbox, w)
	blocked, err := r.ensureStateVolume(ctx, &sandbox)
	if err != nil {
		return ctrl.Result{}, err
	}
	gate := credentialGate
	if identityGate != nil {
		gate = identityGate
	}
	if launchGate, err := r.ensureLaunch(ctx, &sandbox); err != nil {
		return ctrl.Result{}, err
	} else if gate == nil {
		gate = launchGate
	}
	var idle idleCheck
	if blocked == nil && sandboxRunning(&sandbox) && !sandboxQuiescing(&sandbox) {
		if idle, err = r.suspendIfIdle(ctx, &sandbox, w); err != nil {
			return ctrl.Result{}, err
		}
	}
	if blocked == nil && (idle.lameduck || !sandboxRunning(&sandbox) || sandboxQuiescing(&sandbox)) && !isFirecrackerPod(w.pod) {
		if blocked, err = r.quiesceBeforeStop(ctx, &sandbox, w); err != nil {
			return ctrl.Result{}, err
		}
	}
	if blocked == nil && isFirecrackerPod(w.pod) {
		blocked, err = r.convergeFirecracker(ctx, &sandbox, w.pod, sandboxRunning(&sandbox))
		if err != nil {
			return ctrl.Result{}, err
		}
	}
	if blocked == nil && !isFirecrackerPod(w.pod) {
		if w, blocked, err = r.converge(ctx, &sandbox, w, sandboxRunning(&sandbox), gate); err != nil {
			return ctrl.Result{}, err
		}
	}
	statusBlocked := blocked
	if statusBlocked == nil {
		statusBlocked = credentialGate
	}
	result, err := r.updateStatus(ctx, &sandbox, w, statusBlocked, idle.suspendAt)
	result.RequeueAfter = earliest(result.RequeueAfter, idle.recheck)
	return result, err
}

func (r *Reconciler) workload(ctx context.Context, sandbox *sandboxapi.Sandbox) (workload, error) {
	var w workload
	var err error
	if w.pod, err = r.pod(ctx, sandbox); err != nil {
		return w, err
	}
	if !r.KubeVirt {
		return w, nil
	}
	if w.vm, err = r.vm(ctx, sandbox); err != nil {
		return w, err
	}
	if w.vmi, err = r.vmi(ctx, sandbox); err != nil {
		return w, err
	}
	if w.launcher, err = r.launcher(ctx, sandbox, w.vmi); err != nil {
		return w, err
	}
	return w, nil
}

// pod is the Sandbox's Pod, or nil; a same-name Pod it does not control is not its.
func (r *Reconciler) pod(ctx context.Context, sandbox *sandboxapi.Sandbox) (*corev1.Pod, error) {
	var pod corev1.Pod
	if err := r.Get(ctx, client.ObjectKeyFromObject(sandbox), &pod); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	if !metav1.IsControlledBy(&pod, sandbox) {
		return nil, nil
	}
	return &pod, nil
}

// finalize seals the Sandbox's Sessions, then tears its workload and volumes down, then lets the
// Sandbox go. Each step's watch event runs the next. It returns why
// the Sandbox is still there, or nil once the finalizer is removed.
func (r *Reconciler) finalize(ctx context.Context, sandbox *sandboxapi.Sandbox, w workload) (workload, *unready, error) {
	if w.pod == nil && !sandboxSessionsQuiesced(sandbox) && sandbox.Status.Volumes != nil && sandbox.Status.Volumes.State != nil &&
		sandbox.Status.Volumes.State.Layout.Type == sandboxapi.RawDiskImage &&
		(sandbox.Status.Incarnation != nil || (sandbox.Status.RunnerCredential != nil && sandbox.Status.RunnerCredential.PodUID != "")) {
		return w, &unready{reason: "FirecrackerLauncherLost", message: "launcher Pod is missing; preserving checkpoint during deletion", retryAfter: 5 * time.Second}, nil
	}
	pvc, err := r.stateVolume(ctx, sandbox)
	if err != nil {
		return w, nil, err
	}
	own := pvc != nil && metav1.IsControlledBy(pvc, sandbox)
	// Without an owned state PVC the Sandbox never had an Environment Runtime. A retained published
	// incarnation still needs sealing even when its Pod disappeared before deletion.
	needsQuiesce := own && !sandboxSessionsQuiesced(sandbox)
	var runtimeUID string
	if needsQuiesce {
		runtimeUID = unquiescedRuntime(sandbox)
		needsQuiesce = runtimeUID != ""
	}
	if needsQuiesce {
		// Only a running Environment Runtime seals, so a stopped Sandbox runs once more; the Runner Gateway
		// refuses every new Session and command for a deleting Sandbox.
		w, credentialGate, err := r.ensureRuntimeCredential(ctx, sandbox, w, true)
		if err != nil {
			return w, nil, err
		}
		if isFirecrackerPod(w.pod) {
			if credentialGate != nil {
				return w, credentialGate, nil
			}
			ready, err := r.convergeFirecracker(ctx, sandbox, w.pod, true)
			if err != nil || ready != nil {
				return w, ready, err
			}
			if ready := r.firecrackerQuiesceReady(sandbox, w.pod); ready != nil {
				return w, ready, nil
			}
		}
		w, blocked, err := r.converge(ctx, sandbox, w, true, credentialGate)
		if err != nil || blocked != nil {
			return w, blocked, err
		}
		if pod := w.incarnation(); pod != nil && string(pod.UID) != runtimeUID {
			if !w.runtimeIncarnationPublished && credentialGate != nil {
				return w, credentialGate, nil
			}
			// Publish the accepted replacement route before issuing a call fenced to it.
			// The Gateway must never receive an old incarnation's Quiesce for this Pod.
			return w, &unready{reason: "Starting", message: "publishing the replacement incarnation before quiescing", retryAfter: time.Second}, nil
		}
		blocked, err = r.quiesce(ctx, sandbox, runtimeUID)
		if err != nil || blocked == nil {
			return w, blocked, err
		}
		if blocked.retryAfter == 0 {
			meta.SetStatusCondition(&sandbox.Status.Conditions, metav1.Condition{
				Type: sandboxapi.ConditionQuiesced, Status: metav1.ConditionTrue, Reason: "Quiesced", Message: blocked.message, ObservedGeneration: sandbox.Generation,
			})
		}
		return w, blocked, nil
	}
	if blocked, err := r.teardown(ctx, sandbox, w); err != nil || blocked != nil {
		return w, blocked, err
	}
	if r.Rows != nil {
		if err := r.releaseAnchor(ctx, sandbox); err != nil {
			return w, nil, err
		}
	}
	// The WorkloadCredential, its Certificates and their Secrets go with the Sandbox.
	controllerutil.RemoveFinalizer(sandbox, StateVolumeFinalizer)
	return w, nil, r.Update(ctx, sandbox)
}

// unquiescedRuntime conservatively seals a published incarnation after takeover.
// Losing controller memory cannot establish that an Environment Runtime never admitted work.
func unquiescedRuntime(sandbox *sandboxapi.Sandbox) string {
	if sandbox.Status.Incarnation == nil {
		return ""
	}
	runtimeUID := sandbox.Status.Incarnation.UID
	if sandboxQuiescedIncarnation(sandbox, runtimeUID) {
		return ""
	}
	return runtimeUID
}

func (r *Reconciler) trackRuntime(sandbox *sandboxapi.Sandbox, w workload) {
	if r.States == nil {
		return
	}
	pod := w.incarnation()
	if !previouslyPublishedRuntimeIncarnation(sandbox, w) || (isFirecrackerPod(pod) && pod.Annotations[FirecrackerRunningAnnotation] != "true") {
		pod = nil
	}
	credentialID := ""
	if pod != nil {
		credentialID = pod.Labels[sandboxapi.EnvironmentRuntimeCredentialMetadataKey]
	}
	if w.vmi != nil {
		credentialID = w.vmi.Labels[sandboxapi.EnvironmentRuntimeCredentialMetadataKey]
	}
	r.States.Track(sandbox, pod, credentialID)
}

// quiesceBeforeStop holds a Sandbox that is to stop while its current Environment Runtime has
// Sessions to seal. Published incarnations remain subject to sealing after takeover.
func (r *Reconciler) quiesceBeforeStop(ctx context.Context, sandbox *sandboxapi.Sandbox, w workload) (*unready, error) {
	pod := w.incarnation()
	if pod == nil {
		return nil, nil
	}
	runtimeUID := unquiescedRuntime(sandbox)
	if runtimeUID == "" || runtimeUID != string(pod.UID) {
		return nil, nil
	}
	if pod == w.launcher && pod.Spec.NodeName == "" {
		// Older controllers could publish an unassigned launcher. Delete that exact
		// version before halting: if the scheduler bound it first, the delete
		// conflicts and the next reconcile must seal it. Kubernetes will not bind
		// a Pod once deletion has begun.
		uid, version := pod.UID, pod.ResourceVersion
		if err := client.IgnoreNotFound(r.Delete(ctx, pod, client.Preconditions{UID: &uid, ResourceVersion: &version})); err != nil {
			return nil, err
		}
		if attempt := sandbox.Status.QuiesceAttempt; attempt != nil && attempt.RunnerPodUID == runtimeUID {
			sandbox.Status.QuiesceAttempt = nil
		}
		return nil, nil
	}
	if !sandboxQuiescing(sandbox) {
		if held := r.holdSuspend(sandbox, runtimeUID); held != nil {
			return held, nil
		}
	}
	return r.quiesce(ctx, sandbox, runtimeUID)
}

// holdSuspend holds a suspend that has not begun quiescing while the incarnation's bootstrap or any
// Session's setup runs, keeping delivery fenced while initialization finishes. The
// Environment Runtime's next fact enqueues the Sandbox, so no retry is set. A delete does not
// come here.
func (r *Reconciler) holdSuspend(sandbox *sandboxapi.Sandbox, runtimeUID string) *unready {
	facts := r.States.Snapshot(sandbox, runtimeUID).Facts
	switch {
	case facts.Bootstrap == BootstrapRunning:
		return &unready{reason: "SuspendPending", message: "the Sandbox's bootstrap is running; the suspend waits for it"}
	case facts.SetupsRunning:
		return &unready{reason: "SuspendPending", message: "a Session's setup is running; the suspend waits for it"}
	}
	return nil
}

// quiesce asks the Environment Runtime in the Pod with this UID to seal every Session and, once the
// ingress acknowledges each seal, records it on the Sandbox's status for the caller to write. The returned
// unready always says why the Sandbox is still held and has no retryAfter once the seal is recorded.
// Before each call, the controller persists its attempt time so watch events and restarts cannot
// bypass the one-minute retry deadline.
//
// A Runtime that reports `Quiesced` on its direct state stream is recorded without another call. Other
// stage reports enqueue the Sandbox; the persisted deadline throttles calls while a stage is absent
// or stalled.
func (r *Reconciler) quiesce(ctx context.Context, sandbox *sandboxapi.Sandbox, runtimeUID string) (*unready, error) {
	snapshot := r.States.Snapshot(sandbox, runtimeUID)
	facts := snapshot.Facts
	if snapshot.fresh(r.Now()) && facts.Stage == QuiesceQuiesced {
		sandbox.Status.QuiescedIncarnation = &runtimeUID
		sandbox.Status.QuiesceAttempt = nil
		return &unready{reason: "Quiescing", stage: sandboxapi.StopStageQuiescing, message: "the Environment Runtime has quiesced every Session"}, nil
	}
	if attempt := sandbox.Status.QuiesceAttempt; attempt != nil && attempt.RunnerPodUID == runtimeUID {
		if remaining := attempt.AttemptedAt.Add(quiesceDeadline).Sub(r.Now()); remaining > 0 {
			return &unready{reason: "Quiescing", stage: sandboxapi.StopStageQuiescing, message: "waiting to retry Environment Runtime quiescence", retryAfter: remaining}, nil
		}
	}
	sandbox.Status.QuiesceAttempt = &sandboxapi.QuiesceAttempt{RunnerPodUID: runtimeUID, AttemptedAt: metav1.NewTime(r.Now())}
	// Publish the control-call phase with its durable attempt. A prior SuspendPending status has
	// no stop stage, and the Gateway must be able to route this Quiesce before outer status update.
	sandbox.Status.OperatingMode = sandboxOperatingMode(sandbox)
	sandbox.Status.SuspendedBy, sandbox.Status.SuspendedAtWakeGeneration = sandboxSuspension(sandbox)
	sandbox.Status.StopStage = sandboxapi.StopStageQuiescing
	if err := r.Status().Update(ctx, sandbox); err != nil {
		return nil, fmt.Errorf("recording quiesce attempt for %s: %w", sandbox.Name, err)
	}
	result, err := r.Quiescer.Quiesce(ctx, sandbox, nil)
	if err != nil {
		return &unready{reason: "Quiescing", stage: sandboxapi.StopStageQuiescing, message: err.Error(), retryAfter: quiesceDeadline}, nil
	}
	if result.Quiescing {
		return &unready{reason: "Quiescing", stage: sandboxapi.StopStageQuiescing, message: "the Environment Runtime has not finished quiescing", retryAfter: quiesceDeadline}, nil
	}
	sandbox.Status.QuiescedIncarnation = &runtimeUID
	sandbox.Status.QuiesceAttempt = nil
	return &unready{reason: "Quiescing", stage: sandboxapi.StopStageQuiescing, message: "the Environment Runtime has quiesced every Session"}, nil
}

// deleteIfLive deletes obj, that very object, unless its deletion has begun.
func (r *Reconciler) deleteIfLive(ctx context.Context, obj client.Object) error {
	if !obj.GetDeletionTimestamp().IsZero() {
		return nil
	}
	uid := obj.GetUID()
	return client.IgnoreNotFound(r.Delete(ctx, obj, client.Preconditions{UID: &uid}))
}

func (r *Reconciler) stateVolume(ctx context.Context, sandbox *sandboxapi.Sandbox) (*corev1.PersistentVolumeClaim, error) {
	return r.claim(ctx, sandbox, StateVolumeName(sandbox.Name))
}

// claim is the PVC of that name in the Sandbox's namespace, or nil.
func (r *Reconciler) claim(ctx context.Context, sandbox *sandboxapi.Sandbox, name string) (*corev1.PersistentVolumeClaim, error) {
	var pvc corev1.PersistentVolumeClaim
	if err := r.Objects.Get(ctx, types.NamespacedName{Namespace: sandbox.Namespace, Name: name}, &pvc); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	return &pvc, nil
}

// claimConflict is why the Sandbox cannot use a PVC of its name: it is another's, or going.
func claimConflict(pvc *corev1.PersistentVolumeClaim, sandbox *sandboxapi.Sandbox, reason string) *unready {
	if metav1.IsControlledBy(pvc, sandbox) && pvc.DeletionTimestamp.IsZero() {
		return nil
	}
	return &unready{reason: reason, message: fmt.Sprintf("PVC %s belongs to another Sandbox or is being deleted", pvc.Name)}
}

func (r *Reconciler) template(ctx context.Context, sandbox *sandboxapi.Sandbox) (*sandboxapi.SandboxTemplate, *unready, error) {
	var template sandboxapi.SandboxTemplate
	key := types.NamespacedName{Namespace: sandbox.Namespace, Name: sandbox.Spec.Template}
	if err := r.Get(ctx, key, &template); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, &unready{reason: "TemplateNotFound", message: fmt.Sprintf("SandboxTemplate %s not found", sandbox.Spec.Template)}, nil
		}
		return nil, nil, err
	}
	count := 0
	for _, set := range []bool{template.Spec.Pod != nil, template.Spec.VM != nil, template.Spec.Firecracker != nil} {
		if set {
			count++
		}
	}
	if count != 1 {
		return nil, &unready{reason: "TemplateInvalid", message: fmt.Sprintf("SandboxTemplate %s must set exactly one of pod, vm and firecracker", template.Name)}, nil
	}
	if blocked := validateStateVolume(&template); blocked != nil {
		return nil, blocked, nil
	}
	if blocked := validateWorkspace(&template); blocked != nil {
		return nil, blocked, nil
	}
	return &template, nil, nil
}

// converge starts a Pod or VM for a Sandbox that is to run and has none, unless gate says why not
// yet, and stops the one of a Sandbox that is not. A running incarnation keeps its kind and spec
// whatever the template now says. It returns the workload the Sandbox now has.
func (r *Reconciler) converge(ctx context.Context, sandbox *sandboxapi.Sandbox, w workload, running bool, gate *unready) (workload, *unready, error) {
	if !running {
		if w.pod != nil {
			if err := r.deleteIfLive(ctx, w.pod); err != nil {
				return w, nil, err
			}
		}
		return w, nil, r.haltVM(ctx, w.vm)
	}
	// Validate retained contents before replacing a sealed/ended incarnation or a halted VM.
	ended := w.pod != nil && (w.pod.Status.Phase == corev1.PodSucceeded || w.pod.Status.Phase == corev1.PodFailed)
	sealed := w.incarnation() != nil && sandboxQuiescedIncarnation(sandbox, string(w.incarnation().UID))
	if gate != nil && (sealed || ended) {
		return w, gate, nil
	}
	if w.pod == nil && (sandbox.Status.Incarnation != nil ||
		(sandbox.Status.RunnerCredential != nil && sandbox.Status.RunnerCredential.PodUID != "")) {
		// A lost launcher may have a checkpoint on its PVC. Cold booting another Pod would
		// discard that execution and risk duplicate external effects.
		current, blocked, err := r.template(ctx, sandbox)
		if err != nil || blocked != nil {
			return w, blocked, err
		}
		if current.Spec.Firecracker != nil {
			return w, &unready{reason: "FirecrackerLauncherLost", message: "launcher Pod is missing; preserving the checkpoint for operator recovery"}, nil
		}
	}
	var template *sandboxapi.SandboxTemplate
	if gate == nil && (sealed || ended || (w.pod == nil && !runtimecredentials.VMRunning(w.vm) && w.vmi == nil)) {
		var blocked *unready
		var err error
		template, blocked, err = r.template(ctx, sandbox)
		if template == nil {
			return w, blocked, err
		}
		if blocked, err := r.ensureWorkspaceVolume(ctx, sandbox, template); blocked != nil || err != nil {
			return w, blocked, err
		}
	}
	// An Environment Runtime that sealed its Sessions takes no new ones, so a Sandbox resumed meanwhile starts anew.
	if pod := w.incarnation(); pod != nil && sandboxQuiescedIncarnation(sandbox, string(pod.UID)) {
		if err := r.deleteIfLive(ctx, pod); err != nil {
			return w, nil, err
		}
		return w, &unready{reason: "Starting", message: fmt.Sprintf("Pod %s is sealed and is being replaced", pod.Name)}, nil
	}
	if w.pod != nil {
		// An ended incarnation goes too, so a running Sandbox gets a new one. A Pod still terminating
		// keeps its name; the next one starts after its deletion event.
		if w.pod.Status.Phase == corev1.PodSucceeded || w.pod.Status.Phase == corev1.PodFailed {
			if err := r.deleteIfLive(ctx, w.pod); err != nil {
				return w, nil, err
			}
		}
		return w, nil, nil
	}
	// KubeVirt replaces a running VM's VMI that ends. A stopped VM's last VMI still stopping, or a VM
	// being deleted, holds the next start until its deletion event.
	if (w.vm != nil && (runtimecredentials.VMRunning(w.vm) || !w.vm.DeletionTimestamp.IsZero())) || w.vmi != nil {
		return w, nil, nil
	}
	if gate != nil {
		return w, gate, nil
	}
	// Render the same snapshot whose layout and binding passed the precheck.
	if template.Spec.VM != nil {
		if !r.KubeVirt {
			return w, &unready{reason: "KubeVirtMissing", message: "the cluster does not serve KubeVirt's API, so a VM Sandbox cannot run"}, nil
		}
		return r.startVM(ctx, sandbox, w, template)
	}
	if w.vm != nil {
		if len(w.vm.Spec.DataVolumeTemplates) != 0 || slices.ContainsFunc(w.vm.Spec.Template.Spec.Volumes, func(v kubevirtv1.Volume) bool { return v.DataVolume != nil }) {
			return w, layoutMismatch("a Pod transition cannot discard the retained VM's DataVolume disks"), nil
		}
		if err := r.deleteIfLive(ctx, w.vm); err != nil {
			return w, nil, err
		}
		return w, &unready{reason: "Starting", message: fmt.Sprintf("VM %s is being deleted for the Pod template", w.vm.Name)}, nil
	}
	if !runtimecredentials.ValidID(w.credential.ID) {
		return w, &unready{reason: "RunnerCredentialMissing", message: "no Environment Runtime credential is issued for the next Pod"}, nil
	}
	pod, blocked := render(sandbox, template, w.credential)
	if blocked != nil {
		return w, blocked, nil
	}
	if err := controllerutil.SetControllerReference(sandbox, pod, r.Scheme()); err != nil {
		return w, nil, err
	}
	if err := r.Create(ctx, pod); err != nil {
		if apierrors.IsAlreadyExists(err) {
			// A Pod this Sandbox does not control holds the name.
			return w, &unready{reason: "PodConflict", message: fmt.Sprintf("Pod %s exists and is not this Sandbox's", pod.Name)}, nil
		}
		return w, nil, err
	}
	w.pod = pod
	bound := runtimecredentials.Binding(sandbox)
	bound.Kind, bound.PodUID = sandboxapi.RunnerCredentialKindPod, string(pod.UID)
	w.credentialBinding = &bound
	if isFirecrackerPod(pod) {
		// Reconcile and finalize's FirecrackerLauncherLost guards need the created Pod UID
		// before any credential request or final status conflict can hide a lost launcher.
		sandbox.Status.RunnerCredential = &bound
		if err := r.Status().Update(ctx, sandbox); err != nil {
			return w, nil, err
		}
	}
	// Bind the record at once: the first binding after its fresh ID accepts that ID.
	requests, err := r.runtimeCredentialRequests(ctx, sandbox)
	if err != nil {
		return w, nil, err
	}
	_, _, _, err = requests.RequestIncarnation(ctx, sandbox, requester.Pod{Name: pod.Name, UID: pod.UID})
	return w, nil, err
}

// renderedSpec is the annotation value for a rendered Pod or VM spec.
func renderedSpec(spec any) string {
	encoded, err := json.Marshal(spec)
	if err != nil {
		panic(err) // A rendered spec always marshals.
	}
	return string(encoded)
}

// render is the template's Pod for this Sandbox, with the state volume filled in. It runs as the
// namespace's default account with no ServiceAccount token mounted: the template's own projections,
// such as its egress sidecar's, are all it gets.
func render(sandbox *sandboxapi.Sandbox, template *sandboxapi.SandboxTemplate, credential requester.Issued) (*corev1.Pod, *unready) {
	if blocked := validateStateVolume(template); blocked != nil {
		return nil, blocked
	}
	if blocked := validateWorkspace(template); blocked != nil {
		return nil, blocked
	}
	var podTemplate *corev1.PodTemplateSpec
	if template.Spec.Firecracker != nil {
		podTemplate = &template.Spec.Firecracker.Pod
	} else {
		podTemplate = template.Spec.Pod
	}
	spec := podTemplate.Spec.DeepCopy()
	volume := template.Spec.StateVolume.Name
	if slices.ContainsFunc(spec.Volumes, func(v corev1.Volume) bool { return v.Name == volume }) {
		return nil, &unready{reason: "TemplateInvalid", message: fmt.Sprintf("SandboxTemplate %s defines the state volume %s itself", template.Name, volume)}
	}
	// A Sandbox acts as its Identity through its WorkloadCredential, never a ServiceAccount token.
	spec.ServiceAccountName, spec.AutomountServiceAccountToken = "default", new(false)
	if blocked := withLaunch(sandbox, template, spec); blocked != nil {
		return nil, blocked
	}
	if blocked := withEnvironmentRuntimeTLS(template, spec, credential.SecretName); blocked != nil {
		return nil, blocked
	}
	if template.Spec.Firecracker != nil {
		if blocked := withFirecracker(sandbox, template, spec); blocked != nil {
			return nil, blocked
		}
	}
	spec.Volumes = append(spec.Volumes, corev1.Volume{
		Name: volume,
		VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
			ClaimName: StateVolumeName(sandbox.Name),
		}},
	})
	if workspace := template.Spec.WorkspaceVolume; workspace != nil {
		spec.Volumes = append(spec.Volumes, corev1.Volume{
			Name: workspace.Name,
			VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
				ClaimName: WorkspaceVolumeName(sandbox.Name),
			}},
		})
	}
	annotations := maps.Clone(podTemplate.Annotations)
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[RenderedSpecAnnotation] = renderedSpec(spec)
	labels := withSandboxLabels(podTemplate.Labels, sandbox)
	if template.Spec.Firecracker != nil {
		annotations[FirecrackerRunningAnnotation] = "true"
		labels[EnvironmentBackendLabel] = "firecracker"
	}
	labels[sandboxapi.EnvironmentRuntimeCredentialMetadataKey] = credential.ID
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:        sandbox.Name,
			Namespace:   sandbox.Namespace,
			Labels:      labels,
			Annotations: annotations,
		},
		Spec: *spec,
	}, nil
}

// sandboxLabels label an object made for the Sandbox: its name maps the object's events back to the Sandbox, and its
// UID finds the object for teardown.
func sandboxLabels(sandbox *sandboxapi.Sandbox) map[string]string {
	return map[string]string{sandboxapi.SandboxLabel: sandbox.Name, sandboxapi.SandboxUIDLabel: string(sandbox.UID)}
}

func withSandboxLabels(labels map[string]string, sandbox *sandboxapi.Sandbox) map[string]string {
	labels = maps.Clone(labels)
	if labels == nil {
		labels = map[string]string{}
	}
	maps.Copy(labels, sandboxLabels(sandbox))
	return labels
}

func (r *Reconciler) updateStatus(ctx context.Context, sandbox *sandboxapi.Sandbox, w workload, blocked *unready, idleSuspendAt *metav1.Time) (ctrl.Result, error) {
	status := sandbox.Status.DeepCopy()
	if w.credentialBinding != nil {
		status.RunnerCredential = w.credentialBinding
	}
	status.IdleSuspendAt = nil
	status.IdleSuspendBlockers = nil
	if blocked == nil && idleSuspendAt != nil {
		status.IdleSuspendAt = idleSuspendAt.DeepCopy()
	}
	status.Incarnation = nil
	status.OperatingMode = sandboxOperatingMode(sandbox)
	status.SuspendedBy, status.SuspendedAtWakeGeneration = sandboxSuspension(sandbox)
	incarnation := w.incarnation()
	if !w.runtimeIncarnationPublished {
		incarnation = nil
	}
	if incarnation != nil {
		status.Incarnation = &sandboxapi.Incarnation{Name: incarnation.Name, UID: string(incarnation.UID)}
	} else if sandbox.Status.Incarnation != nil && !sandboxQuiescedIncarnation(sandbox, sandbox.Status.Incarnation.UID) {
		// Keep the last unsealed published UID when its Pod is gone. A later delete
		// must recover the retained journals rather than infer an empty history.
		status.Incarnation = sandbox.Status.Incarnation
	} else if blocked != nil && blocked.reason == "FirecrackerLauncherLost" {
		status.Incarnation = sandbox.Status.Incarnation
	}
	condition := metav1.Condition{Type: sandboxapi.ConditionRunning, Status: metav1.ConditionFalse, ObservedGeneration: sandbox.Generation}
	status.StopStage = ""
	switch {
	case blocked != nil:
		condition.Reason, condition.Message = blocked.reason, blocked.message
		status.StopStage = blocked.stage
	case w.pod != nil:
		podCondition(&condition, sandbox, w.pod, func() *corev1.Event { return r.latestPodEvent(ctx, w.pod) })
	case w.vmi != nil || (w.vm != nil && runtimecredentials.VMRunning(w.vm)):
		vmCondition(&condition, sandbox, w)
	case sandboxRunning(sandbox):
		condition.Reason, condition.Message = "Starting", "no Pod or VM is created yet"
	case w.vm != nil:
		condition.Reason, condition.Message = "Stopped", fmt.Sprintf("VM %s is halted; its disks and the state PVC are kept", w.vm.Name)
		status.StopStage = sandboxapi.StopStageStopped
	default:
		condition.Reason, condition.Message = "Stopped", "no Pod; the state PVC is kept"
		status.StopStage = sandboxapi.StopStageStopped
	}
	meta.SetStatusCondition(&status.Conditions, condition)
	workloadReady := workloadReadyCondition(sandbox, condition, incarnation)
	meta.SetStatusCondition(&status.Conditions, workloadReady)
	ready := workloadReady
	var snapshot RuntimeSnapshot
	if incarnation != nil {
		snapshot = r.States.Snapshot(sandbox, string(incarnation.UID))
	}
	connected, recheck := runtimeConnectedCondition(sandbox, workloadReady, snapshot, r.Now())
	meta.SetStatusCondition(&status.Conditions, connected)
	if sandbox.Spec.IdleSuspendAfter != nil && snapshot.fresh(r.Now()) {
		status.IdleSuspendBlockers = snapshot.Facts.AutosuspendBlockers
	}
	bootstrapped := runtimeBootstrappedCondition(sandbox, incarnation, snapshot)
	meta.SetStatusCondition(&status.Conditions, bootstrapped)
	if workloadReady.Status == metav1.ConditionTrue {
		ready = connected
		if connected.Status == metav1.ConditionTrue && bootstrapped.Status != metav1.ConditionTrue {
			ready = bootstrapped
		}
	}
	ready.Type = sandboxapi.ConditionReady
	meta.SetStatusCondition(&status.Conditions, ready)
	result := ctrl.Result{RequeueAfter: earliest(blocked.retryAfterOrZero(), recheck)}
	if equality.Semantic.DeepEqual(status, &sandbox.Status) {
		return result, nil
	}
	sandbox.Status = *status
	return result, r.Status().Update(ctx, sandbox)
}

// earliest is the shorter of two requeue delays, where zero is none.
func earliest(a, b time.Duration) time.Duration {
	if a == 0 || (b != 0 && b < a) {
		return b
	}
	return a
}

// workloadReadyCondition is True only while the Sandbox runs and its incarnation Pod is Ready;
// otherwise it carries the reason `running` gives, or `PodNotReady` when everything runs but the Pod
// is not Ready.
func workloadReadyCondition(sandbox *sandboxapi.Sandbox, running metav1.Condition, incarnation *corev1.Pod) metav1.Condition {
	condition := metav1.Condition{Type: sandboxapi.ConditionWorkloadReady, Status: metav1.ConditionFalse, ObservedGeneration: sandbox.Generation, Reason: running.Reason, Message: running.Message}
	if running.Status != metav1.ConditionTrue {
		return condition
	}
	if incarnation == nil {
		condition.Reason, condition.Message = "IncarnationUnpublished", "the Environment Runtime incarnation has not been accepted"
		return condition
	}
	if podReady(incarnation) {
		condition.Status, condition.Reason = metav1.ConditionTrue, "PodReady"
		condition.Message = fmt.Sprintf("Pod %s is Ready", incarnation.Name)
	} else {
		condition.Reason, condition.Message = "PodNotReady", fmt.Sprintf("Pod %s is running but not Ready", incarnation.Name)
	}
	return condition
}

// runtimeConnectedCondition uses local receive time, with grace for brief observation outages.
func runtimeConnectedCondition(sandbox *sandboxapi.Sandbox, workload metav1.Condition, snapshot RuntimeSnapshot, now time.Time) (metav1.Condition, time.Duration) {
	condition := metav1.Condition{Type: sandboxapi.ConditionEnvironmentRuntimeConnected, Status: metav1.ConditionFalse, ObservedGeneration: sandbox.Generation}
	if workload.Status != metav1.ConditionTrue {
		condition.Reason, condition.Message = "WorkloadNotReady", "the incarnation is not Ready"
		return condition, 0
	}
	if snapshot.BootID == "" {
		condition.Reason, condition.Message = "NeverConnected", "the Sandbox Controller is waiting for the Runtime's first authenticated state"
		return condition, 0
	}
	remaining := snapshot.LastSeen.Add(runtimeStateTimeout + runtimeDisconnectGrace).Sub(now)
	if remaining > 0 {
		condition.Status, condition.Reason, condition.Message = metav1.ConditionTrue, "Connected", "the Sandbox Controller recently observed this incarnation"
		return condition, remaining
	}
	condition.Reason, condition.Message = "ConnectionLost", "the Sandbox Controller has lost Runtime state observation"
	return condition, 0
}

func runtimeBootstrappedCondition(sandbox *sandboxapi.Sandbox, incarnation *corev1.Pod, snapshot RuntimeSnapshot) metav1.Condition {
	condition := metav1.Condition{Type: sandboxapi.ConditionBootstrapped, Status: metav1.ConditionFalse, ObservedGeneration: sandbox.Generation}
	if sandbox.Spec.Bootstrap == "" {
		condition.Status, condition.Reason, condition.Message = metav1.ConditionTrue, "NoBootstrap", "the Sandbox has no bootstrap"
		return condition
	}
	if incarnation != nil && sandbox.Status.Incarnation != nil && sandbox.Status.Incarnation.UID == string(incarnation.UID) {
		previous := meta.FindStatusCondition(sandbox.Status.Conditions, sandboxapi.ConditionBootstrapped)
		if previous != nil && previous.Reason == "BootstrapFailed" {
			condition.Reason, condition.Message = previous.Reason, previous.Message
			return condition
		}
	}
	facts := snapshot.Facts
	switch facts.Bootstrap {
	case BootstrapNone:
		condition.Status = metav1.ConditionUnknown
		condition.Reason, condition.Message = "BootstrapNotReported", "the Sandbox Controller has not received bootstrap status from the Environment Runtime"
	case BootstrapRunning:
		condition.Reason, condition.Message = "BootstrapRunning", "the bootstrap is running"
	case BootstrapSucceeded:
		condition.Status, condition.Reason, condition.Message = metav1.ConditionTrue, "BootstrapSucceeded", "the bootstrap ran to success"
	case BootstrapFailed:
		condition.Reason, condition.Message = "BootstrapFailed", "the bootstrap failed and never runs again; the Sandbox is to be replaced"
	case BootstrapInterrupted:
		condition.Reason, condition.Message = "BootstrapFailed", "the bootstrap was interrupted and never runs again; the Sandbox is to be replaced"
	}
	return condition
}

func podReady(pod *corev1.Pod) bool {
	return pod != nil && slices.ContainsFunc(pod.Status.Conditions, func(c corev1.PodCondition) bool {
		return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue
	})
}

// podCondition reads the Pod's latest Event only while it starts.
func podCondition(condition *metav1.Condition, sandbox *sandboxapi.Sandbox, pod *corev1.Pod, latest func() *corev1.Event) {
	switch {
	case !pod.DeletionTimestamp.IsZero() || !sandboxRunning(sandbox):
		condition.Reason, condition.Message = "Stopping", fmt.Sprintf("Pod %s is being deleted", pod.Name)
	case pod.Status.Phase == corev1.PodPending || pod.Status.Phase == "":
		if reason, message, scheduled := podSchedulingFailure(pod); scheduled {
			condition.Reason, condition.Message = reason, message
		} else {
			condition.Reason, condition.Message = podStarting(pod, latest())
		}
	case pod.Status.Phase == corev1.PodRunning:
		condition.Status, condition.Reason, condition.Message = metav1.ConditionTrue, "PodRunning", fmt.Sprintf("Pod %s is running", pod.Name)
	default:
		condition.Reason, condition.Message = "PodEnded", fmt.Sprintf("Pod %s ended (%s); a new one replaces it", pod.Name, pod.Status.Phase)
	}
}

// podStarting words what a Pending Pod waits on, from its latest Event. An image pull gets its own
// reason: a large image takes minutes, during which the Pod's status says only ContainerCreating.
func podStarting(pod *corev1.Pod, latest *corev1.Event) (string, string) {
	switch {
	case latest == nil:
		return "Starting", fmt.Sprintf("Pod %s is not running yet", pod.Name)
	case latest.Reason == "Pulling":
		return "PullingImage", fmt.Sprintf("Pod %s: %s, since %s", pod.Name, latest.Message, eventTime(latest).UTC().Format(time.RFC3339))
	default:
		return "Starting", fmt.Sprintf("Pod %s is not running yet; latest event %s: %s", pod.Name, latest.Reason, latest.Message)
	}
}

// latestPodEvent is the newest Event recorded about the Pod, or nil where there is none or it cannot
// be read: the Running condition then says only that the Pod is not running yet.
func (r *Reconciler) latestPodEvent(ctx context.Context, pod *corev1.Pod) *corev1.Event {
	var events corev1.EventList
	if err := r.List(ctx, &events, client.InNamespace(pod.Namespace), client.MatchingFields{eventObjectUID: string(pod.UID)}); err != nil {
		ctrl.LoggerFrom(ctx).Error(err, "reading a starting Pod's Events; its Running condition omits them", "pod", pod.Name)
		return nil
	}
	var latest *corev1.Event
	for i := range events.Items {
		if latest == nil || eventTime(&events.Items[i]).After(eventTime(latest)) {
			latest = &events.Items[i]
		}
	}
	return latest
}

// eventTime is when the Event last happened, whichever of the core and events.k8s.io fields its
// recorder set.
func eventTime(e *corev1.Event) time.Time {
	switch {
	case e.Series != nil:
		return e.Series.LastObservedTime.Time
	case !e.LastTimestamp.IsZero():
		return e.LastTimestamp.Time
	case !e.EventTime.IsZero():
		return e.EventTime.Time
	}
	return e.CreationTimestamp.Time
}

func eventInvolvedUID(obj client.Object) []string {
	return []string{string(obj.(*corev1.Event).InvolvedObject.UID)}
}

func podSchedulingFailure(pod *corev1.Pod) (string, string, bool) {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodScheduled && condition.Status == corev1.ConditionFalse && condition.Reason != "" {
			return condition.Reason, condition.Message, true
		}
	}
	return "", "", false
}

func podHasSchedulingFailure(pod *corev1.Pod) bool {
	_, _, failed := podSchedulingFailure(pod)
	return failed
}

// SetupWithManager wires the watches: each Sandbox, its ConfigMap and WorkloadCredential,
// the Pods, VMIs and state PVC carrying its label, the Events about those Pods, and the templates
// and Identity it names.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &sandboxapi.Sandbox{}, templateIndex, func(obj client.Object) []string {
		return []string{obj.(*sandboxapi.Sandbox).Spec.Template}
	}); err != nil {
		return err
	}
	// A template appearing or changing retries the Sandboxes that name it; one already running is
	// unaffected until its next start.
	byTemplate := r.sandboxesNaming(templateIndex)
	sandboxOfLabel := func(_ context.Context, obj client.Object) []reconcile.Request {
		name, ok := obj.GetLabels()[sandboxapi.SandboxLabel]
		if !ok {
			return nil
		}
		return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: obj.GetNamespace(), Name: name}}}
	}
	bySandboxLabel := handler.EnqueueRequestsFromMapFunc(sandboxOfLabel)
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &corev1.Event{}, eventObjectUID, eventInvolvedUID); err != nil {
		return err
	}
	// A starting Pod's status does not change when its image pull begins; only an Event says so.
	byPodEvent := handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []reconcile.Request {
		involved := obj.(*corev1.Event).InvolvedObject
		var pod corev1.Pod
		if involved.Kind != "Pod" || r.Get(ctx, types.NamespacedName{Namespace: involved.Namespace, Name: involved.Name}, &pod) != nil {
			return nil
		}
		return sandboxOfLabel(ctx, &pod)
	})
	setup := ctrl.NewControllerManagedBy(mgr).
		For(&sandboxapi.Sandbox{}).
		Owns(&corev1.ConfigMap{}).
		// A virt-launcher Pod is its VMI's, not the Sandbox's, so Pods map back by the label.
		Watches(&corev1.Pod{}, bySandboxLabel).
		Watches(&corev1.PersistentVolumeClaim{}, bySandboxLabel).
		Watches(&corev1.Event{}, byPodEvent).
		Watches(&sandboxapi.SandboxTemplate{}, byTemplate)
	if r.States != nil {
		setup = setup.WatchesRawSource(source.Channel(r.States.Events, &handler.EnqueueRequestForObject{}))
	}
	// A starting workload waits for the Policy Controller to issue its WorkloadCredential. The
	// requester reads the record uncached, so this watch only spares the runtimeCredentialRetry wait.
	setup = setup.Owns(&workloadapi.WorkloadCredential{})
	if r.KubeVirt {
		setup = setup.Owns(&kubevirtv1.VirtualMachine{}).Watches(&kubevirtv1.VirtualMachineInstance{}, bySandboxLabel)
	}
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &sandboxapi.Sandbox{}, identityIndex, func(obj client.Object) []string {
		if identity := obj.(*sandboxapi.Sandbox).Spec.Identity; identity != nil {
			return []string{identity.Name}
		}
		return nil
	}); err != nil {
		return err
	}
	// An Identity appearing or going retries the Sandboxes that name it, through the PolicyService view.
	changes := make(chan event.GenericEvent)
	if err := mgr.Add(identityChangeSource{view: r.Identities, objects: r.Client, namespace: r.Namespace, changes: changes}); err != nil {
		return err
	}
	if r.Claims.Enabled() && r.Namespace == "" {
		return errors.New("the Identity claim sync needs the Sandbox namespace")
	}
	if err := mgr.Add(claimSync{reconciler: r}); err != nil {
		return err
	}
	setup = setup.WatchesRawSource(source.Channel(changes, r.sandboxesNaming(identityIndex)))
	if r.Rows != nil {
		if r.Rows.Anchors == nil || r.Namespace == "" {
			return errors.New("Sandbox rows need the anchor reader and the Sandbox namespace")
		}
		// The For watch above follows the anchors, so deleting one reaches its Sandbox.
		setup = setup.WatchesRawSource(r.rowChanges())
	}
	return setup.Complete(r)
}

// identityChangeSource translates one PolicyService cache change into events for every Sandbox
// naming an Identity. The manager owns the source lifetime and cancels it on shutdown.
type identityChangeSource struct {
	view    *identitycache.Cache
	objects client.Reader
	// namespace holds the Sandboxes; empty lists every namespace.
	namespace string
	changes   chan<- event.GenericEvent
}

// Start enqueues every Sandbox once, then after each version of the view. Starting from version 0 means a
// change landing before the first wait is not lost; WaitAfter coalesces bursts, and the view moving for a
// change no Sandbox cares about only costs a requeue. A stale transition and the resync after it are both
// versions, so a start held as IdentityUnknown is retried on recovery.
func (s identityChangeSource) Start(ctx context.Context) error {
	for version := uint64(0); ; {
		snapshot, err := s.view.WaitAfter(ctx, version)
		if err != nil {
			return nil // WaitAfter fails only when ctx ends: the manager is stopping.
		}
		version = snapshot.Version
		var sandboxes sandboxapi.SandboxList
		if err := retry.Do(ctx, sourceListRetry(), func(ctx context.Context) error {
			err := s.objects.List(ctx, &sandboxes, client.InNamespace(s.namespace))
			if err != nil {
				ctrl.LoggerFrom(ctx).Error(err, "listing Sandboxes after an Identity change failed; retrying")
			}
			return retry.RetryableError(err)
		}); err != nil {
			return nil // Every failure is retried, so only ctx ending stops it: the manager is stopping.
		}
		for i := range sandboxes.Items {
			select {
			case s.changes <- event.GenericEvent{Object: &sandboxes.Items[i]}:
			case <-ctx.Done():
				return nil
			}
		}
	}
}

func sourceListRetry() retry.Backoff {
	return retry.WithCappedDuration(30*time.Second, retry.NewExponential(time.Second))
}

// sandboxesNaming enqueues the Sandboxes whose index field names the object.
func (r *Reconciler) sandboxesNaming(index string) handler.EventHandler {
	return handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []reconcile.Request {
		var sandboxes sandboxapi.SandboxList
		if err := r.List(ctx, &sandboxes, client.InNamespace(obj.GetNamespace()), client.MatchingFields{index: obj.GetName()}); err != nil {
			return nil
		}
		var out []reconcile.Request
		for _, s := range sandboxes.Items {
			out = append(out, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&s)})
		}
		return out
	})
}
