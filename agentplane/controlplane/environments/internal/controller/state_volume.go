package sandboxcontroller

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/volumebacking"
	"github.com/google/uuid"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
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
func (r *Reconciler) ensureStateVolume(ctx context.Context, environment *environmentapi.Environment, w *workload) (*unready, error) {
	var binding *environmentapi.StateBinding
	if environment.Status.Volumes != nil {
		binding = environment.Status.Volumes.State
	}
	// A stop uses the recorded volume and rendered workload. The template
	// may have changed or disappeared since launch.
	stopping := binding != nil && environment.DeletionTimestamp.IsZero() && !environmentRunning(environment)
	var volume *templatespec.StateVolume
	if !stopping {
		template, blocked, err := r.template(ctx, environment)
		if err != nil || blocked != nil {
			return blocked, err
		}
		w.template = template
		volume = &template.Spec.StateVolume
	}
	if environment.Spec.HarnessStoreUID != "" {
		pvc, err := r.Kube.stateVolume(ctx, environment)
		if err != nil {
			return nil, err
		}
		if stopping {
			return checkAttachedClaim(pvc, binding.UID, binding.Layout), nil
		}
		if binding == nil {
			return layoutMismatch("independent harness store has no binding"), nil
		}
		if volume.Layout != binding.Layout {
			return layoutMismatch("harness store layout differs from the template"), nil
		}
		return checkAttachedClaim(pvc, binding.UID, binding.Layout), nil
	}
	return r.ensureOwnClaim(ctx, environment, ownClaim{
		role: "state", name: StateVolumeName(environment.Name), annotation: StateVolumeRecordAnnotation, conflict: "StateVolumeConflict",
		volume:  volume,
		binding: func(v *environmentapi.EnvironmentVolumes) **environmentapi.StateBinding { return &v.State },
	})
}

// ensureRuntimeVolume records the Sandbox's own Runtime PVC. Unlike the state claim, it is never an
// independent Volume: it holds what the Sandbox's Environment Runtime keeps for itself.
func (r *Reconciler) ensureRuntimeVolume(ctx context.Context, environment *environmentapi.Environment, w *workload) (*unready, error) {
	// An existing Pod must be able to seal using its rendered volumes even after a template
	// change or deletion. A binding from an earlier incarnation can outlive its attachment.
	if w.pod != nil && !slices.ContainsFunc(w.pod.Spec.Volumes, func(v corev1.Volume) bool {
		return v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == RuntimeVolumeName(environment.Name)
	}) {
		return nil, nil
	}
	stopping := environment.DeletionTimestamp.IsZero() && !environmentRunning(environment)
	if stopping && w.pod == nil && w.vm == nil && environment.Status.OperatingMode == environmentapi.OperatingModeSuspended {
		// The workload is gone. A previous, unused binding must not hold up suspension.
		return nil, nil
	}
	var volume *templatespec.StateVolume
	if !stopping || environment.Status.Volumes == nil || environment.Status.Volumes.Runtime == nil {
		if w.template == nil {
			template, blocked, err := r.template(ctx, environment)
			if err != nil || blocked != nil {
				return blocked, err
			}
			w.template = template
		}
		volume = w.template.Spec.RuntimeVolume
		if volume == nil {
			// Keep any previous claim and its UID pin for reuse or final teardown.
			return nil, nil
		}
	}
	return r.ensureOwnClaim(ctx, environment, ownClaim{
		role: "Runtime", name: RuntimeVolumeName(environment.Name), annotation: RuntimeVolumeRecordAnnotation, conflict: "RuntimeVolumeConflict",
		volume:  volume,
		binding: func(v *environmentapi.EnvironmentVolumes) **environmentapi.StateBinding { return &v.Runtime },
	})
}

// ownClaim is a retained claim the controller creates for the Sandbox, with its layout recorded on it.
// +kubebuilder:object:generate=false
type ownClaim struct {
	role, name, annotation, conflict string
	volume                           *templatespec.StateVolume // nil when stopping with a recorded binding
	binding                          func(*environmentapi.EnvironmentVolumes) **environmentapi.StateBinding
}

// ensureOwnClaim creates the claim if it was never recorded, then checks it against its creation record and the
// template, and persists its identity before a workload can use it.
func (r *Reconciler) ensureOwnClaim(ctx context.Context, environment *environmentapi.Environment, c ownClaim) (*unready, error) {
	var binding *environmentapi.StateBinding
	if environment.Status.Volumes != nil {
		binding = *c.binding(environment.Status.Volumes)
	}
	pvc, err := r.Kube.claim(ctx, environment, c.name)
	if err != nil {
		return nil, err
	}
	if pvc == nil {
		if binding != nil {
			return layoutMismatch(fmt.Sprintf("the recorded %s claim is missing", c.role)), nil
		}
		pvc, err = r.Kube.createClaim(ctx, environment, c.name, c.volume.Claim, c.annotation, stateVolumeRecord{Layout: c.volume.Layout})
		if err != nil {
			return nil, err
		}
	}
	if pvc == nil {
		return layoutMismatch(fmt.Sprintf("%s claim disappeared during creation", c.role)), nil
	}
	if conflict := claimConflict(pvc, environment, c.conflict); conflict != nil {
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
	// Never reinterpret retained contents when a template changes backend.
	if c.volume != nil && !equality.Semantic.DeepEqual(recorded.Layout, c.volume.Layout) {
		return layoutMismatch(fmt.Sprintf("%s PVC layout differs from the current template", c.role)), nil
	}
	if pvc.UID == "" {
		return layoutMismatch(fmt.Sprintf("%s claim has no UID", c.role)), nil
	}
	current := &environmentapi.StateBinding{Name: pvc.Name, UID: string(pvc.UID), Layout: recorded.Layout}
	if binding != nil && !equality.Semantic.DeepEqual(binding, current) {
		return layoutMismatch(fmt.Sprintf("%s claim identity or layout differs from its recorded binding", c.role)), nil
	}
	if binding == nil {
		if environment.Status.Volumes == nil {
			environment.Status.Volumes = &environmentapi.EnvironmentVolumes{}
		}
		*c.binding(environment.Status.Volumes) = current
		// Persist the identity before a workload can start; a status conflict leaves the PVC intact.
		if err := r.Rows.WriteStatus(ctx, environment); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func stateClaimName(sb *environmentapi.Environment) string {
	if sb.Spec.HarnessStoreUID != "" && sb.Status.Volumes != nil && sb.Status.Volumes.State != nil {
		return sb.Status.Volumes.State.Name
	}
	return StateVolumeName(sb.Name)
}

func workspaceClaimName(sb *environmentapi.Environment) string {
	if sb.Spec.WorkspaceVolumeUID != "" && sb.Status.Volumes != nil && sb.Status.Volumes.Workspace != nil {
		return sb.Status.Volumes.Workspace.Name
	}
	return WorkspaceVolumeName(sb.Name)
}

// Bind newly reserved defaults before any workload can use them. A crash
// between pinning a PVC and writing status replays the same pin.
func (r *Reconciler) bindDefaults(ctx context.Context, sb *environmentapi.Environment) (bool, error) {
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
		b = &environmentapi.EnvironmentVolumes{}
	}
	changed := false
	if raw := sb.Spec.HarnessStoreUID; raw != "" && b.State == nil {
		v, pin, err := bind(raw, recordstore.HarnessStore)
		if err != nil {
			return false, err
		}
		b.State = &environmentapi.StateBinding{Name: pin.Name, UID: pin.UID, Layout: v.Layout}
		changed = true
	}
	if raw := sb.Spec.WorkspaceVolumeUID; raw != "" && b.Workspace == nil {
		v, pin, err := bind(raw, recordstore.Workspace)
		if err != nil {
			return false, err
		}
		b.Workspace = &environmentapi.WorkspaceBinding{Name: pin.Name, UID: pin.UID, Layout: v.Layout}
		changed = true
	}
	if !changed {
		return false, nil
	}
	sb.Status.Volumes = b
	return true, r.Rows.WriteStatus(ctx, sb)
}
