package sandboxcontroller

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
)

const WorkspaceRecordAnnotation = "agentplane.allegedly.works/workspace-record"

// The record is created atomically with the claim, so a restart before the status update can
// recover without interpreting contents from the current template.
// +kubebuilder:object:generate=false
type workspaceRecord struct {
	Layout templatespec.VolumeLayout        `json:"layout"`
	Claim  corev1.PersistentVolumeClaimSpec `json:"claim"`
}

func layoutMismatch(message string) *unready {
	return &unready{reason: "VolumeLayoutMismatch", message: message}
}

func (r *Reconciler) ensureWorkspaceVolume(ctx context.Context, environment *environmentapi.Environment, template *recordstore.Template) (*unready, error) {
	workspace := template.Spec.WorkspaceVolume
	pvc, err := r.Kube.claim(ctx, environment, workspaceClaimName(environment))
	if err != nil {
		return nil, err
	}
	var binding *environmentapi.WorkspaceBinding
	if environment.Status.Volumes != nil {
		binding = environment.Status.Volumes.Workspace
	}
	if environment.Spec.Volumes().WorkspaceVolumeUID != "" {
		if binding == nil || workspace == nil || binding.Layout != workspace.Layout {
			return layoutMismatch("attached workspace layout differs from the template"), nil
		}
		return checkAttachedClaim(pvc, binding.UID, binding.Layout), nil
	}
	if workspace == nil {
		// A VM template's DataVolume claim is not a managed workspace claim.
		if binding != nil || (pvc != nil && ownedBy(pvc, environment)) {
			return layoutMismatch("retained workspace cannot lose its layout declaration"), nil
		}
		return nil, nil
	}
	if blocked := validTemplate(template); blocked != nil {
		return blocked, nil
	}
	want := workspaceRecord{Layout: workspace.Layout, Claim: *workspace.Claim.DeepCopy()}
	mode := templatespec.ClaimMode(want.Claim)
	want.Claim.VolumeMode = &mode
	if pvc == nil {
		if binding != nil {
			return layoutMismatch("the recorded workspace claim is missing"), nil
		}
		pvc, err = r.Kube.createClaim(ctx, environment, WorkspaceVolumeName(environment.Name), workspace.Claim, WorkspaceRecordAnnotation, want)
		if err != nil {
			return nil, err
		}
	}
	if pvc == nil {
		return layoutMismatch("workspace claim disappeared during creation"), nil
	}
	if conflict := claimConflict(pvc, environment, "VolumeLayoutMismatch"); conflict != nil {
		return conflict, nil
	}
	var recorded workspaceRecord
	if err := json.Unmarshal([]byte(pvc.Annotations[WorkspaceRecordAnnotation]), &recorded); err != nil ||
		!equality.Semantic.DeepEqual(recorded, want) || templatespec.ClaimMode(pvc.Spec) != templatespec.ClaimMode(recorded.Claim) {
		return layoutMismatch(fmt.Sprintf("PVC %s has no matching creation-time workspace layout and claim record", pvc.Name)), nil
	}
	if pvc.UID == "" {
		return layoutMismatch("workspace claim has no UID"), nil
	}
	current := &environmentapi.WorkspaceBinding{Name: pvc.Name, UID: string(pvc.UID), Layout: recorded.Layout}
	if binding != nil && !equality.Semantic.DeepEqual(binding, current) {
		return layoutMismatch("workspace claim identity or layout differs from the recorded binding"), nil
	}
	if binding == nil {
		if environment.Status.Volumes == nil {
			environment.Status.Volumes = &environmentapi.EnvironmentVolumes{}
		}
		environment.Status.Volumes.Workspace = current
		// Persist the identity before a workload can start; a status conflict leaves the PVC intact.
		if err := r.Rows.WriteStatus(ctx, environment); err != nil {
			return nil, err
		}
	}
	return nil, nil
}
