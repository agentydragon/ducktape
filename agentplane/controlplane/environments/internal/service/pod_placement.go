package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/kubernetessetup"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/volumebacking"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/component-helpers/scheduling/corev1/nodeaffinity"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// PodPlacement controls which node selector pairs callers may request. No entries permits none.
type PodPlacement struct {
	SetupConfigMap   string
	AllowedSelectors map[string]NodeSelectorValues
}

// NodeSelectorValues permits an exact list, or explicitly permits any valid value for the key.
type NodeSelectorValues struct {
	Exact []string
	Any   bool
}

func (s *Service) checkPodPlacement(ctx context.Context, environment *environmentapi.Environment) error {
	chosen := environment.Spec.Backend.KubernetesPod.NodeSelector
	for _, key := range slices.Sorted(maps.Keys(chosen)) {
		allowed := s.podPlacement.AllowedSelectors[key]
		if !allowed.Any && !slices.Contains(allowed.Exact, chosen[key]) {
			return status.Errorf(codes.PermissionDenied, "node selector key %q does not allow value %q", key, chosen[key])
		}
	}
	setup, err := kubernetessetup.LoadPod(ctx, s.objects, client.ObjectKey{Namespace: s.namespace, Name: s.podPlacement.SetupConfigMap})
	if err != nil {
		return fmt.Errorf("check node selector against Pod setup: %w", err)
	}
	selector, err := kubernetessetup.MergeNodeSelector(setup.Spec.NodeSelector, chosen)
	if err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	return s.checkWorkspacePlacement(ctx, environment, selector)
}

func (s *Service) checkWorkspacePlacement(ctx context.Context, environment *environmentapi.Environment, selector map[string]string) error {
	volume, pin, err := s.records.Volume(ctx, uuid.MustParse(environment.Spec.WorkspaceVolumeUID))
	if errors.Is(err, sql.ErrNoRows) {
		return recordstore.ErrVolumeConflict
	}
	if err != nil {
		return err
	}
	if volume.IdentityUID.String() != environment.Spec.Identity.UID {
		return recordstore.ErrVolumeIdentity
	}
	if pin == nil || pin.Namespace != s.namespace {
		return recordstore.ErrVolumeConflict
	}
	claim, err := volumebacking.ReadClaim(ctx, s.objects, client.ObjectKey{Namespace: pin.Namespace, Name: pin.Name})
	if err != nil {
		return err
	}
	if claim == nil || string(claim.UID) != pin.UID || !claim.DeletionTimestamp.IsZero() {
		return status.Error(codes.FailedPrecondition, "the workspace Volume's original PVC is unavailable")
	}
	var compatible func(*corev1.Node) bool
	if claim.Spec.VolumeName != "" {
		var pv corev1.PersistentVolume
		if err := s.objects.Get(ctx, client.ObjectKey{Name: claim.Spec.VolumeName}, &pv); err != nil {
			return fmt.Errorf("read the workspace PV: %w", err)
		}
		if ref := pv.Spec.ClaimRef; ref == nil || ref.UID != claim.UID || ref.Namespace != claim.Namespace || ref.Name != claim.Name {
			return status.Error(codes.FailedPrecondition, "the workspace PV is not bound to the original PVC")
		}
		if pv.Spec.NodeAffinity == nil || pv.Spec.NodeAffinity.Required == nil {
			return nil
		}
		affinity, err := nodeaffinity.NewNodeSelector(pv.Spec.NodeAffinity.Required)
		if err != nil {
			return fmt.Errorf("read the workspace PV's node affinity: %w", err)
		}
		compatible = affinity.Match
	} else if selected := claim.Annotations["volume.kubernetes.io/selected-node"]; selected != "" {
		compatible = func(node *corev1.Node) bool { return node.Name == selected }
	} else {
		// An unbound claim without a selected node can follow the Pod's placement.
		return nil
	}
	var nodes corev1.NodeList
	if err := s.objects.List(ctx, &nodes, client.MatchingLabels(selector)); err != nil {
		return fmt.Errorf("find nodes matching the Pod node selector: %w", err)
	}
	for i := range nodes.Items {
		if compatible(&nodes.Items[i]) {
			return nil
		}
	}
	return status.Error(codes.FailedPrecondition, "the Pod node selector conflicts with the workspace Volume's node placement")
}
