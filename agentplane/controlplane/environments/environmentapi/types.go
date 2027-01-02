package environmentapi

import (
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

type EnvironmentSpec struct {
	// Immutable references to the attached Volumes. Only an Environment being deleted since before specs lacks them.
	WorkspaceVolumeUID string
	HarnessStoreUID    string
	// ScopeRuntimeState isolates lifecycle records on newly attached harness stores.
	ScopeRuntimeState bool
	// Backend is the immutable choice of what to run on; nil only in an Environment being deleted since before specs.
	Backend *Backend
	Running bool
	// WakeOnSend allows queued delivery to request an automatic resume when it needs a suspended
	// Environment. Caller lifecycle authority is checked separately, and a requested stop stays sticky.
	WakeOnSend bool
	// ResumePolicy controls whether queued work of the Identity the Environment acts as may wake it.
	// Omitted policy and fields default to deny.
	ResumePolicy *ResumePolicy
	// WakeGeneration is bumped by whoever wakes the Environment. An idle-suspended Environment runs again once it
	// differs from the generation it was suspended at.
	WakeGeneration int64
	// IdleSuspendAfter is how long the Environment's runner must stay idle before the controller suspends the
	// Environment, at least a minute. Unset, the controller never suspends it for idleness.
	IdleSuspendAfter *metav1.Duration
	// Identity is who the Environment's workloads act as. It may be set, changed or cleared only while
	// nothing runs, so an incarnation never changes identity; the next start acts as the new one.
	// "Nothing runs" is the controller's last status report: never reconciled, or stopStage Stopped.
	Identity *IdentityRef
}

// Backend is what an Environment runs on. Exactly one field is set.
type Backend struct {
	KubernetesPod *KubernetesPod
	KubernetesVM  *KubernetesVM
}

// KubernetesVM is what a caller chooses about an Environment's VM.
type KubernetesVM struct{}

// KubernetesPod is what a caller chooses about an Environment's Pod.
type KubernetesPod struct {
	// Resources are those of the container where commands run.
	Resources    corev1.ResourceRequirements
	NodeSelector map[string]string
}

// IdentityRef identifies the Environment's exact acting Identity incarnation by its UID. The record store persists the UID
// in a typed column; PolicyService has the Identity's name.
type IdentityRef struct {
	UID string
	// ClaimID distinguishes successive explicit bindings to the same Identity.
	ClaimID string
}

// Matches reports whether the reference identifies this exact incarnation.
func (r *IdentityRef) Matches(uid string) bool {
	return r != nil && r.UID != "" && r.UID == uid
}

// ResumePolicy contains independent resume permissions for the Environment's own principal.
type ResumePolicy struct {
	// AllowOwnServiceAccount lets queued work of the Identity the Environment acts as wake it while it is
	// idle-suspended. It grants no explicit resume and does not authorize overriding a requested stop.
	AllowOwnServiceAccount bool
}

// Incarnation is the Pod the Environment's runner currently runs in: its own Pod, or its VM's
// virt-launcher Pod.
type Incarnation struct {
	Name string
	UID  string
}

// QuiesceAttempt records when the controller last asked this runner incarnation to quiesce.
// It lets the controller persist its retry deadline across reconciles and restarts.
type QuiesceAttempt struct {
	RunnerPodUID string
	AttemptedAt  metav1.Time
}

// RunnerCredentialKind is the workload kind a runner credential generation was issued for.
type RunnerCredentialKind string

const (
	RunnerCredentialKindPod RunnerCredentialKind = "Pod"
	RunnerCredentialKindVM  RunnerCredentialKind = "VM"
)

// RunnerCredential is the incarnation the controller accepted for the Environment's WorkloadCredential,
// which holds the credential ID, URI and Secret.
type RunnerCredential struct {
	Kind RunnerCredentialKind
	// PodUID is the Pod the controller started and accepted; a Pod of the Environment's name with another
	// UID is a stale replacement.
	PodUID string
	// LastVMIUID is the last VMI accepted for the Environment's VM.
	LastVMIUID string
}

// AutosuspendBlockerReason is a current runner fact that keeps the Environment from being idle.
type AutosuspendBlockerReason string

const (
	AutosuspendBlockerActiveTurn     AutosuspendBlockerReason = "ActiveTurn"
	AutosuspendBlockerPendingCommand AutosuspendBlockerReason = "PendingCommand"
	AutosuspendBlockerSetup          AutosuspendBlockerReason = "Setup"
	AutosuspendBlockerActivation     AutosuspendBlockerReason = "Activation"
	AutosuspendBlockerAdmission      AutosuspendBlockerReason = "Admission"
	AutosuspendBlockerExecutorRelay  AutosuspendBlockerReason = "ExecutorRelay"
)

// AutosuspendBlocker is one live reason the controller must wait before suspending an Environment.
type AutosuspendBlocker struct {
	Reason    AutosuspendBlockerReason
	SessionID *string
}

// ValidateAutosuspendBlockers rejects malformed and duplicate Runtime facts.
func ValidateAutosuspendBlockers(blockers []AutosuspendBlocker) error {
	seen := make(map[string]struct{}, len(blockers))
	for _, blocker := range blockers {
		switch blocker.Reason {
		case AutosuspendBlockerActiveTurn, AutosuspendBlockerPendingCommand, AutosuspendBlockerSetup, AutosuspendBlockerActivation:
			if blocker.SessionID == nil || *blocker.SessionID == "" {
				return fmt.Errorf("autosuspend blocker %q requires a session ID", blocker.Reason)
			}
		case AutosuspendBlockerAdmission, AutosuspendBlockerExecutorRelay:
			if blocker.SessionID != nil {
				return fmt.Errorf("autosuspend blocker %q cannot have a session ID", blocker.Reason)
			}
		default:
			return fmt.Errorf("unknown autosuspend blocker reason %q", blocker.Reason)
		}
		sessionID := ""
		if blocker.SessionID != nil {
			sessionID = *blocker.SessionID
		}
		key := string(blocker.Reason) + "\x00" + sessionID
		if _, duplicate := seen[key]; duplicate {
			return fmt.Errorf("duplicate autosuspend blocker %q", blocker.Reason)
		}
		seen[key] = struct{}{}
	}
	return nil
}

const (
	RuntimeObserveOnly = environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_OBSERVE_ONLY
	RuntimeServing     = environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_SERVING
	RuntimeDraining    = environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_DRAINING
)

// RuntimeAssignment is the controller's expected endpoint, stored in runtime_assignment.
// A generation without an incarnation records a withdrawal.
type RuntimeAssignment struct {
	Generation      int64
	IncarnationUID  string
	Host            string
	Port            int32
	ExpectedPeerURI string
	Admission       environmentpb.RuntimeAdmission
	AcceptedBootID  string
}

type EnvironmentStatus struct {
	RuntimeAssignment *RuntimeAssignment
	Volumes           *EnvironmentVolumes
	Incarnation       *Incarnation
	// IdleSuspendAt is the controller's next attempt to suspend an idle Environment, when one is scheduled.
	IdleSuspendAt *metav1.Time
	// IdleSuspendBlockers are the live runner facts keeping autosuspend from suspending this Environment.
	IdleSuspendBlockers []AutosuspendBlocker
	// The UID of the last incarnation whose runner sealed every Session, kept after it stops.
	QuiescedIncarnation *string
	// The latest Quiesce request, scoped to its runner incarnation, for the controller's retry deadline.
	QuiesceAttempt *QuiesceAttempt
	// RunnerCredential is the incarnation the controller accepted. It lives under status so writers of
	// the Environment's spec and metadata cannot rebind it.
	RunnerCredential *RunnerCredential
	// OperatingMode is whether the controller runs the Environment: the one derivation every reader of
	// `spec.running` reads instead.
	OperatingMode OperatingMode
	// SuspendedBy is why the Environment is suspended. `Idle` keeps an Environment stopped that `spec.running` says to run,
	// and SuspendedAtWakeGeneration is the `spec.wakeGeneration` it stopped it at.
	SuspendedBy               *observedstate.SuspendedBy
	SuspendedAtWakeGeneration *int64
	// StopStage is how far the controller has taken stopping the Environment's workload; absent while
	// the workload runs or starts. Readers dispatch on it; condition reasons are display only.
	StopStage  observedstate.StopStage
	Conditions []metav1.Condition
}

type VolumeLayoutType string

const (
	DirectoryTree   VolumeLayoutType = "DirectoryTree"
	RawDiskImage    VolumeLayoutType = "RawDiskImage"
	BlockFilesystem VolumeLayoutType = "BlockFilesystem"
)

// VolumeLayout describes contents independently of the workload attachment. Disk layouts name their Filesystem.
type VolumeLayout struct {
	Type       VolumeLayoutType
	Filesystem string
}

// WorkspaceBinding projects the creation record and pins the claim's identity.
type WorkspaceBinding struct {
	Name   string
	UID    string
	Layout VolumeLayout
}

type EnvironmentVolumes struct {
	State     *StateBinding
	Workspace *WorkspaceBinding
}

// StateBinding projects the harness store's creation record and pins the claim's identity.
type StateBinding struct {
	Name   string
	UID    string
	Layout VolumeLayout
}

type OperatingMode string

const (
	OperatingModeRunning   OperatingMode = "Running"
	OperatingModeSuspended OperatingMode = "Suspended"
)

// Environment is one Environments record. UID identifies an incarnation of the
// reusable namespace/name key. Revision fences writes and controller actions.
// Generation advances with desired state, independently of status writes.
type Environment struct {
	Namespace string
	Name      string
	UID       types.UID
	Revision  string
	// Preset records the launch choice.
	Preset            *string
	Generation        int64
	CreationTimestamp metav1.Time
	DeletionTimestamp *metav1.Time
	Spec              EnvironmentSpec
	Status            EnvironmentStatus
}

func (s *Environment) Key() types.NamespacedName {
	return types.NamespacedName{Namespace: s.Namespace, Name: s.Name}
}

// IdleAtCurrentGeneration reports whether idle suspension still overrides
// the run request. A wake advances the generation before status catches up.
func (s *Environment) IdleAtCurrentGeneration() bool {
	return s.Status.SuspendedBy != nil && *s.Status.SuspendedBy == observedstate.SuspendedByIdle &&
		s.Status.SuspendedAtWakeGeneration != nil && *s.Status.SuspendedAtWakeGeneration == s.Spec.WakeGeneration
}

// StopRequested reports whether an operator or the Environment's owner asked it to stop: it is set not to run, or it was
// suspended on request.
func (s *Environment) StopRequested() bool {
	return !s.Spec.Running || (s.Status.SuspendedBy != nil && *s.Status.SuspendedBy == observedstate.SuspendedByRequested)
}
