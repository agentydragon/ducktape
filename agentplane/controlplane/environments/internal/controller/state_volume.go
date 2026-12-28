package sandboxcontroller

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/volumebacking"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/google/uuid"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"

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
	if !environment.Spec.HasHarnessStore() {
		if binding != nil || environment.Spec.ScopeRuntimeState {
			return layoutMismatch("unexpected state for a workspace without a HarnessStore"), nil
		}
		if w.template.Spec.Pod == nil || w.template.Spec.WorkspaceVolume == nil {
			return layoutMismatch("a workspace without a HarnessStore requires a Pod template with a workspace"), nil
		}
		return nil, nil
	}
	if environment.Spec.Volumes().HarnessStoreUID != "" {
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

	return r.ensureOwnedState(ctx, environment, binding, volume)
}

// A stop uses the recorded binding even if the template has disappeared.
func (r *Reconciler) ensureOwnedState(ctx context.Context, environment *environmentapi.Environment, binding *environmentapi.StateBinding, volume *templatespec.StateVolume) (*unready, error) {
	name := StateVolumeName(environment.Name)
	pvc, err := r.Kube.claim(ctx, environment, name)
	if err != nil {
		return nil, err
	}
	if pvc == nil {
		if binding != nil {
			return layoutMismatch("the recorded state claim is missing"), nil
		}
		pvc, err = r.Kube.createClaim(ctx, environment, name, volume.Claim, StateVolumeRecordAnnotation, stateVolumeRecord{Layout: volume.Layout})
		if err != nil {
			return nil, err
		}
	}
	if pvc == nil {
		return layoutMismatch("state claim disappeared during creation"), nil
	}
	if conflict := claimConflict(pvc, environment, "StateVolumeConflict"); conflict != nil {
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
	if volume != nil && !equality.Semantic.DeepEqual(recorded.Layout, volume.Layout) {
		return layoutMismatch("state PVC layout differs from the current template"), nil
	}
	if pvc.UID == "" {
		return layoutMismatch("state claim has no UID"), nil
	}
	current := &environmentapi.StateBinding{Name: pvc.Name, UID: string(pvc.UID), Layout: recorded.Layout}
	if binding != nil && !equality.Semantic.DeepEqual(binding, current) {
		return layoutMismatch("state claim identity or layout differs from its recorded binding"), nil
	}
	if binding == nil {
		if environment.Status.Volumes == nil {
			environment.Status.Volumes = &environmentapi.EnvironmentVolumes{}
		}
		environment.Status.Volumes.State = current
		// Persist the identity before a workload can start; a status conflict leaves the PVC intact.
		if err := r.Rows.WriteStatus(ctx, environment); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func stateClaimName(sb *environmentapi.Environment) string {
	if sb.Spec.Volumes().HarnessStoreUID != "" && sb.Status.Volumes != nil && sb.Status.Volumes.State != nil {
		return sb.Status.Volumes.State.Name
	}
	return StateVolumeName(sb.Name)
}

func workspaceClaimName(sb *environmentapi.Environment) string {
	if sb.Spec.Volumes().WorkspaceVolumeUID != "" && sb.Status.Volumes != nil && sb.Status.Volumes.Workspace != nil {
		return sb.Status.Volumes.Workspace.Name
	}
	return WorkspaceVolumeName(sb.Name)
}

// Bind newly reserved defaults before any workload can use them. A crash
// between pinning a PVC and writing status replays the same pin.
func (r *Reconciler) bindDefaults(ctx context.Context, sb *environmentapi.Environment) (bool, error) {
	bind := func(raw string, purpose volumepb.VolumePurpose) (recordstore.Volume, *recordstore.ClaimPin, error) {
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
	if raw := sb.Spec.Volumes().HarnessStoreUID; raw != "" && b.State == nil {
		v, pin, err := bind(raw, volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE)
		if err != nil {
			return false, err
		}
		b.State = &environmentapi.StateBinding{Name: pin.Name, UID: pin.UID, Layout: v.Layout}
		changed = true
	}
	if raw := sb.Spec.Volumes().WorkspaceVolumeUID; raw != "" && b.Workspace == nil {
		v, pin, err := bind(raw, volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE)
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
