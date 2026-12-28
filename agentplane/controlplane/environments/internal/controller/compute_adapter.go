package sandboxcontroller

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/compute"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/kubeobserve"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
)

// controllerCompute adapts the Sandbox controller's scoped request to the generic lifecycle
// contract. Kubernetes observations and every workload transition pass through KubernetesBackend.
type controllerCompute struct {
	reconciler     *Reconciler
	environment    *environmentapi.Environment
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
		Managed: true,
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
	assignment := compute.Assignment{EnvironmentUID: string(c.environment.UID), Installation: c.environment.Namespace, Epoch: string(c.environment.UID)}
	if intent.Assignment != assignment {
		return compute.Progress{}, lifecycle.ErrIncompleteObservation
	}
	if intent.Goal == compute.GoalRemoved {
		if c.step != computeStepWorkload {
			return compute.Progress{}, errors.New("compute removal is not valid during credential reconciliation")
		}
		c.blocked, c.err = c.reconciler.Kube.teardown(ctx, c.environment, c.workload)
		return compute.Progress{Kind: compute.ProgressSubmitted}, nil
	}
	if (intent.Goal == compute.GoalRunning) != c.running {
		return compute.Progress{}, errors.New("compute intent does not match the active Sandbox reconciliation")
	}
	switch c.step {
	case computeStepCredentials:
		c.workload, c.credentialGate, c.err = c.reconciler.ensureRuntimeCredential(ctx, c.environment, c.workload, c.needsRuntime)
	case computeStepWorkload:
		c.workload, c.blocked, c.err = c.reconciler.Kube.reconcileWorkload(ctx, c.reconciler, c.environment, c.workload, c.running, c.gate)
	default:
		return compute.Progress{}, errors.New("unknown Kubernetes compute step")
	}
	return compute.Progress{Kind: compute.ProgressSubmitted}, nil
}

func (r *Reconciler) reconcileComputeCredentials(ctx context.Context, environment *environmentapi.Environment, w workload, needsRuntime bool) (workload, *unready, error) {
	backend := &controllerCompute{reconciler: r, environment: environment, workload: w, step: computeStepCredentials, needsRuntime: needsRuntime}
	w, gate, err := backend.run(ctx, computeGoal(environmentRunning(environment)))
	// Normal starts and deletion-time recovery both need the new credential
	// pinned before compute starts. While issuance is pending or a VM awaits
	// its instance, leave the previous launch intact.
	if err != nil || gate != nil || w.credential.ID == "" {
		return w, gate, err
	}
	gate, err = r.Kube.ensureLaunch(ctx, environment, w.credential)
	return w, gate, err
}

func computeGoal(running bool) compute.Goal {
	if running {
		return compute.GoalRunning
	}
	return compute.GoalSuspended
}

func (r *Reconciler) reconcileCompute(ctx context.Context, environment *environmentapi.Environment, w workload, running bool, gate *unready) (workload, *unready, error) {
	backend := &controllerCompute{reconciler: r, environment: environment, workload: w, gate: gate, step: computeStepWorkload}
	return backend.run(ctx, computeGoal(running))
}

func (r *Reconciler) reconcileComputeRemoval(ctx context.Context, environment *environmentapi.Environment, w workload) (*unready, error) {
	// Unresolved references never bind by name. There is no profile to
	// validate, but the controller may already have created a launch ConfigMap.
	if _, ok := computeProfile(environment); !ok {
		return r.Kube.teardown(ctx, environment, w)
	}
	backend := &controllerCompute{reconciler: r, environment: environment, workload: w, step: computeStepWorkload}
	_, blocked, err := backend.run(ctx, compute.GoalRemoved)
	return blocked, err
}

// computeProfile is what defines the Environment's compute; ok is false when its template reference is unresolved.
// Both forms are immutable, so the UID also serves as the revision.
func computeProfile(environment *environmentapi.Environment) (profile compute.ProfileRevision, ok bool) {
	uid := environment.Spec.TemplateUID
	if environment.Spec.KubernetesPod != nil {
		uid = string(environment.UID)
	}
	return compute.ProfileRevision{UID: uid, Revision: uid}, uid != ""
}

func (c *controllerCompute) run(ctx context.Context, goal compute.Goal) (workload, *unready, error) {
	environment := c.environment
	profile, ok := computeProfile(environment)
	if !ok {
		return c.workload, &unready{reason: "TemplateNotFound", message: "Sandbox has no recorded UID for template " + environment.Spec.Template}, nil
	}
	c.running = goal == compute.GoalRunning
	requirements := computeRequirements(environment, c.workload)
	intent := compute.Intent{
		Assignment: compute.Assignment{EnvironmentUID: string(environment.UID), Installation: environment.Namespace, Epoch: string(environment.UID)},
		Generation: uint64(max(environment.Generation, 0)), Goal: goal, Preserve: requirements.Continuity,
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

func (r *Reconciler) validateCompute(ctx context.Context, environment *environmentapi.Environment, w workload) (*unready, error) {
	backend := &controllerCompute{reconciler: r, environment: environment, workload: w}
	profile, _ := computeProfile(environment)
	err := (lifecycle.Engine{Compute: backend}).Validate(ctx, profile, computeRequirements(environment, w))
	if errors.Is(err, compute.ErrUnsupportedLifecycle) {
		return &unready{reason: "UnsupportedLifecycle", message: err.Error()}, nil
	}
	return nil, err
}

func computeRequirements(environment *environmentapi.Environment, w workload) compute.Requirements {
	requirements := compute.Requirements{Control: compute.ControlManaged}
	if volumes := environment.Status.Volumes; volumes != nil && volumes.State != nil {
		requirements.NeedsStorage = true
		requirements.StorageLayout = string(volumes.State.Layout.Type)
	}
	return requirements
}

func (k *KubernetesBackend) reconcileWorkload(ctx context.Context, r *Reconciler, environment *environmentapi.Environment, w workload, running bool, gate *unready) (workload, *unready, error) {
	return r.converge(ctx, environment, w, running, gate)
}

var _ compute.Compute = (*controllerCompute)(nil)
