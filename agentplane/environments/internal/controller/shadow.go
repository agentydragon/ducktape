package sandboxcontroller

import (
	"context"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/kubeobserve"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ShadowDecision describes potential workload changes before identity, credential,
// workspace and lifecycle gates. A candidate is never authorization to act.
type ShadowDecision struct {
	Action         string
	Reason         string
	IncarnationUID string
	Finalizers     []string
	Deleting       bool
}

type templateReader interface {
	TemplateByUID(context.Context, string) (recordstore.Template, error)
}

// ShadowWorkload has no writer, Runtime client, credential issuer or Lease.
func ShadowWorkload(ctx context.Context, reader client.Reader, rows templateReader, sb *sandboxapi.Sandbox, kubeVirt bool) (ShadowDecision, error) {
	observed, err := kubeobserve.Read(ctx, reader, sb, kubeVirt)
	if err != nil {
		return ShadowDecision{}, err
	}
	w := workload{pod: observed.Pod, vm: observed.VM, vmi: observed.VMI, launcher: observed.Launcher}
	out := ShadowDecision{Finalizers: sb.Finalizers, Deleting: !sb.DeletionTimestamp.IsZero()}
	if pod := w.incarnation(); pod != nil {
		out.IncarnationUID = string(pod.UID)
	}
	if volumes := sb.Status.Volumes; volumes != nil {
		check := func(name, uid string) error {
			var pvc corev1.PersistentVolumeClaim
			if err := reader.Get(ctx, client.ObjectKey{Namespace: sb.Namespace, Name: name}, &pvc); err != nil {
				return err
			}
			if uid == "" || string(pvc.UID) != uid {
				return fmt.Errorf("PVC %s does not match recorded UID", name)
			}
			return nil
		}
		if state := volumes.State; state != nil {
			if err := check(state.Name, state.UID); err != nil {
				return out, err
			}
		}
		if workspace := volumes.Workspace; workspace != nil {
			if err := check(workspace.Name, workspace.UID); err != nil {
				return out, err
			}
		}
	}
	if out.Deleting {
		out.Action = "review-teardown"
		return out, nil
	}
	if pin := sb.Status.Incarnation; pin != nil && pin.UID != out.IncarnationUID {
		out.Action = "review-incarnation"
		out.Reason = "published incarnation missing or changed"
		return out, nil
	}
	decision := decideWorkload(sb, w, sandboxRunning(sb), nil, nil, kubeVirt)
	if decision.action == loadTemplate {
		template, err := rows.TemplateByUID(ctx, sb.Spec.TemplateUID)
		if err != nil {
			return out, err
		}
		if blocked := validTemplate(&template); blocked != nil {
			out.Action, out.Reason = "blocked", blocked.reason
			return out, nil
		}
		decision = decideWorkload(sb, w, sandboxRunning(sb), nil, &template, kubeVirt)
	}
	switch decision.action {
	case keepWorkload:
		out.Action = "keep"
		if decision.status != nil {
			out.Action = "blocked"
		}
	case stopWorkload:
		out.Action = "stop"
		if w.pod == nil && w.vm == nil && w.vmi == nil {
			out.Action = "keep"
		}
	case replaceIncarnation:
		out.Action = "replace"
	case removeHaltedVM:
		out.Action = "remove-halted-vm"
	case launchVM:
		out.Action = "launch-vm"
	case launchPod:
		out.Action = "launch-pod"
	default:
		return out, fmt.Errorf("unresolved workload action %d", decision.action)
	}
	if decision.status != nil {
		out.Reason = decision.status.reason
	}
	return out, nil
}
