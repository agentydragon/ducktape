package controller

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/kubernetessetup"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The setups mount or attach these volumes, and the Pod setup runs commands in this container:
// cluster/cdk8s/agentplane/environment_{pod,vm}.py.
const (
	setupStateVolume       = "state"
	setupWorkspaceVolume   = "workspace"
	setupExecutorContainer = "codex-executor"
)

// setupRetry bounds how long a corrected setup goes unnoticed: nothing watches the ConfigMaps.
const setupRetry = time.Minute

// podSetup is Agentplane's setup with what the Environment's spec chose.
func (r *Reconciler) podSetup(ctx context.Context, namespace string, chosen *environmentapi.KubernetesPod) (*corev1.PodTemplateSpec, *unready, error) {
	pod, err := kubernetessetup.LoadPod(ctx, r.Kube.uncached, client.ObjectKey{Namespace: namespace, Name: r.PodSetup})
	if err != nil {
		return setupFailure[corev1.PodTemplateSpec](err)
	}
	containers := pod.Spec.Containers
	executor := slices.IndexFunc(containers, func(c corev1.Container) bool { return c.Name == setupExecutorContainer })
	if executor < 0 {
		return nil, setupInvalid(fmt.Sprintf("the Pod setup has no %s container", setupExecutorContainer)), nil
	}
	if !slices.ContainsFunc(slices.Concat(containers, pod.Spec.InitContainers), func(c corev1.Container) bool {
		return slices.ContainsFunc(c.VolumeMounts, func(m corev1.VolumeMount) bool { return m.Name == setupWorkspaceVolume })
	}) {
		return nil, setupInvalid("no container of the Pod setup mounts the workspace"), nil
	}
	pod.Spec.NodeSelector, err = kubernetessetup.MergeNodeSelector(pod.Spec.NodeSelector, chosen.NodeSelector)
	if err != nil {
		return nil, setupInvalid(err.Error()), nil
	}
	containers[executor].Resources = *chosen.Resources.DeepCopy()
	return pod, nil, nil
}

func (r *Reconciler) vmSetup(ctx context.Context, namespace string) (*kubevirtv1.VirtualMachineSpec, *unready, error) {
	if r.VMSetup == "" {
		return nil, setupInvalid("this deployment has no VMs"), nil
	}
	vm, err := kubernetessetup.LoadVM(ctx, r.Kube.uncached, client.ObjectKey{Namespace: namespace, Name: r.VMSetup})
	if err != nil {
		return setupFailure[kubevirtv1.VirtualMachineSpec](err)
	}
	if vm.Template == nil {
		return nil, setupInvalid("the VM setup has no instance template"), nil
	}
	if !slices.ContainsFunc(vm.Template.Spec.Domain.Devices.Disks, func(d kubevirtv1.Disk) bool { return d.Name == setupWorkspaceVolume && d.Disk != nil }) {
		return nil, setupInvalid("the VM setup has no workspace disk"), nil
	}
	return vm, nil, nil
}

func setupFailure[T any](err error) (*T, *unready, error) {
	var invalid *kubernetessetup.InvalidError
	if apierrors.IsNotFound(err) || errors.As(err, &invalid) {
		return nil, setupInvalid(err.Error()), nil
	}
	return nil, nil, err
}

func setupInvalid(message string) *unready {
	return &unready{reason: "SetupInvalid", message: message, retryAfter: setupRetry}
}
