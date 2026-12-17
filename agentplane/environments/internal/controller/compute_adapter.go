package sandboxcontroller

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/compute"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/kubeobserve"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/environments/workloadtype"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
)

// controllerCompute adapts the Sandbox controller's scoped request to the generic lifecycle
// contract. Kubernetes observations and every workload transition pass through KubernetesBackend.
type controllerCompute struct {
	reconciler        *Reconciler
	sandbox           *sandboxapi.Sandbox
	workload          workload
	running           bool
	gate              *unready
	step              computeStep
	needsRuntime      bool
	blocked           *unready
	credentialGate    *unready
	err               error
	goal              compute.Goal
	capabilityProfile compute.ProfileRevision
	capability        *compute.Capabilities
}

type computeStep uint8

const (
	computeStepCredentials computeStep = iota
	computeStepWorkload
)

func (c *controllerCompute) Capabilities(ctx context.Context, profile compute.ProfileRevision) (compute.Capabilities, error) {
	if c.capability != nil && c.capabilityProfile == profile {
		return *c.capability, nil
	}
	capabilities, err := c.resolveCapabilities(ctx, profile)
	if err != nil {
		return compute.Capabilities{}, err
	}
	c.capabilityProfile = profile
	c.capability = &capabilities
	return capabilities, nil
}

func (c *controllerCompute) resolveCapabilities(ctx context.Context, profile compute.ProfileRevision) (compute.Capabilities, error) {
	capabilities := compute.Capabilities{Managed: true}
	if c.goal == compute.GoalRemoved {
		if c.workload.vm != nil || c.workload.vmi != nil {
			capabilities.WorkloadType = workloadtype.KubeVirtVM
			readiness := c.reconciler.Kube.workloads.TypeReadiness(workloadtype.KubeVirtVM)
			if !readiness.Available {
				capabilities.UnavailableReason = readiness.Reason
				capabilities.UnavailableMessage = readiness.Message
			}
		}
		return capabilities, nil
	}
	if profile.UID == "" || profile.UID != c.sandbox.Spec.TemplateUID || profile.Revision != profile.UID {
		capabilities.UnavailableReason = "TemplateRevisionMismatch"
		capabilities.UnavailableMessage = "Sandbox profile revision does not match its pinned template UID"
		return capabilities, nil
	}
	template, err := c.reconciler.Templates.TemplateByUID(ctx, profile.UID)
	if errors.Is(err, recordstore.ErrTemplateNotFound) {
		capabilities.UnavailableReason = "TemplateNotFound"
		capabilities.UnavailableMessage = "the Sandbox's pinned template profile is no longer available"
		return capabilities, nil
	}
	if err != nil {
		return compute.Capabilities{}, err
	}
	workload, err := templatespec.WorkloadTypeOf(&template.Spec)
	if err != nil {
		capabilities.UnavailableReason = "TemplateInvalid"
		capabilities.UnavailableMessage = fmt.Sprintf("template %s is invalid: %v", template.Name, err)
		return capabilities, nil
	}
	capabilities.WorkloadType = workload
	readiness := c.reconciler.Kube.workloads.TypeReadiness(workload)
	if !readiness.Available {
		capabilities.UnavailableReason = readiness.Reason
		capabilities.UnavailableMessage = readiness.Message
	}
	if workload == workloadtype.Firecracker {
		capabilities.Continuity = compute.Continuity{WritableFilesystem: true, LiveProcesses: true}
	}
	capabilities.StorageLayouts = append(capabilities.StorageLayouts, string(template.Spec.StateVolume.Layout.Type))
	if volume := template.Spec.WorkspaceVolume; volume != nil && !slices.Contains(capabilities.StorageLayouts, string(volume.Layout.Type)) {
		capabilities.StorageLayouts = append(capabilities.StorageLayouts, string(volume.Layout.Type))
	}
	return capabilities, nil
}

// Use the same snapshot for admission and convergence. An empty cache
// observation stays Unknown; it cannot establish authoritative absence.
func (c *controllerCompute) Observe(_ context.Context, assignment compute.Assignment) (compute.ComputeState, error) {
	w := c.workload
	observed := kubeobserve.Workload{Pod: w.pod, VM: w.vm, VMI: w.vmi, Launcher: w.launcher}
	return observed.State(assignment), nil
}

func (c *controllerCompute) Reconcile(ctx context.Context, intent compute.Intent) (compute.Progress, error) {
	assignment := compute.Assignment{EnvironmentUID: string(c.sandbox.UID), Installation: c.sandbox.Namespace, Epoch: string(c.sandbox.UID)}
	if intent.Assignment != assignment {
		return compute.Progress{}, lifecycle.ErrIncompleteObservation
	}
	if intent.Goal == compute.GoalRemoved {
		if c.step != computeStepWorkload {
			return compute.Progress{}, errors.New("compute removal is not valid during credential reconciliation")
		}
		c.blocked, c.err = c.reconciler.Kube.teardown(ctx, c.sandbox, c.workload)
		return compute.Progress{Kind: compute.ProgressSubmitted}, nil
	}
	if (intent.Goal == compute.GoalRunning) != c.running {
		return compute.Progress{}, errors.New("compute intent does not match the active Sandbox reconciliation")
	}
	switch c.step {
	case computeStepCredentials:
		c.workload, c.credentialGate, c.err = c.reconciler.ensureRuntimeCredential(ctx, c.sandbox, c.workload, c.needsRuntime)
	case computeStepWorkload:
		c.workload, c.blocked, c.err = c.reconciler.Kube.reconcileWorkload(ctx, c.reconciler, c.sandbox, c.workload, c.running, c.gate)
	default:
		return compute.Progress{}, errors.New("unknown Kubernetes compute step")
	}
	return compute.Progress{Kind: compute.ProgressSubmitted}, nil
}

func (r *Reconciler) reconcileComputeCredentials(ctx context.Context, sandbox *sandboxapi.Sandbox, w workload, needsRuntime bool) (workload, *unready, error) {
	backend := &controllerCompute{reconciler: r, sandbox: sandbox, workload: w, step: computeStepCredentials, needsRuntime: needsRuntime}
	return backend.run(ctx, computeGoal(sandboxRunning(sandbox)))
}

func computeGoal(running bool) compute.Goal {
	if running {
		return compute.GoalRunning
	}
	return compute.GoalSuspended
}

func (r *Reconciler) reconcileCompute(ctx context.Context, sandbox *sandboxapi.Sandbox, w workload, running bool, gate *unready) (workload, *unready, error) {
	backend := &controllerCompute{reconciler: r, sandbox: sandbox, workload: w, gate: gate, step: computeStepWorkload}
	return backend.run(ctx, computeGoal(running))
}

func (r *Reconciler) reconcileComputeRemoval(ctx context.Context, sandbox *sandboxapi.Sandbox, w workload) (*unready, error) {
	backend := &controllerCompute{reconciler: r, sandbox: sandbox, workload: w, step: computeStepWorkload}
	_, blocked, err := backend.run(ctx, compute.GoalRemoved)
	return blocked, err
}

func (c *controllerCompute) run(ctx context.Context, goal compute.Goal) (workload, *unready, error) {
	sandbox := c.sandbox
	if sandbox.Spec.TemplateUID == "" {
		return c.workload, &unready{reason: "TemplateNotFound", message: "Sandbox has no recorded UID for template " + sandbox.Spec.Template}, nil
	}
	c.running = goal == compute.GoalRunning
	c.goal = goal
	profile := compute.ProfileRevision{UID: sandbox.Spec.TemplateUID, Revision: sandbox.Spec.TemplateUID}
	capabilities, err := c.Capabilities(ctx, profile)
	if err != nil {
		return c.workload, nil, err
	}
	requirements := computeRequirements(sandbox, c.workload)
	requirements.WorkloadType = capabilities.WorkloadType
	if goal == compute.GoalRemoved {
		requirements.WorkloadType = workloadtype.Unknown
		requirements.Continuity = compute.Continuity{}
		requirements.NeedsStorage = false
		requirements.StorageLayout = ""
	}
	intent := compute.Intent{
		Assignment: compute.Assignment{EnvironmentUID: string(sandbox.UID), Installation: sandbox.Namespace, Epoch: string(sandbox.UID)},
		Generation: uint64(max(sandbox.Generation, 0)), Goal: goal, Preserve: requirements.Continuity,
	}
	progress, err := (lifecycle.Engine{Compute: c}).Reconcile(ctx, profile, requirements, intent)
	if errors.Is(err, lifecycle.ErrIncompleteObservation) {
		return c.workload, &unready{reason: "ComputeObservationIncomplete", message: err.Error(), retryAfter: 2 * time.Second}, nil
	}
	if err != nil {
		return c.workload, nil, err
	}
	if progress.Kind == compute.ProgressBlocked || progress.Kind == compute.ProgressWaiting {
		return c.workload, &unready{reason: progress.Reason, message: progress.Message, retryAfter: progress.RetryAfter}, nil
	}
	if c.step == computeStepCredentials {
		return c.workload, c.credentialGate, c.err
	}
	return c.workload, c.blocked, c.err
}

func (r *Reconciler) validateCompute(ctx context.Context, sandbox *sandboxapi.Sandbox, w workload) (*unready, error) {
	backend := &controllerCompute{reconciler: r, sandbox: sandbox, workload: w}
	profile := compute.ProfileRevision{UID: sandbox.Spec.TemplateUID, Revision: sandbox.Spec.TemplateUID}
	capabilities, err := backend.Capabilities(ctx, profile)
	if err != nil {
		return nil, err
	}
	requirements := computeRequirements(sandbox, w)
	requirements.WorkloadType = capabilities.WorkloadType
	err = (lifecycle.Engine{Compute: backend}).Validate(ctx, profile, requirements)
	if errors.Is(err, compute.ErrUnsupportedLifecycle) {
		return &unready{reason: "UnsupportedLifecycle", message: err.Error()}, nil
	}
	var unavailable *compute.WorkloadTypeUnavailableError
	if errors.As(err, &unavailable) {
		return &unready{reason: unavailable.Reason, message: unavailable.Error()}, nil
	}
	return nil, err
}

// Firecracker checkpoints the writable guest disk together with memory.
// Cold Pod and VM restarts retain only explicitly attached volumes.
func checkpointContinuity(sandbox *sandboxapi.Sandbox, w workload) compute.Continuity {
	volumes := sandbox.Status.Volumes
	if isFirecrackerPod(w.pod) || (volumes != nil && volumes.State != nil && volumes.State.Layout.Type == templatespec.RawDiskImage) {
		return compute.Continuity{WritableFilesystem: true, LiveProcesses: true}
	}
	return compute.Continuity{}
}

func computeRequirements(sandbox *sandboxapi.Sandbox, w workload) compute.Requirements {
	requirements := compute.Requirements{Control: compute.ControlManaged, Continuity: checkpointContinuity(sandbox, w)}
	if volumes := sandbox.Status.Volumes; volumes != nil && volumes.State != nil {
		requirements.NeedsStorage = true
		requirements.StorageLayout = string(volumes.State.Layout.Type)
	}
	return requirements
}

func (k *KubernetesBackend) reconcileWorkload(ctx context.Context, r *Reconciler, sandbox *sandboxapi.Sandbox, w workload, running bool, gate *unready) (workload, *unready, error) {
	if isFirecrackerPod(w.pod) {
		blocked, err := r.convergeFirecracker(ctx, sandbox, w.pod, running)
		return w, blocked, err
	}
	return r.converge(ctx, sandbox, w, running, gate)
}

var _ compute.Compute = (*controllerCompute)(nil)
