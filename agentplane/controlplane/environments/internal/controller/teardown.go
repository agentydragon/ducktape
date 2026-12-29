package controller

import (
	"cmp"
	"context"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// labelled is one kind of object the controller finds by the Environment's UID label.
type labelled struct {
	kind string
	list client.ObjectList
}

// teardown deletes what the Environment's workload left: its Pod and VM, and every Pod, VM, PVC and ConfigMap carrying
// its UID label, found by that label rather than by owner reference, so it works without the Environment CR. PVCs and
// the launch ConfigMap go only once no such Pod or VM is left, nor its VM's VMI, so no guest still writes to the
// state PVC. A replacement for a pinned claim is foreign even if it copied the label.
// It returns what is still being deleted, or nil once nothing is left.
func (r *KubernetesBackend) teardown(ctx context.Context, environment *environmentapi.Environment, w workload) (*unready, error) {
	var blocked *unready
	if w.pod != nil {
		if err := r.deleteIfLive(ctx, w.pod); err != nil {
			return nil, err
		}
		blocked = deleting("Pod", w.pod.Name)
	}
	if w.vm != nil {
		// The VM's DataVolumes, the VM-local workspace among them, go with it.
		if err := r.deleteIfLive(ctx, w.vm); err != nil {
			return nil, err
		}
		blocked = cmp.Or(blocked, deleting("VM", w.vm.Name))
	}
	workloads := []labelled{{kind: "Pod", list: &corev1.PodList{}}}
	if r.kubeVirt {
		workloads = append(workloads, labelled{kind: "VM", list: &kubevirtv1.VirtualMachineList{}})
	}
	left, err := r.deleteLabelled(ctx, environment, workloads)
	if err != nil {
		return nil, err
	}
	if blocked = cmp.Or(blocked, left); blocked != nil {
		return blocked, nil
	}
	// KubeVirt removes a VMI only once its virt-launcher Pod is gone.
	if w.vmi != nil {
		return deleting("VMI", w.vmi.Name), nil
	}
	return r.deleteLabelled(ctx, environment, []labelled{
		{kind: "PVC", list: &corev1.PersistentVolumeClaimList{}},
		{kind: "ConfigMap", list: &corev1.ConfigMapList{}},
	})
}

// deleteLabelled deletes the objects of these kinds that carry the Environment's UID label and returns the first still
// present, or nil when there are none. An object another controller owns, such as a VMI or its virt-launcher Pod,
// goes with its owner, so it is waited for, not deleted.
func (r *KubernetesBackend) deleteLabelled(ctx context.Context, environment *environmentapi.Environment, kinds []labelled) (*unready, error) {
	var blocked *unready
	for _, kind := range kinds {
		// Only a live list can establish that the previous stage has drained.
		if err := r.uncached.List(ctx, kind.list, client.InNamespace(environment.Namespace), client.MatchingLabels{reference.EnvironmentUIDLabel: string(environment.UID)}); err != nil {
			return nil, err
		}
		if err := meta.EachListItem(kind.list, func(item runtime.Object) error {
			child := item.(client.Object)
			if pvc, ok := child.(*corev1.PersistentVolumeClaim); ok && skipClaim(environment, pvc) {
				return nil
			}
			if blocked == nil {
				blocked = deleting(kind.kind, child.GetName())
			}
			if owner := metav1.GetControllerOf(child); owner != nil && owner.UID != environment.UID {
				return nil
			}
			return r.deleteIfLive(ctx, child)
		}); err != nil {
			return nil, err
		}
	}
	return blocked, nil
}

// The UID precondition on Delete only protects against replacement after the list.
// Check the durable binding too, in case the original was already gone.
func skipClaim(environment *environmentapi.Environment, pvc *corev1.PersistentVolumeClaim) bool {
	volumes := environment.Status.Volumes
	if volumes == nil {
		return false
	}
	if state := volumes.State; state != nil && state.Name == pvc.Name {
		return environment.Spec.HarnessStoreUID != "" || state.UID != string(pvc.UID)
	}
	if runtime := volumes.Runtime; runtime != nil && runtime.Name == pvc.Name {
		return runtime.UID != string(pvc.UID)
	}
	workspace := volumes.Workspace
	return workspace != nil && workspace.Name == pvc.Name && (environment.Spec.WorkspaceVolumeUID != "" || workspace.UID != string(pvc.UID))
}

func deleting(kind, name string) *unready {
	return &unready{reason: "Deleting", stage: observedstate.StopStageDeleting, message: fmt.Sprintf("%s %s is being deleted", kind, name)}
}
