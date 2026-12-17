// Package compute defines backend-neutral compute and storage contracts for Environment lifecycle.
package compute

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/workloadtype"
)

var (
	ErrComputeUnavailable      = errors.New("required compute backend is unavailable")
	ErrUnsupportedLifecycle    = errors.New("compute backend does not satisfy lifecycle requirements")
	ErrWorkloadTypeUnavailable = errors.New("workload type is unavailable")
)

type ControlMode string

const (
	ControlManaged      ControlMode = "Managed"
	ControlEnrolledOnly ControlMode = "EnrolledOnly"
)

// Continuity describes what compute preserves across suspend and resume.
// The zero value permits a cold restart. Explicit volumes have their own
// storage lifetime regardless of either guarantee.
type Continuity struct {
	// WritableFilesystem includes writes outside explicitly attached volumes.
	WritableFilesystem bool
	// LiveProcesses preserves running processes and their in-memory state.
	LiveProcesses bool
}

type Requirements struct {
	Control       ControlMode
	WorkloadType  workloadtype.Type
	Continuity    Continuity
	NeedsStorage  bool
	StorageLayout string
}

type Capabilities struct {
	WorkloadType         workloadtype.Type
	UnavailableReason    string
	UnavailableMessage   string
	Managed              bool
	Continuity           Continuity
	StorageLayouts       []string
	PlacementConstraints []string
	Readings             []string
}

type WorkloadTypeUnavailableError struct {
	Type    workloadtype.Type
	Reason  string
	Message string
}

func (e *WorkloadTypeUnavailableError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("workload type %s is unavailable: %s", e.Type, e.Reason)
}

func (e *WorkloadTypeUnavailableError) Is(target error) bool {
	return target == ErrWorkloadTypeUnavailable
}

// Validate checks the complete requested lifecycle before admission closes or an external effect begins.
// Enrolled-only Environments are deliberately independent of compute and storage providers.
func (r Requirements) Validate(capabilities *Capabilities) error {
	if r.Control == ControlEnrolledOnly {
		if r.WorkloadType != workloadtype.Unknown || r.Continuity != (Continuity{}) || r.NeedsStorage {
			return ErrUnsupportedLifecycle
		}
		return nil
	}
	if r.Control != ControlManaged || capabilities == nil || !capabilities.Managed {
		return ErrComputeUnavailable
	}
	if capabilities.UnavailableReason != "" {
		return &WorkloadTypeUnavailableError{
			Type: capabilities.WorkloadType, Reason: capabilities.UnavailableReason, Message: capabilities.UnavailableMessage,
		}
	}
	if r.WorkloadType != workloadtype.Unknown && capabilities.WorkloadType != r.WorkloadType {
		return fmt.Errorf("%w: profile workload type %q does not match requirement %q", ErrUnsupportedLifecycle, capabilities.WorkloadType, r.WorkloadType)
	}
	if (r.Continuity.WritableFilesystem && !capabilities.Continuity.WritableFilesystem) || (r.Continuity.LiveProcesses && !capabilities.Continuity.LiveProcesses) {
		return ErrUnsupportedLifecycle
	}
	if r.NeedsStorage && (r.StorageLayout == "" || !slices.Contains(capabilities.StorageLayouts, r.StorageLayout)) {
		return ErrUnsupportedLifecycle
	}
	return nil
}

// Assignment identifies one Environment's placement on a particular installation epoch.
// Epoch changes on reassignment, including reassignment to the same installation.
type Assignment struct {
	EnvironmentUID string
	Installation   string
	Epoch          string
}

type ProfileRevision struct {
	UID      string
	Revision string
}

type Goal string

const (
	GoalRunning   Goal = "Running"
	GoalSuspended Goal = "Suspended"
	GoalRemoved   Goal = "Removed"
)

type Phase string

const (
	Unknown          Phase = "Unknown"
	Absent           Phase = "Absent"
	Starting         Phase = "Starting"
	Running          Phase = "Running"
	Stopping         Phase = "Stopping"
	Stopped          Phase = "Stopped"
	Suspended        Phase = "Suspended"
	RecoveryRequired Phase = "RecoveryRequired"
)

type WorkloadRef struct {
	ResourceUID    string
	IncarnationUID string
}

// RuntimeCandidate is observed identity and address evidence, not permission to forward.
type RuntimeCandidate struct {
	Address      string
	CredentialID string
}

type ComputeState struct {
	Assignment Assignment
	Phase      Phase
	Workload   WorkloadRef
	Candidate  *RuntimeCandidate
	ObservedAt time.Time
}

type CredentialRef struct {
	ID string
}

type ReservedMount struct {
	Purpose             string
	VolumeUID           string
	ReservationRevision uint64
	Layout              string
	Backing             BackingPin
}

type BootstrapSpec struct {
	Payload []byte
}

type Launch struct {
	Profile    ProfileRevision
	Credential CredentialRef
	Mounts     []ReservedMount
	Bootstrap  BootstrapSpec
}

type StopPermit struct {
	Assignment  Assignment
	Generation  uint64
	Operation   string
	Incarnation string
	BootID      string
}

type Intent struct {
	Assignment Assignment
	Generation uint64
	Goal       Goal
	Preserve   Continuity
	Launch     *Launch
	Expected   *WorkloadRef
	Permit     *StopPermit
}

type ProgressKind string

const (
	ProgressSubmitted ProgressKind = "Submitted"
	ProgressWaiting   ProgressKind = "Waiting"
	ProgressBlocked   ProgressKind = "Blocked"
	ProgressConverged ProgressKind = "Converged"
)

type Progress struct {
	Kind       ProgressKind
	Reason     string
	Message    string
	RetryAfter time.Duration
}

// Compute observes a complete assignment and takes one idempotent lifecycle step per Reconcile call.
type Compute interface {
	Capabilities(context.Context, ProfileRevision) (Capabilities, error)
	Observe(context.Context, Assignment) (ComputeState, error)
	Reconcile(context.Context, Intent) (Progress, error)
}

type Allocation struct {
	VolumeUID     string
	Installation  string
	ProvisionID   string
	Purpose       string
	CapacityBytes int64
	StorageClass  string
	Layout        string
	Filesystem    string
}

// BackingPin fences physical backing identity independently from Volume reservation.
type BackingPin struct {
	Namespace string
	Name      string
	UID       string
}

type BackingPhase string

const (
	BackingUnknown      BackingPhase = "Unknown"
	BackingProvisioning BackingPhase = "Provisioning"
	BackingPending      BackingPhase = "Pending"
	BackingReady        BackingPhase = "Ready"
	BackingMissing      BackingPhase = "Missing"
	BackingReplaced     BackingPhase = "Replaced"
	BackingReleasing    BackingPhase = "Releasing"
)

type BackingState struct {
	Phase      BackingPhase
	ObservedAt time.Time
}

type ReleaseEvidence struct {
	Assignment Assignment
	NoWriter   bool
	Detached   bool
}

// Storage retains a pinned volume across compute suspension and replacement.
// Only explicit volume deletion releases its backing. A missing or replaced
// backing must be reported, never silently substituted with an empty volume.
type Storage interface {
	Ensure(context.Context, Allocation) (BackingPin, error)
	Observe(context.Context, BackingPin) (BackingState, error)
	ReleaseEvidence(context.Context, Assignment, BackingPin) (ReleaseEvidence, error)
	Delete(context.Context, BackingPin) (Progress, error)
}
