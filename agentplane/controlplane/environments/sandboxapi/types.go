package sandboxapi

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type SandboxSpec struct {
	// Immutable references to independently managed storage. Empty selects template-owned storage.
	WorkspaceVolumeUID string `json:"workspaceVolumeUID,omitempty"`
	HarnessStoreUID    string `json:"harnessStoreUID,omitempty"`
	// ScopeRuntimeState isolates lifecycle records on newly attached harness stores.
	ScopeRuntimeState bool `json:"scopeRuntimeState,omitempty"`
	// Template is the display name and watch key of the template chosen at create.
	Template string `json:"template"`
	// TemplateUID is the canonical reference. The record store keeps it in a UUID column.
	TemplateUID string `json:"-"`
	Running     bool   `json:"running"`
	// WakeOnSend allows queued delivery to request an automatic resume when it needs a suspended
	// Sandbox. Caller lifecycle authority is checked separately, and a requested stop stays sticky.
	WakeOnSend bool `json:"wakeOnSend,omitempty"`
	// ResumePolicy controls whether queued work of the Identity the Sandbox acts as may wake it.
	// Omitted policy and fields default to deny.
	ResumePolicy *ResumePolicy `json:"resumePolicy,omitempty"`
	// WakeGeneration is bumped by whoever wakes the Sandbox. An idle-suspended Sandbox runs again once it
	// differs from the generation it was suspended at.
	WakeGeneration int64 `json:"wakeGeneration,omitempty"`
	// IdleSuspendAfter is how long the Sandbox's runner must stay idle before the controller suspends the
	// Sandbox, at least a minute. Unset, the controller never suspends it for idleness.
	IdleSuspendAfter *metav1.Duration `json:"idleSuspendAfter,omitempty"`
	// Identity is who the Sandbox's workloads act as. It may be set, changed or cleared only while
	// nothing runs, so an incarnation never changes identity; the next start acts as the new one.
	// "Nothing runs" is the controller's last status report: never reconciled, or stopStage Stopped.
	Identity *IdentityRef `json:"identity,omitempty"`
	// InboxTags are the groups the Sandbox's Session inboxes take messages as: a `session_inbox_access` rule
	// targeting one of them covers the Sandbox while it holds the tag.
	InboxTags []string `json:"inboxTags,omitempty"`
	// Bootstrap is the shell source the Sandbox's runner runs once, before its first Session.
	Bootstrap string `json:"bootstrap,omitempty"`
}

// IdentityRef identifies the Sandbox's exact acting Identity. The record store persists the UID
// in a typed column. An empty UID denotes a legacy binding that needs to be verified.
type IdentityRef struct {
	Name string `json:"name"`
	UID  string `json:"-"`
	// ClaimID distinguishes successive explicit bindings to the same Identity.
	ClaimID string `json:"claimID,omitempty"`
}

// Matches reports whether the reference identifies this exact incarnation.
func (r *IdentityRef) Matches(name, uid string) bool {
	return r != nil && r.Name == name && r.UID != "" && r.UID == uid
}

// ResumePolicy contains independent resume permissions for the Sandbox's own principal.
type ResumePolicy struct {
	// AllowOwnServiceAccount lets queued work of the Identity the Sandbox acts as wake it while it is
	// idle-suspended. It grants no explicit resume and does not authorize overriding a requested stop.
	AllowOwnServiceAccount bool `json:"allowOwnServiceAccount,omitempty"`
}

// Incarnation is the Pod the Sandbox's runner currently runs in: its own Pod, or its VM's
// virt-launcher Pod.
type Incarnation struct {
	Name string `json:"name"`
	UID  string `json:"uid"`
}

// QuiesceAttempt records when the controller last asked this runner incarnation to quiesce.
// It lets the controller persist its retry deadline across reconciles and restarts.
type QuiesceAttempt struct {
	RunnerPodUID string      `json:"runnerPodUid"`
	AttemptedAt  metav1.Time `json:"attemptedAt"`
}

const FirecrackerRunningAnnotation = "agentplane.allegedly.works/firecracker-running"

// HasRetainedLauncher reports durable evidence of a Firecracker guest.
// A stopped checkpoint keeps both its launcher and its original credentials.
func (s *Sandbox) HasRetainedLauncher() bool {
	v := s.Status.Volumes
	c := s.Status.RunnerCredential
	return v != nil && v.State != nil && v.State.Layout.Type == templatespec.RawDiskImage &&
		(s.Status.Incarnation != nil || (c != nil && c.PodUID != ""))
}

// RunnerCredentialKind is the workload kind a runner credential generation was issued for.
type RunnerCredentialKind string

const (
	RunnerCredentialKindPod RunnerCredentialKind = "Pod"
	RunnerCredentialKindVM  RunnerCredentialKind = "VM"
)

// RunnerCredential is the incarnation the controller accepted for the Sandbox's WorkloadCredential,
// which holds the credential ID, URI and Secret.
type RunnerCredential struct {
	Kind RunnerCredentialKind `json:"kind"`
	// PodUID is the Pod the controller started and accepted; a Pod of the Sandbox's name with another
	// UID is a stale replacement.
	PodUID string `json:"podUid,omitempty"`
	// LastVMIUID is the last VMI accepted for the Sandbox's VM.
	LastVMIUID string `json:"lastVmiUid,omitempty"`
}

// AutosuspendBlockerReason is a current runner fact that keeps the Sandbox from being idle.
type AutosuspendBlockerReason string

const (
	AutosuspendBlockerActiveTurn     AutosuspendBlockerReason = "ActiveTurn"
	AutosuspendBlockerPendingCommand AutosuspendBlockerReason = "PendingCommand"
	AutosuspendBlockerSetup          AutosuspendBlockerReason = "Setup"
	AutosuspendBlockerActivation     AutosuspendBlockerReason = "Activation"
	AutosuspendBlockerBootstrap      AutosuspendBlockerReason = "Bootstrap"
	AutosuspendBlockerAdmission      AutosuspendBlockerReason = "Admission"
	AutosuspendBlockerExecutorRelay  AutosuspendBlockerReason = "ExecutorRelay"
)

// AutosuspendBlocker is one live reason the controller must wait before suspending a Sandbox.
type AutosuspendBlocker struct {
	Reason    AutosuspendBlockerReason `json:"reason"`
	SessionID *string                  `json:"sessionId,omitempty"`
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
		case AutosuspendBlockerBootstrap, AutosuspendBlockerAdmission, AutosuspendBlockerExecutorRelay:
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
// Migration 15 still decodes the historical status.runtimeAssignment JSON field.
// A generation without an incarnation records a withdrawal.
type RuntimeAssignment struct {
	Generation      int64                          `json:"generation"`
	IncarnationUID  string                         `json:"incarnationUid,omitempty"`
	Host            string                         `json:"host,omitempty"`
	Port            int32                          `json:"port,omitempty"`
	ExpectedPeerURI string                         `json:"expectedPeerUri,omitempty"`
	Admission       environmentpb.RuntimeAdmission `json:"-"`
	AcceptedBootID  string                         `json:"acceptedBootId,omitempty"`
}

// Preserve the existing short enum names in Sandbox JSON during rolling upgrades.
type storedAssignment RuntimeAssignment

type assignmentJSON struct {
	storedAssignment
	Admission string `json:"admission,omitempty"`
}

func (a RuntimeAssignment) MarshalJSON() ([]byte, error) {
	v := assignmentJSON{storedAssignment: storedAssignment(a)}
	if a.Admission != environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_UNSPECIFIED {
		v.Admission = strings.TrimPrefix(a.Admission.String(), "RUNTIME_ADMISSION_")
	}
	return json.Marshal(v)
}

func (a *RuntimeAssignment) UnmarshalJSON(data []byte) error {
	var v assignmentJSON
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*a = RuntimeAssignment(v.storedAssignment)
	if v.Admission != "" {
		value, ok := environmentpb.RuntimeAdmission_value["RUNTIME_ADMISSION_"+v.Admission]
		if !ok {
			return fmt.Errorf("unknown Runtime admission %q", v.Admission)
		}
		a.Admission = environmentpb.RuntimeAdmission(value)
	}
	return nil
}

type SandboxStatus struct {
	RuntimeAssignment *RuntimeAssignment `json:"runtimeAssignment,omitempty"`
	Volumes           *SandboxVolumes    `json:"volumes,omitempty"`
	Incarnation       *Incarnation       `json:"incarnation,omitempty"`
	// FirecrackerSuspension retains the admission barrier across controller retries,
	// checkpoint and thaw. Released keeps the generation for the next attempt.
	FirecrackerSuspension *FirecrackerSuspension `json:"firecrackerSuspension,omitempty"`
	// IdleSuspendAt is the controller's next attempt to suspend an idle Sandbox, when one is scheduled.
	IdleSuspendAt *metav1.Time `json:"idleSuspendAt,omitempty"`
	// IdleSuspendBlockers are the live runner facts keeping autosuspend from suspending this Sandbox.
	IdleSuspendBlockers []AutosuspendBlocker `json:"idleSuspendBlockers,omitempty"`
	// The UID of the last incarnation whose runner sealed every Session, kept after it stops.
	QuiescedIncarnation *string `json:"quiescedIncarnation,omitempty"`
	// The latest Quiesce request, scoped to its runner incarnation, for the controller's retry deadline.
	QuiesceAttempt *QuiesceAttempt `json:"quiesceAttempt,omitempty"`
	// RunnerCredential is the incarnation the controller accepted. It lives under status so writers of
	// the Sandbox's spec and metadata cannot rebind it.
	RunnerCredential *RunnerCredential `json:"runnerCredential,omitempty"`
	// OperatingMode is whether the controller runs the Sandbox: the one derivation every reader of
	// `spec.running` reads instead.
	OperatingMode OperatingMode `json:"operatingMode,omitempty"`
	// SuspendedBy is why the Sandbox is suspended. `Idle` keeps a Sandbox stopped that `spec.running` says to run,
	// and SuspendedAtWakeGeneration is the `spec.wakeGeneration` it stopped it at.
	SuspendedBy               *observedstate.SuspendedBy `json:"suspendedBy,omitempty"`
	SuspendedAtWakeGeneration *int64                     `json:"suspendedAtWakeGeneration,omitempty"`
	// StopStage is how far the controller has taken stopping the Sandbox's workload; absent while
	// the workload runs or starts. Readers dispatch on it; condition reasons are display only.
	StopStage  observedstate.StopStage `json:"stopStage,omitempty"`
	Conditions []metav1.Condition      `json:"conditions,omitempty"`
}

type FirecrackerSuspension struct {
	Generation int64                      `json:"generation"`
	IdleSince  metav1.MicroTime           `json:"idleSince"`
	Phase      FirecrackerSuspensionPhase `json:"phase"`
}

type FirecrackerSuspensionPhase string

const (
	FirecrackerSuspendPreparing     FirecrackerSuspensionPhase = "Preparing"
	FirecrackerSuspendCheckpointing FirecrackerSuspensionPhase = "Checkpointing"
	FirecrackerSuspendResuming      FirecrackerSuspensionPhase = "Resuming"
	FirecrackerSuspendReleased      FirecrackerSuspensionPhase = "Released"
)

// WorkspaceBinding projects the creation record and pins the claim's identity.
type WorkspaceBinding struct {
	Name   string                    `json:"name"`
	UID    string                    `json:"uid"`
	Layout templatespec.VolumeLayout `json:"layout"`
}

type SandboxVolumes struct {
	State *StateBinding `json:"state,omitempty"`
	// Runtime is the Sandbox's own Runtime volume claim.
	Runtime   *StateBinding     `json:"runtime,omitempty"`
	Workspace *WorkspaceBinding `json:"workspace,omitempty"`
}

// StateBinding projects a state or Runtime PVC's durable layout record and pins the claim's identity.
type StateBinding struct {
	Name   string                    `json:"name"`
	UID    string                    `json:"uid"`
	Layout templatespec.VolumeLayout `json:"layout"`
}

type OperatingMode string

const (
	OperatingModeRunning   OperatingMode = "Running"
	OperatingModeSuspended OperatingMode = "Suspended"
)

// +kubebuilder:object:root=true
type Sandbox struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              SandboxSpec   `json:"spec"`
	Status            SandboxStatus `json:"status,omitempty"`
}

// IdleAtCurrentGeneration reports whether idle suspension still overrides
// the run request. A wake advances the generation before status catches up.
func (s *Sandbox) IdleAtCurrentGeneration() bool {
	return s.Status.SuspendedBy != nil && *s.Status.SuspendedBy == observedstate.SuspendedByIdle &&
		s.Status.SuspendedAtWakeGeneration != nil && *s.Status.SuspendedAtWakeGeneration == s.Spec.WakeGeneration
}

// StopRequested reports whether an operator or the Sandbox's owner asked it to stop: it is set not to run, or it was
// suspended on request.
func (s *Sandbox) StopRequested() bool {
	return !s.Spec.Running || (s.Status.SuspendedBy != nil && *s.Status.SuspendedBy == observedstate.SuspendedByRequested)
}

// +kubebuilder:object:root=true
type SandboxList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Sandbox `json:"items"`
}
