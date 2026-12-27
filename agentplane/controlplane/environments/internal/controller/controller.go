package sandboxcontroller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/sethvargo/go-retry"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/kubeobserve"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/runtimecredentials"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

const (
	// On the Pod or VirtualMachine: the JSON of the spec rendered from the template when it was
	// created or last started, so it can be diffed against what the template renders now. The
	// integration app reads this annotation to show the rendered workload differences.
	RenderedSpecAnnotation = "agentplane.allegedly.works/rendered-spec"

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
	Ownership      Ownership
	Workers        int
	RepairInterval time.Duration
	WithWriter     func(context.Context, string, func(context.Context) error) error
	Kube           KubernetesBackend
	// Namespace holds the Sandboxes this controller owns.
	Namespace string
	// Seals a Sandbox's Sessions through its Environment Runtime before it stops or is deleted.
	Quiescer Quiescer
	States   *RuntimeStates
	// Requests and reads each incarnation's registration through PolicyService, whose Policy Controller issues it.
	Credentials requester.Lifecycle
	// RegistrationWatch wakes pending reconciliations when PolicyService reports issuance.
	// The source installs watchPending at startup, before any worker reconciles.
	RegistrationWatch policypb.PolicyServiceClient
	watchPending      func(credentialOwner, time.Duration)
	// Identities supplies whole Identity observations through PolicyService; required.
	Identities *identitycache.Cache
	// Claims holds the claim of each Sandbox on the Identity it names; required, and Disabled makes no claim.
	Claims *environmentclaims.Owner
	// The current time, for observation freshness and idle timers.
	Now func() time.Time
	// Rows holds the Sandbox records (records.go); required, listening, and with Namespace.
	Rows *recordstore.Store
	// Templates holds the templates Sandboxes name; required.
	Templates TemplateRecords

	idle idleTimers
}

// StateVolumeName is the Sandbox's state PVC.
func StateVolumeName(environment string) string { return environment + "-state" }

// RuntimeVolumeName is the Sandbox's Runtime PVC.
func RuntimeVolumeName(environment string) string { return environment + "-runtime" }

// WorkspaceVolumeName is the Sandbox's retained workspace PVC.
func WorkspaceVolumeName(environment string) string { return environment + "-workspace" }

// unready is why the Sandbox cannot run; its reason and message go on the Running condition.
//
// +kubebuilder:object:generate=false
type unready struct {
	reason, message string
	// The stage of stopping the workload this wait is, if any; readers see it as `status.stopStage`.
	stage observedstate.StopStage
	// Fallback when an event is unavailable or lost.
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
	// Use one template snapshot for claim selection and the new incarnation it will serve.
	template *recordstore.Template
	pod      *corev1.Pod
	vm       *kubevirtv1.VirtualMachine
	vmi      *kubevirtv1.VirtualMachineInstance
	launcher *corev1.Pod
	// credential is the one the current or next incarnation runs with, once issued.
	credential                  requester.Issued
	credentialBinding           *environmentapi.RunnerCredential
	runtimeIncarnationPublished bool
}

// incarnation is the Pod the Environment Runtime runs in, if any.
func (w workload) incarnation() *corev1.Pod {
	if w.pod != nil {
		return w.pod
	}
	return w.launcher
}

func previouslyPublishedRuntimeIncarnation(environment *environmentapi.Environment, w workload) bool {
	incarnation := w.incarnation()
	previous := environment.Status.Incarnation
	return incarnation != nil && incarnation.UID != "" && previous != nil &&
		previous.Name == incarnation.Name && previous.UID == string(incarnation.UID)
}

// reconcileOwned runs only after acquiring the current Sandbox observation.
func (r *Reconciler) reconcileOwned(ctx context.Context, environment *environmentapi.Environment) (ctrl.Result, error) {
	if err := r.Kube.recoverCreate(ctx, environment); err != nil {
		if errors.Is(err, errUnconfirmed) {
			unconfirmedCreates.Inc()
			meta.SetStatusCondition(&environment.Status.Conditions, metav1.Condition{
				Type: environmentapi.ConditionRunning, Status: metav1.ConditionUnknown, Reason: "ChildCreateUnconfirmed", Message: err.Error(), ObservedGeneration: environment.Generation,
			})
			return ctrl.Result{}, errors.Join(err, r.Rows.WriteStatus(ctx, environment))
		}
		return ctrl.Result{}, err
	}
	w, err := r.Kube.workload(ctx, environment)
	if err != nil {
		return ctrl.Result{}, err
	}
	r.trackRuntime(environment, w)
	if !environment.DeletionTimestamp.IsZero() {
		r.idle.forget(client.ObjectKeyFromObject(environment))
		w, blocked, err := r.finalize(ctx, environment, w)
		if err != nil || blocked == nil {
			return ctrl.Result{}, err
		}
		return r.updateStatus(ctx, environment, w, blocked, nil)
	}
	if changed, err := r.bindDefaults(ctx, environment); changed || err != nil {
		return ctrl.Result{}, err
	}
	// Nothing may start without a live Identity, so nothing needs a credential.
	identityGate, err := r.identityGate(ctx, environment, w)
	if err != nil {
		return ctrl.Result{}, err
	}
	w, credentialGate, err := r.reconcileComputeCredentials(ctx, environment, w, environmentRunning(environment) && identityGate == nil)
	if err != nil {
		return ctrl.Result{}, err
	}
	r.trackRuntime(environment, w)
	blocked, err := r.ensureStateVolume(ctx, environment, &w)
	if err != nil {
		return ctrl.Result{}, err
	}
	if blocked == nil {
		if blocked, err = r.ensureRuntimeVolume(ctx, environment, &w); err != nil {
			return ctrl.Result{}, err
		}
	}
	gate := credentialGate
	if identityGate != nil {
		gate = identityGate
	}
	if launchGate, err := r.Kube.ensureLaunch(ctx, environment); err != nil {
		return ctrl.Result{}, err
	} else if gate == nil {
		gate = launchGate
	}
	if blocked == nil {
		if blocked, err = r.validateCompute(ctx, environment, w); err != nil {
			return ctrl.Result{}, err
		}
	}
	var idle idleCheck
	if blocked == nil && environmentRunning(environment) && !environmentQuiescing(environment) {
		if idle, err = r.suspendIfIdle(ctx, environment, w); err != nil {
			return ctrl.Result{}, err
		}
	}
	if blocked == nil && (idle.lameduck || !environmentRunning(environment) || environmentQuiescing(environment)) {
		if blocked, err = r.quiesceBeforeStop(ctx, environment, w); err != nil {
			return ctrl.Result{}, err
		}
	}
	if blocked == nil {
		if w, blocked, err = r.reconcileCompute(ctx, environment, w, environmentRunning(environment), gate); err != nil {
			return ctrl.Result{}, err
		}
	}
	statusBlocked := blocked
	if statusBlocked == nil {
		statusBlocked = credentialGate
	}
	result, err := r.updateStatus(ctx, environment, w, statusBlocked, idle.suspendAt)
	result.RequeueAfter = earliest(result.RequeueAfter, idle.recheck)
	return result, err
}

func (r *KubernetesBackend) workload(ctx context.Context, environment *environmentapi.Environment) (workload, error) {
	// A cache miss can reset the credential of a healthy incarnation just
	// as it can authorize teardown. Use the live workload for both decisions.
	observed, err := kubeobserve.Read(ctx, r.uncached, environment, r.kubeVirt)
	return workload{pod: observed.Pod, vm: observed.VM, vmi: observed.VMI, launcher: observed.Launcher}, err
}

// finalize seals the Sandbox's Sessions, then tears its workload and volumes down, then lets the
// Sandbox go. Each step's watch event runs the next. It returns why
// the Sandbox is still there, or nil once its record is released.
func (r *Reconciler) finalize(ctx context.Context, environment *environmentapi.Environment, w workload) (workload, *unready, error) {
	pvc, err := r.Kube.stateVolume(ctx, environment)
	if err != nil {
		return w, nil, err
	}
	own := pvc != nil && ownedBy(pvc, environment)
	if environment.Spec.HarnessStoreUID != "" {
		// A retained store is not labelled as a Sandbox child. A previously
		// published incarnation still has to seal before the reservation is released.
		own = true
	}
	// Without an owned state PVC the Sandbox never had an Environment Runtime. A retained published
	// incarnation still needs sealing even when its Pod disappeared before deletion.
	needsQuiesce := own && !environmentSessionsQuiesced(environment)
	var runtimeUID string
	if needsQuiesce {
		runtimeUID = unquiescedRuntime(environment)
		needsQuiesce = runtimeUID != ""
	}
	if needsQuiesce {
		var blocked *unready
		if environment.Spec.HarnessStoreUID != "" {
			if blocked, err := r.ensureStateVolume(ctx, environment, &w); blocked != nil || err != nil {
				return w, blocked, err
			}
		}
		if blocked, err := r.ensureRuntimeVolume(ctx, environment, &w); blocked != nil || err != nil {
			return w, blocked, err
		}
		// Only a running Environment Runtime seals, so a stopped Sandbox runs once more; the Session Dispatcher
		// refuses every new Session and command for a deleting Sandbox.
		w, credentialGate, err := r.reconcileComputeCredentials(ctx, environment, w, true)
		if err != nil {
			return w, nil, err
		}
		w, blocked, err = r.reconcileCompute(ctx, environment, w, true, credentialGate)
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
		blocked, err = r.quiesce(ctx, environment, w, runtimeUID)
		if err != nil || blocked == nil {
			return w, blocked, err
		}
		if blocked.retryAfter == 0 {
			meta.SetStatusCondition(&environment.Status.Conditions, metav1.Condition{
				Type: environmentapi.ConditionQuiesced, Status: metav1.ConditionTrue, Reason: "Quiesced", Message: blocked.message, ObservedGeneration: environment.Generation,
			})
		}
		return w, blocked, nil
	}
	if blocked, err := r.reconcileComputeRemoval(ctx, environment, w); err != nil || blocked != nil {
		return w, blocked, err
	}
	// Nothing runs as the Sandbox any more. Its registration is revoked, and the Policy Controller
	// collects its Certificates and their Secrets.
	requests, err := r.runtimeCredentialRequests(ctx, environment)
	if err != nil {
		return w, nil, err
	}
	if err := requests.Revoke(ctx, environment); err != nil {
		return w, nil, err
	}
	return w, nil, r.Rows.Remove(ctx, environment)
}

// unquiescedRuntime conservatively seals a published incarnation after takeover.
// Losing controller memory cannot establish that an Environment Runtime never admitted work.
func unquiescedRuntime(environment *environmentapi.Environment) string {
	if environment.Status.Incarnation == nil {
		return ""
	}
	runtimeUID := environment.Status.Incarnation.UID
	if environmentQuiescedIncarnation(environment, runtimeUID) {
		return ""
	}
	return runtimeUID
}

func (r *Reconciler) trackRuntime(environment *environmentapi.Environment, w workload) {
	if r.States == nil {
		return
	}
	pod := w.incarnation()
	if !previouslyPublishedRuntimeIncarnation(environment, w) {
		pod = nil
	}
	credentialID := ""
	if pod != nil {
		credentialID = pod.Labels[environmentapi.EnvironmentRuntimeCredentialMetadataKey]
	}
	if w.vmi != nil {
		credentialID = w.vmi.Labels[environmentapi.EnvironmentRuntimeCredentialMetadataKey]
	}
	r.States.Track(runtimeTarget(environment, pod, credentialID))
}

func runtimeTarget(sb *environmentapi.Environment, pod *corev1.Pod, credentialID string) RuntimeTarget {
	target := RuntimeTarget{Namespace: sb.Namespace, Name: sb.Name, EnvironmentUID: string(sb.UID), CredentialID: credentialID}
	if pod != nil {
		target.IncarnationUID = string(pod.UID)
		target.Address = pod.Status.PodIP
	}
	return target
}

// quiesceBeforeStop holds a Sandbox that is to stop while its current Environment Runtime has
// Sessions to seal. Published incarnations remain subject to sealing after takeover.
func (r *Reconciler) quiesceBeforeStop(ctx context.Context, environment *environmentapi.Environment, w workload) (*unready, error) {
	pod := w.incarnation()
	if pod == nil {
		return nil, nil
	}
	runtimeUID := unquiescedRuntime(environment)
	if runtimeUID == "" || runtimeUID != string(pod.UID) {
		return nil, nil
	}
	if pod == w.launcher && pod.Spec.NodeName == "" {
		// Older controllers could publish an unassigned launcher. Delete that exact
		// version before halting: if the scheduler bound it first, the delete
		// conflicts and the next reconcile must seal it. Kubernetes will not bind
		// a Pod once deletion has begun.
		if err := r.Kube.deleteUnscheduled(ctx, pod); err != nil {
			return nil, err
		}
		if attempt := environment.Status.QuiesceAttempt; attempt != nil && attempt.RunnerPodUID == runtimeUID {
			environment.Status.QuiesceAttempt = nil
		}
		return nil, nil
	}
	if !environmentQuiescing(environment) {
		if held := r.holdSuspend(environment, runtimeUID); held != nil {
			return held, nil
		}
	}
	return r.quiesce(ctx, environment, w, runtimeUID)
}

// holdSuspend keeps delivery fenced until Session setup finishes. The next
// Runtime fact enqueues the Sandbox. Deletion bypasses this check.
func (r *Reconciler) holdSuspend(environment *environmentapi.Environment, runtimeUID string) *unready {
	facts := r.States.Snapshot(environment, runtimeUID).Facts
	if facts.SetupsRunning {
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
func (r *Reconciler) quiesce(ctx context.Context, environment *environmentapi.Environment, w workload, runtimeUID string) (*unready, error) {
	snapshot := r.States.Snapshot(environment, runtimeUID)
	facts := snapshot.Facts
	if snapshot.fresh(r.Now()) && facts.Stage == QuiesceQuiesced {
		environment.Status.QuiescedIncarnation = &runtimeUID
		environment.Status.QuiesceAttempt = nil
		return &unready{reason: "Quiescing", stage: observedstate.StopStageQuiescing, message: "the Environment Runtime has quiesced every Session"}, nil
	}
	if attempt := environment.Status.QuiesceAttempt; attempt != nil && attempt.RunnerPodUID == runtimeUID {
		if remaining := attempt.AttemptedAt.Add(quiesceDeadline).Sub(r.Now()); remaining > 0 {
			return &unready{reason: "Quiescing", stage: observedstate.StopStageQuiescing, message: "waiting to retry Environment Runtime quiescence", retryAfter: remaining}, nil
		}
	}
	// Publish the control-call phase with its durable attempt. A prior SuspendPending status has
	// no stop stage, and the Gateway must be able to route this Quiesce before outer status update.
	environment.Status.OperatingMode = environmentOperatingMode(environment)
	environment.Status.SuspendedBy, environment.Status.SuspendedAtWakeGeneration = environmentSuspension(environment)
	environment.Status.StopStage = observedstate.StopStageQuiescing
	if err := r.recordQuiesce(ctx, environment, w, runtimeUID, snapshot); err != nil {
		return nil, fmt.Errorf("recording quiesce attempt for %s: %w", environment.Name, err)
	}
	result, err := r.sendQuiesce(ctx, environment, nil)
	if err != nil {
		return &unready{reason: "Quiescing", stage: observedstate.StopStageQuiescing, message: err.Error(), retryAfter: quiesceDeadline}, nil
	}
	if result.Quiescing {
		return &unready{reason: "Quiescing", stage: observedstate.StopStageQuiescing, message: "the Environment Runtime has not finished quiescing", retryAfter: quiesceDeadline}, nil
	}
	environment.Status.QuiescedIncarnation = &runtimeUID
	environment.Status.QuiesceAttempt = nil
	return &unready{reason: "Quiescing", stage: observedstate.StopStageQuiescing, message: "the Environment Runtime has quiesced every Session"}, nil
}

// deleteIfLive deletes obj, that very object, unless its deletion has begun.
func (r *KubernetesBackend) deleteIfLive(ctx context.Context, obj client.Object) error {
	if !obj.GetDeletionTimestamp().IsZero() {
		return nil
	}
	uid := obj.GetUID()
	return client.IgnoreNotFound(r.client.Delete(ctx, obj, client.Preconditions{UID: &uid}))
}

func (r *KubernetesBackend) stateVolume(ctx context.Context, environment *environmentapi.Environment) (*corev1.PersistentVolumeClaim, error) {
	return r.claim(ctx, environment, stateClaimName(environment))
}

// claimConflict is why the Sandbox cannot use a PVC of its name: it is another's, or going.
func claimConflict(pvc *corev1.PersistentVolumeClaim, environment *environmentapi.Environment, reason string) *unready {
	if ownedBy(pvc, environment) && pvc.DeletionTimestamp.IsZero() {
		return nil
	}
	return &unready{reason: reason, message: fmt.Sprintf("PVC %s belongs to another Sandbox or is being deleted", pvc.Name)}
}

func (r *Reconciler) template(ctx context.Context, environment *environmentapi.Environment) (*recordstore.Template, *unready, error) {
	if environment.Spec.TemplateUID == "" {
		return nil, &unready{reason: "TemplateNotFound", message: fmt.Sprintf("Sandbox has no recorded UID for template %s", environment.Spec.Template)}, nil
	}
	template, err := r.Templates.TemplateByUID(ctx, environment.Spec.TemplateUID)
	if errors.Is(err, recordstore.ErrTemplateNotFound) {
		return nil, &unready{reason: "TemplateNotFound", message: fmt.Sprintf("template %s (UID %s) not found", environment.Spec.Template, environment.Spec.TemplateUID)}, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if blocked := validTemplate(&template); blocked != nil {
		return nil, blocked, nil
	}
	return &template, nil, nil
}

// validTemplate is the condition a template that cannot start a Sandbox holds it in, or nil.
func validTemplate(template *recordstore.Template) *unready {
	err := templatespec.ValidateTemplateSpec(&template.Spec)
	var layout *templatespec.VolumeLayoutError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &layout):
		return layoutMismatch(layout.Message)
	default:
		return &unready{reason: "TemplateInvalid", message: fmt.Sprintf("template %s: %s", template.Name, err)}
	}
}

// converge starts a Pod or VM for a Sandbox that is to run and has none, unless gate says why not
// yet, and stops the one of a Sandbox that is not. A running incarnation keeps its kind and spec
// whatever the template now says. It returns the workload the Sandbox now has.
func (r *Reconciler) converge(ctx context.Context, environment *environmentapi.Environment, w workload, running bool, gate *unready) (workload, *unready, error) {
	template := w.template
	decide := func() workloadDecision {
		return decideWorkload(environment, w, running, gate, template, r.Kube.kubeVirt)
	}
	d := decide()
	if d.action == loadTemplate {
		var blocked *unready
		var err error
		template, blocked, err = r.template(ctx, environment)
		if blocked != nil || err != nil {
			return w, blocked, err
		}
		d = decide()
	}
	// Use the same template snapshot for checkpoint safety, storage and rendering.
	if d.checkWorkspace {
		if blocked, err := r.ensureWorkspaceVolume(ctx, environment, template); blocked != nil || err != nil {
			return w, blocked, err
		}
	}
	switch d.action {
	case keepWorkload:
		return w, d.status, nil
	case stopWorkload:
		if w.pod != nil {
			if err := r.Kube.deleteIfLive(ctx, w.pod); err != nil {
				return w, nil, err
			}
		}
		return w, nil, r.Kube.haltVM(ctx, w.vm)
	case replaceIncarnation:
		if err := r.Kube.deleteIfLive(ctx, w.incarnation()); err != nil {
			return w, nil, err
		}
		return w, d.status, nil
	case removeHaltedVM:
		if err := r.Kube.deleteIfLive(ctx, w.vm); err != nil {
			return w, nil, err
		}
		return w, d.status, nil
	case launchVM:
		return r.Kube.startVM(ctx, environment, w, template)
	case launchPod:
		return r.startPod(ctx, environment, w, template)
	default:
		return w, nil, fmt.Errorf("unexpected workload action %d", d.action)
	}
}

func (r *Reconciler) startPod(ctx context.Context, environment *environmentapi.Environment, w workload, template *recordstore.Template) (workload, *unready, error) {
	pod, blocked, err := r.Kube.createPod(ctx, environment, template, w.credential)
	if blocked != nil || err != nil {
		return w, blocked, err
	}
	w.pod = pod
	bound := runtimecredentials.Binding(environment)
	bound.Kind, bound.PodUID = environmentapi.RunnerCredentialKindPod, string(pod.UID)
	w.credentialBinding = &bound
	// Bind the record at once: the first binding after its fresh ID accepts that ID.
	requests, err := r.runtimeCredentialRequests(ctx, environment)
	if err != nil {
		return w, nil, err
	}
	_, _, _, err = requests.RequestIncarnation(ctx, environment, registration.Pod{Name: pod.Name, UID: pod.UID})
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
func render(environment *environmentapi.Environment, template *recordstore.Template, credential requester.Issued) (*corev1.Pod, *unready) {
	if blocked := validTemplate(template); blocked != nil {
		return nil, blocked
	}
	podTemplate := template.Spec.Pod
	spec := podTemplate.Spec.DeepCopy()
	type managedVolume struct{ name, claim string }
	managed := []managedVolume{{template.Spec.StateVolume.Name, stateClaimName(environment)}}
	if runtime := template.Spec.RuntimeVolume; runtime != nil {
		managed = append(managed, managedVolume{runtime.Name, RuntimeVolumeName(environment.Name)})
	}
	if workspace := template.Spec.WorkspaceVolume; workspace != nil {
		managed = append(managed, managedVolume{workspace.Name, workspaceClaimName(environment)})
	}
	for _, volume := range managed {
		if slices.ContainsFunc(spec.Volumes, func(v corev1.Volume) bool { return v.Name == volume.name }) {
			return nil, &unready{reason: "TemplateInvalid", message: fmt.Sprintf("template %s defines the managed volume %s itself", template.Name, volume.name)}
		}
	}
	// A Sandbox acts as its Identity through its workload credential, never a ServiceAccount token.
	spec.ServiceAccountName, spec.AutomountServiceAccountToken = "default", new(false)
	if blocked := withLaunch(environment, template, spec); blocked != nil {
		return nil, blocked
	}
	if blocked := withEnvironmentRuntimeTLS(template, spec, credential.SecretName); blocked != nil {
		return nil, blocked
	}
	for _, volume := range managed {
		spec.Volumes = append(spec.Volumes, corev1.Volume{
			Name: volume.name,
			VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
				ClaimName: volume.claim,
			}},
		})
	}
	annotations := maps.Clone(podTemplate.Annotations)
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[RenderedSpecAnnotation] = renderedSpec(spec)
	labels := withEnvironmentLabels(podTemplate.Labels, environment)
	labels[environmentapi.EnvironmentRuntimeCredentialMetadataKey] = credential.ID
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:        environment.Name,
			Namespace:   environment.Namespace,
			Labels:      labels,
			Annotations: annotations,
		},
		Spec: *spec,
	}, nil
}

// environmentLabels label an object made for the Sandbox: its name maps the object's events back to the Sandbox, and its
// UID makes the object the Sandbox's. No owner reference does: a Sandbox need not be a Kubernetes object.
func environmentLabels(environment *environmentapi.Environment) map[string]string {
	return map[string]string{reference.SandboxLabel: environment.Name, reference.SandboxUIDLabel: string(environment.UID)}
}

// ownedBy reports whether obj is the Sandbox's: it carries the Sandbox's UID label.
func ownedBy(obj metav1.Object, environment *environmentapi.Environment) bool {
	return kubeobserve.OwnedBy(obj, environment)
}

func withEnvironmentLabels(labels map[string]string, environment *environmentapi.Environment) map[string]string {
	labels = maps.Clone(labels)
	if labels == nil {
		labels = map[string]string{}
	}
	maps.Copy(labels, environmentLabels(environment))
	return labels
}

func (r *Reconciler) updateStatus(ctx context.Context, environment *environmentapi.Environment, w workload, blocked *unready, idleSuspendAt *metav1.Time) (ctrl.Result, error) {
	status := environment.Status.DeepCopy()
	if w.credentialBinding != nil {
		status.RunnerCredential = w.credentialBinding
	}
	status.IdleSuspendAt = nil
	status.IdleSuspendBlockers = nil
	if blocked == nil && idleSuspendAt != nil {
		status.IdleSuspendAt = idleSuspendAt.DeepCopy()
	}
	status.Incarnation = nil
	status.OperatingMode = environmentOperatingMode(environment)
	status.SuspendedBy, status.SuspendedAtWakeGeneration = environmentSuspension(environment)
	incarnation := w.incarnation()
	if !w.runtimeIncarnationPublished {
		incarnation = nil
	}
	if incarnation != nil {
		status.Incarnation = &environmentapi.Incarnation{Name: incarnation.Name, UID: string(incarnation.UID)}
	} else if environment.Status.Incarnation != nil && !environmentQuiescedIncarnation(environment, environment.Status.Incarnation.UID) {
		// Keep the last unsealed published UID when its Pod is gone. A later delete
		// must recover the retained journals rather than infer an empty history.
		status.Incarnation = environment.Status.Incarnation
	}
	condition := metav1.Condition{Type: environmentapi.ConditionRunning, Status: metav1.ConditionFalse, ObservedGeneration: environment.Generation}
	status.StopStage = ""
	switch {
	case blocked != nil:
		condition.Reason, condition.Message = blocked.reason, blocked.message
		status.StopStage = blocked.stage
	case w.pod != nil:
		podCondition(&condition, environment, w.pod, func() *corev1.Event { return r.Kube.latestPodEvent(ctx, w.pod) })
	case w.vmi != nil || (w.vm != nil && runtimecredentials.VMRunning(w.vm)):
		vmCondition(&condition, environment, w)
	case environmentRunning(environment):
		condition.Reason, condition.Message = "Starting", "no Pod or VM is created yet"
	case w.vm != nil:
		condition.Reason, condition.Message = "Stopped", fmt.Sprintf("VM %s is halted; its disks and the state PVC are kept", w.vm.Name)
		status.StopStage = observedstate.StopStageStopped
	default:
		condition.Reason, condition.Message = "Stopped", "no Pod; the state PVC is kept"
		status.StopStage = observedstate.StopStageStopped
	}
	meta.SetStatusCondition(&status.Conditions, condition)
	workloadReady := workloadReadyCondition(environment, condition, incarnation)
	meta.SetStatusCondition(&status.Conditions, workloadReady)
	ready := workloadReady
	var snapshot RuntimeSnapshot
	if incarnation != nil {
		snapshot = r.States.Snapshot(environment, string(incarnation.UID))
	}
	connected, recheck := runtimeConnectedCondition(environment, workloadReady, snapshot, r.Now())
	meta.SetStatusCondition(&status.Conditions, connected)
	if environment.Spec.IdleSuspendAfter != nil && snapshot.fresh(r.Now()) {
		status.IdleSuspendBlockers = snapshot.Facts.AutosuspendBlockers
	}
	// CLEANUP(added 2026-12-26): Remove after all old controllers retire and
	// every Environment has reconciled without the persisted condition.
	meta.RemoveStatusCondition(&status.Conditions, "Bootstrapped")
	if workloadReady.Status == metav1.ConditionTrue {
		ready = connected
	}
	status.RuntimeAssignment = expectedRuntime(environment, w, snapshot, ready.Status == metav1.ConditionTrue, r.Now())
	ready.Type = environmentapi.ConditionReady
	meta.SetStatusCondition(&status.Conditions, ready)
	result := ctrl.Result{RequeueAfter: earliest(blocked.retryAfterOrZero(), recheck)}
	if equality.Semantic.DeepEqual(status, &environment.Status) {
		return result, nil
	}
	environment.Status = *status
	return result, r.Rows.WriteStatus(ctx, environment)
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
func workloadReadyCondition(environment *environmentapi.Environment, running metav1.Condition, incarnation *corev1.Pod) metav1.Condition {
	condition := metav1.Condition{Type: environmentapi.ConditionWorkloadReady, Status: metav1.ConditionFalse, ObservedGeneration: environment.Generation, Reason: running.Reason, Message: running.Message}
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
func runtimeConnectedCondition(environment *environmentapi.Environment, workload metav1.Condition, snapshot RuntimeSnapshot, now time.Time) (metav1.Condition, time.Duration) {
	condition := metav1.Condition{Type: environmentapi.ConditionEnvironmentRuntimeConnected, Status: metav1.ConditionFalse, ObservedGeneration: environment.Generation}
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

func podReady(pod *corev1.Pod) bool {
	return pod != nil && slices.ContainsFunc(pod.Status.Conditions, func(c corev1.PodCondition) bool {
		return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue
	})
}

// podCondition reads the Pod's latest Event only while it starts.
func podCondition(condition *metav1.Condition, environment *environmentapi.Environment, pod *corev1.Pod, latest func() *corev1.Event) {
	switch {
	case !pod.DeletionTimestamp.IsZero() || !environmentRunning(environment):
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
func (r *KubernetesBackend) latestPodEvent(ctx context.Context, pod *corev1.Pod) *corev1.Event {
	var events corev1.EventList
	if err := r.client.List(ctx, &events, client.InNamespace(pod.Namespace), client.MatchingFields{eventObjectUID: string(pod.UID)}); err != nil {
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

// SetupWithManager wires the watches: each Sandbox, its ConfigMap, the Pods, VMIs and state PVC
// carrying its label, the Events about those Pods, and the templates and Identity it names. A starting
// workload watches PolicyService for issuance and retries if the watch misses it.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Rows == nil || r.Namespace == "" {
		return errors.New("the controller needs the Sandbox rows and their namespace")
	}
	// A template appearing or changing retries the Sandboxes that name it; one already running is
	// unaffected until its next start.
	byTemplate := handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, template client.Object) []reconcile.Request {
		environments, _, err := r.Rows.ListPage(ctx, template.GetNamespace(), "", 0)
		if err != nil {
			ctrl.LoggerFrom(ctx).Error(err, "listing the Sandboxes naming a changed template failed", "template", template.GetName())
			return nil
		}
		var out []reconcile.Request
		for _, s := range environments {
			if s.Spec.Template == template.GetName() {
				out = append(out, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&s)})
			}
		}
		return out
	})
	environmentOfLabel := func(_ context.Context, obj client.Object) []reconcile.Request {
		name, ok := obj.GetLabels()[reference.SandboxLabel]
		if !ok {
			return nil
		}
		return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: obj.GetNamespace(), Name: name}}}
	}
	byEnvironmentLabel := handler.EnqueueRequestsFromMapFunc(environmentOfLabel)
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &corev1.Event{}, eventObjectUID, eventInvolvedUID); err != nil {
		return err
	}
	// A starting Pod's status does not change when its image pull begins; only an Event says so.
	byPodEvent := handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []reconcile.Request {
		involved := obj.(*corev1.Event).InvolvedObject
		var pod corev1.Pod
		if involved.Kind != "Pod" || r.Kube.client.Get(ctx, types.NamespacedName{Namespace: involved.Namespace, Name: involved.Name}, &pod) != nil {
			return nil
		}
		return environmentOfLabel(ctx, &pod)
	})
	setup := ctrl.NewControllerManagedBy(mgr).Named("sandbox").WithOptions(controller.Options{MaxConcurrentReconciles: r.Workers}).
		WatchesRawSource(r.rowChanges()).
		Watches(&corev1.ConfigMap{}, byEnvironmentLabel).
		// A virt-launcher Pod is its VMI's, not the Sandbox's, so Pods map back by the label.
		Watches(&corev1.Pod{}, byEnvironmentLabel).
		Watches(&corev1.PersistentVolumeClaim{}, byEnvironmentLabel).
		Watches(&corev1.Event{}, byPodEvent)
	if r.RegistrationWatch != nil {
		setup = setup.WatchesRawSource(r.credentialChanges())
	}
	if r.States != nil {
		setup = setup.WatchesRawSource(source.Channel(r.States.Events, &handler.EnqueueRequestForObject{}))
	}
	if r.Kube.kubeVirt {
		setup = setup.Watches(&kubevirtv1.VirtualMachine{}, byEnvironmentLabel).Watches(&kubevirtv1.VirtualMachineInstance{}, byEnvironmentLabel)
	}
	// An Identity appearing or going retries every Sandbox, through the PolicyService view.
	changes := make(chan event.GenericEvent)
	if err := mgr.Add(identityChangeSource{view: r.Identities, rows: r.Rows, namespace: r.Namespace, changes: changes}); err != nil {
		return err
	}
	if r.Claims.Enabled() && r.Namespace == "" {
		return errors.New("the Identity claim sync needs the Sandbox namespace")
	}
	if err := mgr.Add(claimSync{reconciler: r}); err != nil {
		return err
	}
	setup = setup.WatchesRawSource(source.Channel(changes, &handler.EnqueueRequestForObject{}))
	templateChanges := make(chan event.GenericEvent)
	if err := mgr.Add(templateChangeSource{templates: r.Templates, namespace: r.Namespace, changes: templateChanges}); err != nil {
		return err
	}
	setup = setup.WatchesRawSource(source.Channel(templateChanges, byTemplate))
	return setup.Complete(r)
}

type environmentLister interface {
	ListPage(context.Context, string, string, int64) ([]environmentapi.Environment, string, error)
}

// identityChangeSource translates one PolicyService cache change into events for every Sandbox
// naming an Identity. The manager owns the source lifetime and cancels it on shutdown.
type identityChangeSource struct {
	view *identitycache.Cache
	rows environmentLister
	// namespace holds the Sandboxes.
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
		var environments []environmentapi.Environment
		if err := retry.Do(ctx, sourceListRetry(), func(ctx context.Context) error {
			var err error
			environments, _, err = s.rows.ListPage(ctx, s.namespace, "", 0)
			if err != nil {
				ctrl.LoggerFrom(ctx).Error(err, "listing Sandboxes after an Identity change failed; retrying")
			}
			return retry.RetryableError(err)
		}); err != nil {
			return nil // Every failure is retried, so only ctx ending stops it: the manager is stopping.
		}
		for i := range environments {
			select {
			case s.changes <- event.GenericEvent{Object: &environments[i]}:
			case <-ctx.Done():
				return nil
			}
		}
	}
}

func sourceListRetry() retry.Backoff {
	return retry.WithCappedDuration(30*time.Second, retry.NewExponential(time.Second))
}
