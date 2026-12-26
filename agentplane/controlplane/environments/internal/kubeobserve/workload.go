// Package kubeobserve reads Kubernetes workloads for Environment reconciliation.
package kubeobserve

import (
	"context"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/compute"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Workload holds the observed children. Launcher is set only for a single
// non-terminating Pod controlled by the VMI.
type Workload struct {
	Pod      *corev1.Pod
	VM       *kubevirtv1.VirtualMachine
	VMI      *kubevirtv1.VirtualMachineInstance
	Launcher *corev1.Pod
}

// OwnedBy checks the Sandbox UID label on a direct child.
func OwnedBy(obj metav1.Object, sandbox *sandboxapi.Sandbox) bool {
	return obj.GetLabels()[reference.SandboxUIDLabel] == string(sandbox.UID)
}

// Read includes a stopping VMI even when the parent VM is already gone.
// The reads are not atomic. Discard the result on error.
func Read(ctx context.Context, r client.Reader, sandbox *sandboxapi.Sandbox, kubeVirt bool) (Workload, error) {
	var w Workload
	var err error
	if w.Pod, err = readPod(ctx, r, sandbox); err != nil {
		return w, err
	}
	if !kubeVirt {
		return w, nil
	}
	if w.VM, err = readVM(ctx, r, sandbox); err != nil {
		return w, err
	}
	if w.VMI, err = readVMI(ctx, r, sandbox); err != nil {
		return w, err
	}
	if w.Launcher, err = readLauncher(ctx, r, sandbox, w.VMI); err != nil {
		return w, err
	}
	return w, nil
}

func readPod(ctx context.Context, r client.Reader, sandbox *sandboxapi.Sandbox) (*corev1.Pod, error) {
	var pod corev1.Pod
	if err := r.Get(ctx, client.ObjectKeyFromObject(sandbox), &pod); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	if !OwnedBy(&pod, sandbox) {
		return nil, nil
	}
	return &pod, nil
}

func readVM(ctx context.Context, r client.Reader, sandbox *sandboxapi.Sandbox) (*kubevirtv1.VirtualMachine, error) {
	var vm kubevirtv1.VirtualMachine
	if err := r.Get(ctx, client.ObjectKeyFromObject(sandbox), &vm); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	if !OwnedBy(&vm, sandbox) {
		return nil, nil
	}
	return &vm, nil
}

func readVMI(ctx context.Context, r client.Reader, sandbox *sandboxapi.Sandbox) (*kubevirtv1.VirtualMachineInstance, error) {
	var vmi kubevirtv1.VirtualMachineInstance
	if err := r.Get(ctx, client.ObjectKeyFromObject(sandbox), &vmi); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	owner := metav1.GetControllerOf(&vmi)
	if owner == nil || owner.Kind != "VirtualMachine" || owner.Name != sandbox.Name {
		return nil, nil
	}
	return &vmi, nil
}

func readLauncher(ctx context.Context, r client.Reader, sandbox *sandboxapi.Sandbox, vmi *kubevirtv1.VirtualMachineInstance) (*corev1.Pod, error) {
	if vmi == nil {
		return nil, nil
	}
	var pods corev1.PodList
	if err := r.List(ctx, &pods, client.InNamespace(sandbox.Namespace), client.MatchingLabels{reference.SandboxLabel: sandbox.Name}); err != nil {
		return nil, err
	}
	live := slices.DeleteFunc(pods.Items, func(p corev1.Pod) bool {
		return !metav1.IsControlledBy(&p, vmi) || !p.DeletionTimestamp.IsZero()
	})
	if len(live) != 1 {
		return nil, nil
	}
	return &live[0], nil
}

// State projects a successful read. Absence in the informer cache alone cannot
// prove deletion. A stopping VMI remains evidence even without its parent VM.
func (w Workload) State(a compute.Assignment) compute.ComputeState {
	s := compute.ComputeState{Assignment: a, Phase: compute.Unknown}
	pod := w.Pod
	var credential string
	if w.VM != nil || w.VMI != nil {
		if pod != nil {
			return s
		}
		if w.VM == nil {
			s.Phase = compute.Stopping
			return s
		}
		s.Workload.ResourceUID = string(w.VM.UID)
		if w.VM.DeletionTimestamp != nil {
			s.Phase = compute.Stopping
			return s
		}
		if w.VMI == nil {
			if w.VM.Spec.RunStrategy != nil && *w.VM.Spec.RunStrategy == kubevirtv1.RunStrategyHalted {
				s.Phase = compute.Stopped
			} else {
				s.Phase = compute.Starting
			}
			return s
		}
		if w.VMI.DeletionTimestamp != nil {
			s.Phase = compute.Stopping
			return s
		}
		if w.VM.UID == "" || !metav1.IsControlledBy(w.VMI, w.VM) || w.Launcher == nil || !metav1.IsControlledBy(w.Launcher, w.VMI) {
			return s
		}
		pod = w.Launcher
		credential = w.VMI.Labels[sandboxapi.EnvironmentRuntimeCredentialMetadataKey]
	} else if pod != nil {
		s.Workload.ResourceUID = string(pod.UID)
		credential = pod.Labels[sandboxapi.EnvironmentRuntimeCredentialMetadataKey]
	}
	if pod == nil || pod.UID == "" {
		return s
	}
	s.Workload.IncarnationUID = string(pod.UID)
	switch {
	case pod.DeletionTimestamp != nil:
		s.Phase = compute.Stopping
	case pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded:
		s.Phase = compute.Stopped
	case pod.Status.Phase == corev1.PodRunning:
		// A retained launcher does not prove that a checkpointed guest is running.
		if intent, ok := pod.Annotations[sandboxapi.FirecrackerRunningAnnotation]; ok && intent != "true" {
			s.Phase = compute.RecoveryRequired
			return s
		}
		s.Phase = compute.Running
		if pod.Status.PodIP != "" && credential != "" {
			s.Candidate = &compute.RuntimeCandidate{Address: pod.Status.PodIP, CredentialID: credential}
		}
	default:
		s.Phase = compute.Starting
	}
	return s
}
