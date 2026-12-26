package sandboxcontroller

import (
	"context"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/runtimecredentials"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// runtimeCredentialRequests loads the Identity view's answer and the current registration. The
// decision package receives these and has no reader or writer of its own.
func (r *Reconciler) runtimeCredentialRequests(ctx context.Context, sandbox *sandboxapi.Sandbox) (runtimecredentials.Requests, error) {
	identity, err := r.readIdentity(sandbox)
	if err != nil {
		return runtimecredentials.Requests{}, err
	}
	requests := runtimecredentials.Requests{Requester: r.Credentials, Identity: identity}
	if r.watchPending != nil {
		owner := credentialOwner{key: client.ObjectKeyFromObject(sandbox), uid: sandbox.UID}
		requests.OnPending = func(retry time.Duration) { r.watchPending(owner, retry) }
	}
	requests.Record, err = r.Credentials.Inspect(ctx, runtimecredentials.Owner(sandbox))
	if err != nil {
		return requests, err
	}
	// A surviving pass can inspect its successor's registration after
	// losing the advisory lock. Validate the Sandbox after the inspection.
	current, err := r.Rows.Get(ctx, client.ObjectKeyFromObject(sandbox))
	if err != nil {
		return requests, err
	}
	if current.UID != sandbox.UID || current.ResourceVersion != sandbox.ResourceVersion {
		return requests, recordstore.ErrChanged
	}
	return requests, nil
}

func credentialGate(gate *runtimecredentials.Gate) *unready {
	if gate == nil {
		return nil
	}
	return &unready{reason: gate.Reason, message: gate.Message, retryAfter: gate.RetryAfter}
}

func (r *Reconciler) ensureRuntimeCredential(ctx context.Context, sandbox *sandboxapi.Sandbox, w workload, needsRuntime bool) (workload, *unready, error) {
	var template *recordstore.Template
	if w.pod == nil && w.vm == nil && w.vmi == nil && needsRuntime {
		var blocked *unready
		var err error
		template, blocked, err = r.template(ctx, sandbox)
		if err != nil || blocked != nil {
			return w, blocked, err
		}
	}
	requests, err := r.runtimeCredentialRequests(ctx, sandbox)
	if err != nil {
		return w, nil, err
	}
	outcome, err := requests.Decide(ctx, sandbox, runtimecredentials.Workload{Pod: w.pod, VM: w.vm, VMI: w.vmi, Launcher: w.launcher}, needsRuntime, template)
	if err != nil {
		return w, nil, err
	}
	return r.applyRuntimeCredential(ctx, sandbox, w, outcome, requests)
}

// applyRuntimeCredential handles every variant of runtimecredentials.Outcome. Child writes precede
// the binding staged for updateStatus; a failed status write is recovered from the child next time.
func (r *Reconciler) applyRuntimeCredential(ctx context.Context, sandbox *sandboxapi.Sandbox, w workload, outcome runtimecredentials.Outcome, requests runtimecredentials.Requests) (workload, *unready, error) {
	switch outcome := outcome.(type) {
	case runtimecredentials.KeepPublished:
		w.runtimeIncarnationPublished = previouslyPublishedRuntimeIncarnation(sandbox, w)
		return w, credentialGate(outcome.Gate), nil
	case runtimecredentials.Pending:
		return w, credentialGate(&outcome.Gate), nil
	case runtimecredentials.AwaitVMI:
		bound := runtimecredentials.Binding(sandbox)
		bound.Kind, bound.PodUID = sandboxapi.RunnerCredentialKindVM, ""
		bound.LastVMIUID = w.vm.Annotations[runtimecredentials.LastVMIUIDAnnotation]
		w.credentialBinding = &bound
		return w, nil, nil

	case runtimecredentials.Revoke:
		return w, nil, requests.Revoke(ctx, sandbox)
	case runtimecredentials.RecordStart:
		if w.vm != nil {
			if err := r.Kube.recordVMStartCredential(ctx, w.vm, outcome.Issued); err != nil {
				return w, nil, err
			}
		}
		bound := runtimecredentials.Binding(sandbox)
		bound.Kind, bound.PodUID = outcome.Kind, ""
		if w.vm != nil {
			bound.LastVMIUID = w.vm.Annotations[runtimecredentials.LastVMIUIDAnnotation]
		}
		w.credential, w.credentialBinding = outcome.Issued, &bound
		return w, nil, nil
	case runtimecredentials.AcceptPod:
		bound := runtimecredentials.Binding(sandbox)
		bound.Kind, bound.PodUID = sandboxapi.RunnerCredentialKindPod, string(w.pod.UID)
		w.credentialBinding = &bound
		w.credential, w.runtimeIncarnationPublished = outcome.Issued, true
		return w, nil, nil
	case runtimecredentials.AcceptVMI:
		if err := r.Kube.acceptVMICredential(ctx, w.vm, w.vmi); err != nil {
			return w, nil, err
		}
		bound := runtimecredentials.Binding(sandbox)
		bound.Kind, bound.LastVMIUID, bound.PodUID = sandboxapi.RunnerCredentialKindVM, string(w.vmi.UID), ""
		w.credentialBinding = &bound
		w.credential = outcome.Issued
		// An unassigned launcher cannot run a guest. Publish a new route only after
		// node assignment, while running or recovering journals during deletion.
		w.runtimeIncarnationPublished = previouslyPublishedRuntimeIncarnation(sandbox, w) ||
			(w.launcher != nil && w.launcher.Spec.NodeName != "" && (sandboxRunning(sandbox) || !sandbox.DeletionTimestamp.IsZero()))
		return w, nil, nil
	case runtimecredentials.RotateVMI:
		if err := r.Kube.rotateVMICredential(ctx, w.vm); err != nil {
			return w, nil, err
		}
		// Unbinding revokes the recreated VMI's key only after the VM has been halted.
		requests, err := r.runtimeCredentialRequests(ctx, sandbox)
		if err != nil {
			return w, nil, err
		}
		if _, _, err := requests.RequestStart(ctx, sandbox); err != nil {
			return w, nil, err
		}
		return w, &unready{reason: "RunnerCredentialMismatch", message: outcome.Message}, nil
	case runtimecredentials.HaltMismatch:
		if err := r.Kube.haltVM(ctx, w.vm); err != nil {
			return w, nil, err
		}
		return w, &unready{reason: "RunnerCredentialMismatch", message: outcome.Message}, nil
	case runtimecredentials.ReplacePod:
		return r.replaceStalePod(ctx, w, outcome.Message)
	default:
		panic(fmt.Sprintf("unhandled runtime credential outcome %T", outcome))
	}
}

// A Firecracker launcher keeps its checkpoint for the operator to recover.
func (r *Reconciler) replaceStalePod(ctx context.Context, w workload, message string) (workload, *unready, error) {
	if isFirecrackerPod(w.pod) {
		return w, &unready{reason: "RunnerCredentialMismatch", message: message + "; preserving the Firecracker launcher and its checkpoint"}, nil
	}
	if err := r.Kube.deleteIfLive(ctx, w.pod); err != nil {
		return w, nil, err
	}
	return w, &unready{reason: "RunnerCredentialMismatch", message: message + " and is being replaced"}, nil
}
