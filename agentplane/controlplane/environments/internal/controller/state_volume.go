package sandboxcontroller

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/volumebacking"
	"github.com/google/uuid"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
)

const (
	StateVolumeRecordAnnotation   = "agentplane.allegedly.works/state-volume-record"
	RuntimeVolumeRecordAnnotation = "agentplane.allegedly.works/runtime-volume-record"
)

// The record is created with the PVC, so a restart before the status update recovers its layout.
// +kubebuilder:object:generate=false
type stateVolumeRecord struct {
	Layout templatespec.VolumeLayout `json:"layout"`
}

// ensureStateVolume records a state PVC's layout and identity before a workload can use it.
func (r *Reconciler) ensureStateVolume(ctx context.Context, sandbox *sandboxapi.Sandbox) (*unready, error) {
	pvc, err := r.Kube.stateVolume(ctx, sandbox)
	if err != nil {
		return nil, err
	}
	var binding *sandboxapi.StateBinding
	if sandbox.Status.Volumes != nil {
		binding = sandbox.Status.Volumes.State
	}
	// A stop uses the recorded volume and rendered workload. The template
	// may have changed or disappeared since launch.
	stopping := binding != nil && sandbox.DeletionTimestamp.IsZero() && !sandboxRunning(sandbox)
	if sandbox.Spec.HarnessStoreUID != "" {
		if stopping {
			return checkAttachedClaim(pvc, binding.UID, binding.Layout), nil
		}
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
	return r.ensureOwnClaim(ctx, sandbox, pvc, ownClaim{
		role: "state", name: StateVolumeName(sandbox.Name), annotation: StateVolumeRecordAnnotation, conflict: "StateVolumeConflict",
		volume:  func(t *recordstore.Template) templatespec.StateVolume { return t.Spec.StateVolume },
		binding: func(v *sandboxapi.SandboxVolumes) **sandboxapi.StateBinding { return &v.State },
	})
}

// ensureRuntimeVolume records the Sandbox's own Runtime PVC. Unlike the state claim, it is never an
// independent Volume: it holds what the Sandbox's Environment Runtime keeps for itself.
func (r *Reconciler) ensureRuntimeVolume(ctx context.Context, sandbox *sandboxapi.Sandbox) (*unready, error) {
	pvc, err := r.Kube.claim(ctx, sandbox, RuntimeVolumeName(sandbox.Name))
	if err != nil {
		return nil, err
	}
	return r.ensureOwnClaim(ctx, sandbox, pvc, ownClaim{
		role: "Runtime", name: RuntimeVolumeName(sandbox.Name), annotation: RuntimeVolumeRecordAnnotation, conflict: "RuntimeVolumeConflict",
		volume:  func(t *recordstore.Template) templatespec.StateVolume { return t.Spec.RuntimeVolume },
		binding: func(v *sandboxapi.SandboxVolumes) **sandboxapi.StateBinding { return &v.Runtime },
	})
}

// ownClaim is a retained claim the controller creates for the Sandbox, with its layout recorded on it.
// +kubebuilder:object:generate=false
type ownClaim struct {
	role, name, annotation, conflict string
	volume                           func(*recordstore.Template) templatespec.StateVolume
	binding                          func(*sandboxapi.SandboxVolumes) **sandboxapi.StateBinding
}

// ensureOwnClaim creates the claim if it was never recorded, then checks it against its creation record and the
// template, and persists its identity before a workload can use it.
func (r *Reconciler) ensureOwnClaim(ctx context.Context, sandbox *sandboxapi.Sandbox, pvc *corev1.PersistentVolumeClaim, c ownClaim) (*unready, error) {
	var binding *sandboxapi.StateBinding
	if sandbox.Status.Volumes != nil {
		binding = *c.binding(sandbox.Status.Volumes)
	}
	// A stop uses the recorded volume and rendered workload. The template
	// may have changed or disappeared since launch.
	stopping := binding != nil && sandbox.DeletionTimestamp.IsZero() && !sandboxRunning(sandbox)
	if pvc == nil {
		if binding != nil {
			return layoutMismatch(fmt.Sprintf("the recorded %s claim is missing", c.role)), nil
		}
		template, blocked, err := r.template(ctx, sandbox)
		if err != nil || blocked != nil {
			return blocked, err
		}
		volume := c.volume(template)
		pvc, err = r.Kube.createClaim(ctx, sandbox, c.name, volume.Claim, c.annotation, stateVolumeRecord{Layout: volume.Layout})
		if err != nil {
			return nil, err
		}
	}
	if pvc == nil {
		return layoutMismatch(fmt.Sprintf("%s claim disappeared during creation", c.role)), nil
	}
	if conflict := claimConflict(pvc, sandbox, c.conflict); conflict != nil {
		return conflict, nil
	}
	if templatespec.ClaimMode(pvc.Spec) != corev1.PersistentVolumeFilesystem {
		return layoutMismatch(fmt.Sprintf("the %s PVC must remain a Filesystem claim", c.role)), nil
	}
	recordText, hasRecord := pvc.Annotations[c.annotation]
	if !hasRecord {
		return layoutMismatch(fmt.Sprintf("the %s claim has no creation record", c.role)), nil
	}
	var recorded stateVolumeRecord
	if err := json.Unmarshal([]byte(recordText), &recorded); err != nil ||
		!((recorded.Layout.Type == templatespec.DirectoryTree && recorded.Layout.Filesystem == "") ||
			(recorded.Layout.Type == templatespec.RawDiskImage && recorded.Layout.Filesystem == "ext4")) {
		return layoutMismatch(fmt.Sprintf("PVC %s has no supported %s layout record", pvc.Name, c.role)), nil
	}
	if !stopping {
		// Never reinterpret retained contents when a template changes backend.
		template, blocked, err := r.template(ctx, sandbox)
		if err != nil || blocked != nil {
			return blocked, err
		}
		if !equality.Semantic.DeepEqual(recorded.Layout, c.volume(template).Layout) {
			return layoutMismatch(fmt.Sprintf("%s PVC layout differs from the current template", c.role)), nil
		}
	}
	if pvc.UID == "" {
		return layoutMismatch(fmt.Sprintf("%s claim has no UID", c.role)), nil
	}
	current := &sandboxapi.StateBinding{Name: pvc.Name, UID: string(pvc.UID), Layout: recorded.Layout}
	if binding != nil && !equality.Semantic.DeepEqual(binding, current) {
		return layoutMismatch(fmt.Sprintf("%s claim identity or layout differs from its recorded binding", c.role)), nil
	}
	if binding == nil {
		if sandbox.Status.Volumes == nil {
			sandbox.Status.Volumes = &sandboxapi.SandboxVolumes{}
		}
		*c.binding(sandbox.Status.Volumes) = current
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

// Bind newly reserved defaults before any workload can use them. A crash
// between pinning a PVC and writing status replays the same pin.
func (r *Reconciler) bindDefaults(ctx context.Context, sb *sandboxapi.Sandbox) (bool, error) {
	bind := func(raw string, purpose recordstore.VolumePurpose) (recordstore.Volume, *recordstore.ClaimPin, error) {
		id, err := uuid.Parse(raw)
		if err != nil {
			return recordstore.Volume{}, nil, err
		}
		v, _, err := r.Rows.Volume(ctx, id)
		if err != nil {
			return v, nil, err
		}
		if v.Purpose != purpose {
			return v, nil, recordstore.ErrVolumeConflict
		}
		pin, err := volumebacking.Provision(ctx, r.Rows, r.Kube.uncached, r.Kube.client, sb.Namespace, v)
		return v, pin, err
	}
	b := sb.Status.Volumes
	if b == nil {
		b = &sandboxapi.SandboxVolumes{}
	}
	changed := false
	if raw := sb.Spec.HarnessStoreUID; raw != "" && b.State == nil {
		v, pin, err := bind(raw, recordstore.HarnessStore)
		if err != nil {
			return false, err
		}
		b.State = &sandboxapi.StateBinding{Name: pin.Name, UID: pin.UID, Layout: v.Layout}
		changed = true
	}
	if raw := sb.Spec.WorkspaceVolumeUID; raw != "" && b.Workspace == nil {
		v, pin, err := bind(raw, recordstore.Workspace)
		if err != nil {
			return false, err
		}
		b.Workspace = &sandboxapi.WorkspaceBinding{Name: pin.Name, UID: pin.UID, Layout: v.Layout}
		changed = true
	}
	if !changed {
		return false, nil
	}
	sb.Status.Volumes = b
	return true, r.Rows.WriteStatus(ctx, sb)
}
