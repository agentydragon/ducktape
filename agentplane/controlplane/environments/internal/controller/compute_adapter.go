package sandboxcontroller

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/compute"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/kubeobserve"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
)

// controllerCompute adapts the Sandbox controller's scoped request to the generic lifecycle
// contract. Kubernetes observations and every workload transition pass through KubernetesBackend.
type controllerCompute struct {
	reconciler     *Reconciler
	sandbox        *sandboxapi.Sandbox
	workload       workload
	running        bool
	gate           *unready
	step           computeStep
	needsRuntime   bool
	blocked        *unready
	credentialGate *unready
	err            error
}

type computeStep uint8

const (
	computeStepCredentials computeStep = iota
	computeStepWorkload
)

func (c *controllerCompute) Capabilities(context.Context, compute.ProfileRevision) (compute.Capabilities, error) {
	return compute.Capabilities{
		Managed:    true,
		Continuity: checkpointContinuity(c.sandbox, c.workload),
		StorageLayouts: []string{
			string(templatespec.DirectoryTree), string(templatespec.RawDiskImage), string(templatespec.BlockFilesystem),
		},
	}, nil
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
	// Unresolved references never bind by name. There is no profile to
	// validate, but the controller may already have created a launch ConfigMap.
	if sandbox.Spec.TemplateUID == "" {
		return r.Kube.teardown(ctx, sandbox, w)
	}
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
	requirements := computeRequirements(sandbox, c.workload)
	profile := compute.ProfileRevision{UID: sandbox.Spec.TemplateUID, Revision: sandbox.Spec.TemplateUID}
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
	err := (lifecycle.Engine{Compute: backend}).Validate(ctx,
		compute.ProfileRevision{UID: sandbox.Spec.TemplateUID, Revision: sandbox.Spec.TemplateUID}, computeRequirements(sandbox, w))
	if errors.Is(err, compute.ErrUnsupportedLifecycle) {
		return &unready{reason: "UnsupportedLifecycle", message: err.Error()}, nil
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
		// A wake restores the old guest, including its in-memory credentials.
		// A missing Identity or mismatched credential must keep it checkpointed.
		if running && gate != nil && w.pod.Annotations[FirecrackerRunningAnnotation] != "true" {
			return w, gate, nil
		}
		blocked, err := r.convergeFirecracker(ctx, sandbox, w.pod, running)
		return w, blocked, err
	}
	return r.converge(ctx, sandbox, w, running, gate)
}

var _ compute.Compute = (*controllerCompute)(nil)
