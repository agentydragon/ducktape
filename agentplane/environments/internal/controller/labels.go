package sandboxcontroller

import (
	"context"

	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// CLEANUP(added 2026-12-05): delete labelChildren and its call once no Sandbox child on staging lacks the UID label:
//   `kubectl -n agentplane-staging get pods,pvc,configmaps,vm -l 'agentplane.allegedly.works/sandbox,!agentplane.allegedly.works/sandbox-uid'`
//   lists nothing that a Sandbox controls.

// labelChildren adds the Sandbox's UID label to the Pods, PVCs, ConfigMaps and VMs it controls that were made
// without it.
func (r *Reconciler) labelChildren(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	lists := []client.ObjectList{&corev1.PodList{}, &corev1.PersistentVolumeClaimList{}, &corev1.ConfigMapList{}}
	if r.KubeVirt {
		lists = append(lists, &kubevirtv1.VirtualMachineList{})
	}
	for _, list := range lists {
		if err := r.List(ctx, list, client.InNamespace(sandbox.Namespace), client.MatchingLabels{sandboxapi.SandboxLabel: sandbox.Name}); err != nil {
			return err
		}
		if err := meta.EachListItem(list, func(item runtime.Object) error {
			child := item.(client.Object)
			if !metav1.IsControlledBy(child, sandbox) || child.GetLabels()[sandboxapi.SandboxUIDLabel] == string(sandbox.UID) {
				return nil
			}
			patch := client.MergeFrom(child.DeepCopyObject().(client.Object))
			child.SetLabels(withSandboxLabels(child.GetLabels(), sandbox))
			return r.Patch(ctx, child, patch)
		}); err != nil {
			return err
		}
	}
	return nil
}
