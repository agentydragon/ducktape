package sandboxcontroller

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/environments/templatespec"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
)

const StateVolumeRecordAnnotation = "agentplane.allegedly.works/state-volume-record"

// The record is created with the PVC, so a restart before the status update recovers its layout.
// +kubebuilder:object:generate=false
type stateVolumeRecord struct {
	Layout templatespec.VolumeLayout `json:"layout"`
}

// ensureStateVolume records a state PVC's layout and identity before a workload can use it.
func (r *Reconciler) ensureStateVolume(ctx context.Context, sandbox *sandboxapi.Sandbox) (*unready, error) {
	pvc, err := r.stateVolume(ctx, sandbox)
	if err != nil {
		return nil, err
	}
	var binding *sandboxapi.StateBinding
	if sandbox.Status.Volumes != nil {
		binding = sandbox.Status.Volumes.State
	}
	if sandbox.Spec.HarnessStoreUID != "" {
		if binding == nil {
			return layoutMismatch("independent harness store has no binding"), nil
		}
		template, blocked, err := r.template(ctx, sandbox)
		if err != nil || blocked != nil {
			return blocked, err
		}
		if template.Spec.StateVolume.Layout != binding.Layout {
			return layoutMismatch("harness store layout differs from the template"), nil
		}
		return checkAttachedClaim(pvc, binding.UID, binding.Layout), nil
	}
	if pvc == nil {
		if binding != nil {
			return layoutMismatch("the recorded state claim is missing"), nil
		}
		template, blocked, err := r.template(ctx, sandbox)
		if err != nil || blocked != nil {
			return blocked, err
		}
		pvc, err = r.createClaim(ctx, sandbox, StateVolumeName(sandbox.Name), template.Spec.StateVolume.Claim,
			StateVolumeRecordAnnotation, stateVolumeRecord{Layout: template.Spec.StateVolume.Layout})
		if err != nil {
			return nil, err
		}
	}
	if pvc == nil {
		return layoutMismatch("state claim disappeared during creation"), nil
	}
	if conflict := claimConflict(pvc, sandbox, "StateVolumeConflict"); conflict != nil {
		return conflict, nil
	}
	if templatespec.ClaimMode(pvc.Spec) != corev1.PersistentVolumeFilesystem {
		return layoutMismatch("the state PVC must remain a Filesystem claim"), nil
	}
	recordText, hasRecord := pvc.Annotations[StateVolumeRecordAnnotation]
	if !hasRecord {
		return layoutMismatch("the state claim has no creation record"), nil
	}
	var recorded stateVolumeRecord
	if err := json.Unmarshal([]byte(recordText), &recorded); err != nil ||
		!((recorded.Layout.Type == templatespec.DirectoryTree && recorded.Layout.Filesystem == "") ||
			(recorded.Layout.Type == templatespec.RawDiskImage && recorded.Layout.Filesystem == "ext4")) {
		return layoutMismatch(fmt.Sprintf("PVC %s has no supported state layout record", pvc.Name)), nil
	}
	// Never reinterpret retained contents when a template changes backend.
	template, blocked, err := r.template(ctx, sandbox)
	if err != nil || blocked != nil {
		return blocked, err
	}
	if !equality.Semantic.DeepEqual(recorded.Layout, template.Spec.StateVolume.Layout) {
		return layoutMismatch("state PVC layout differs from the current template"), nil
	}
	if pvc.UID == "" {
		return layoutMismatch("state claim has no UID"), nil
	}
	current := &sandboxapi.StateBinding{Name: pvc.Name, UID: string(pvc.UID), Layout: recorded.Layout}
	if binding != nil && !equality.Semantic.DeepEqual(binding, current) {
		return layoutMismatch("state claim identity or layout differs from its recorded binding"), nil
	}
	if binding == nil {
		if sandbox.Status.Volumes == nil {
			sandbox.Status.Volumes = &sandboxapi.SandboxVolumes{}
		}
		sandbox.Status.Volumes.State = current
		// Persist the identity before a workload can start; a status conflict leaves the PVC intact.
		if err := r.Rows.WriteStatus(ctx, sandbox); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func stateClaimName(sb *sandboxapi.Sandbox) string {
	if sb.Spec.HarnessStoreUID != "" && sb.Status.Volumes != nil && sb.Status.Volumes.State != nil {
		return sb.Status.Volumes.State.Name
	}
	return StateVolumeName(sb.Name)
}

func workspaceClaimName(sb *sandboxapi.Sandbox) string {
	if sb.Spec.WorkspaceVolumeUID != "" && sb.Status.Volumes != nil && sb.Status.Volumes.Workspace != nil {
		return sb.Status.Volumes.Workspace.Name
	}
	return WorkspaceVolumeName(sb.Name)
}

func checkAttachedClaim(pvc *corev1.PersistentVolumeClaim, uid string, layout templatespec.VolumeLayout) *unready {
	if pvc == nil {
		return layoutMismatch("attached claim is missing")
	}
	if uid == "" || string(pvc.UID) != uid {
		return layoutMismatch("attached claim was replaced")
	}
	if !pvc.DeletionTimestamp.IsZero() || pvc.Status.Phase == corev1.ClaimLost {
		return layoutMismatch("attached claim is terminating or lost")
	}
	// A WaitForFirstConsumer class needs the workload to exist before binding.
	mode := corev1.PersistentVolumeFilesystem
	if layout.Type == templatespec.BlockFilesystem {
		mode = corev1.PersistentVolumeBlock
	}
	if templatespec.ClaimMode(pvc.Spec) != mode {
		return layoutMismatch("attached claim has the wrong volume mode")
	}
	return nil
}
