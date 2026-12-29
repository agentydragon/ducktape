package controller

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/volumebacking"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/google/uuid"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
)

func layoutMismatch(message string) *unready {
	return &unready{reason: "VolumeLayoutMismatch", message: message}
}

// checkStateVolume checks the attached harness store before a workload can use it.
func (r *Reconciler) checkStateVolume(ctx context.Context, environment *environmentapi.Environment) (*unready, error) {
	volumes := environment.Status.Volumes
	if volumes == nil || volumes.State == nil {
		return layoutMismatch("the harness store has no binding"), nil
	}
	if backend := environment.Spec.Backend; backend != nil && volumes.State.Layout != backend.StateLayout() {
		return layoutMismatch("the harness store's layout differs from the spec's"), nil
	}
	pvc, err := r.Kube.stateVolume(ctx, environment)
	if err != nil {
		return nil, err
	}
	return checkAttachedClaim(pvc, volumes.State.UID, volumes.State.Layout), nil
}

func (r *Reconciler) checkWorkspaceVolume(ctx context.Context, environment *environmentapi.Environment) (*unready, error) {
	volumes := environment.Status.Volumes
	if volumes == nil || volumes.Workspace == nil {
		return layoutMismatch("the workspace has no binding"), nil
	}
	if backend := environment.Spec.Backend; backend != nil && volumes.Workspace.Layout != backend.WorkspaceLayout() {
		return layoutMismatch("the workspace's layout differs from the spec's"), nil
	}
	pvc, err := r.Kube.claim(ctx, environment, volumes.Workspace.Name)
	if err != nil {
		return nil, err
	}
	return checkAttachedClaim(pvc, volumes.Workspace.UID, volumes.Workspace.Layout), nil
}

// stateClaimName is the attached harness store's claim. An Environment being deleted since before Volumes owns its claim.
func stateClaimName(environment *environmentapi.Environment) string {
	if environment.Spec.HarnessStoreUID != "" && environment.Status.Volumes != nil && environment.Status.Volumes.State != nil {
		return environment.Status.Volumes.State.Name
	}
	return StateVolumeName(environment.Name)
}

// Bind newly reserved defaults before any workload can use them. A crash
// between pinning a PVC and writing status replays the same pin.
func (r *Reconciler) bindDefaults(ctx context.Context, environment *environmentapi.Environment) (bool, error) {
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
		pin, err := volumebacking.Provision(ctx, r.Rows, r.Kube.uncached, r.Kube.client, environment.Namespace, v)
		return v, pin, err
	}
	b := environment.Status.Volumes
	if b == nil {
		b = &environmentapi.EnvironmentVolumes{}
	}
	changed := false
	if raw := environment.Spec.HarnessStoreUID; raw != "" && b.State == nil {
		v, pin, err := bind(raw, volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE)
		if err != nil {
			return false, err
		}
		b.State = &environmentapi.StateBinding{Name: pin.Name, UID: pin.UID, Layout: v.Layout}
		changed = true
	}
	if raw := environment.Spec.WorkspaceVolumeUID; raw != "" && b.Workspace == nil {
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
	environment.Status.Volumes = b
	return true, r.Rows.WriteStatus(ctx, environment)
}
