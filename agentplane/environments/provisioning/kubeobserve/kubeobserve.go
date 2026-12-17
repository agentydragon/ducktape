// Package kubeobserve reads exact Sandbox workloads for the provisioning comparison API.
package kubeobserve

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	observationpb "github.com/agentydragon/ducktape/agentplane/environments/provisioning/observations"
	"github.com/agentydragon/ducktape/agentplane/environments/reference"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"google.golang.org/protobuf/types/known/timestamppb"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var errNotOwned = errors.New("workload does not belong to the requested Environment incarnation")

// ObserveWorkload reads one exact Pod or KubeVirt VM workload. Pass the manager's uncached APIReader,
// not its informer-backed client, so UID checks and Mimir attribution use current Kubernetes objects.
// A missing workload returns an identity-stamped empty observation; read and ownership errors fail closed.
func ObserveWorkload(
	ctx context.Context,
	reader client.Reader,
	namespace, environmentName, environmentUID string,
	vm bool,
) (*observationpb.WorkloadObservation, error) {
	if ctx == nil || reader == nil || namespace == "" || environmentName == "" || environmentUID == "" {
		return nil, errors.New("context, uncached reader, namespace, environment name and UID are required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	observation := &observationpb.WorkloadObservation{
		EnvironmentUid: environmentUID,
		ObservedAt:     timestamppb.New(time.Now()),
	}

	if !vm {
		var pod corev1.Pod
		if err := reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: environmentName}, &pod); err != nil {
			if apierrors.IsNotFound(err) {
				return observation, nil
			}
			return nil, fmt.Errorf("read Environment Pod %s/%s: %w", namespace, environmentName, err)
		}
		if !hasEnvironmentLabels(&pod, namespace, environmentName, environmentUID) || pod.UID == "" {
			return nil, fmt.Errorf("Environment Pod %s/%s: %w", namespace, environmentName, errNotOwned)
		}
		populatePod(observation, &pod)
		return observation, nil
	}

	var vmObject kubevirtv1.VirtualMachine
	key := types.NamespacedName{Namespace: namespace, Name: environmentName}
	if err := reader.Get(ctx, key, &vmObject); err != nil {
		if apierrors.IsNotFound(err) {
			return observation, nil
		}
		return nil, fmt.Errorf("read Environment VirtualMachine %s/%s: %w", namespace, environmentName, err)
	}
	if !hasEnvironmentLabels(&vmObject, namespace, environmentName, environmentUID) || vmObject.UID == "" {
		return nil, fmt.Errorf("Environment VirtualMachine %s/%s: %w", namespace, environmentName, errNotOwned)
	}
	observation.VirtualMachineUid = string(vmObject.UID)
	observation.Terminating = !vmObject.DeletionTimestamp.IsZero()

	var vmi kubevirtv1.VirtualMachineInstance
	if err := reader.Get(ctx, key, &vmi); err != nil {
		if apierrors.IsNotFound(err) {
			return observation, nil
		}
		return nil, fmt.Errorf("read Environment VirtualMachineInstance %s/%s: %w", namespace, environmentName, err)
	}
	if !hasEnvironmentLabels(&vmi, namespace, environmentName, environmentUID) || vmi.UID == "" ||
		!controlledBy(&vmi, kubevirtv1.GroupVersion.String(), "VirtualMachine", vmObject.Name, vmObject.UID) {
		return nil, fmt.Errorf("Environment VirtualMachineInstance %s/%s: %w", namespace, environmentName, errNotOwned)
	}
	observation.VirtualMachineInstanceUid = string(vmi.UID)
	observation.Terminating = observation.Terminating || !vmi.DeletionTimestamp.IsZero()

	var pods corev1.PodList
	if err := reader.List(ctx, &pods, client.InNamespace(namespace), client.MatchingLabels{
		reference.SandboxLabel: environmentName, reference.SandboxUIDLabel: environmentUID,
	}); err != nil {
		return nil, fmt.Errorf("list launcher Pods for Environment %s/%s: %w", namespace, environmentName, err)
	}
	var launcher *corev1.Pod
	for i := range pods.Items {
		candidate := &pods.Items[i]
		if !candidate.DeletionTimestamp.IsZero() || !controlledBy(
			candidate,
			kubevirtv1.GroupVersion.String(),
			"VirtualMachineInstance", vmi.Name, vmi.UID,
		) {
			continue
		}
		if launcher != nil {
			return nil, fmt.Errorf("multiple live launcher Pods for Environment %s/%s", namespace, environmentName)
		}
		if candidate.UID == "" {
			return nil, fmt.Errorf("launcher Pod for Environment %s/%s has no UID", namespace, environmentName)
		}
		launcher = candidate
	}
	if launcher == nil {
		observation.Terminated = terminalVMI(vmi.Status.Phase)
		if observation.Terminated {
			observation.TerminationReason = string(vmi.Status.Phase)
		}
		return observation, nil
	}

	populatePod(observation, launcher)
	observation.Terminating = observation.Terminating || !launcher.DeletionTimestamp.IsZero()
	observation.Running = vmi.Status.Phase == kubevirtv1.Running && launcher.Status.Phase == corev1.PodRunning
	observation.Terminated = terminalVMI(vmi.Status.Phase) || terminalPod(launcher.Status.Phase)
	if !observation.Running {
		observation.Endpoint = ""
	}
	if observation.TerminationReason == "" && terminalVMI(vmi.Status.Phase) {
		observation.TerminationReason = string(vmi.Status.Phase)
	}
	return observation, nil
}

func hasEnvironmentLabels(object metav1.Object, namespace, name, uid string) bool {
	labels := object.GetLabels()
	return object.GetNamespace() == namespace && labels[reference.SandboxLabel] == name && labels[reference.SandboxUIDLabel] == uid
}

func controlledBy(object metav1.Object, apiVersion, kind, name string, uid types.UID) bool {
	owner := metav1.GetControllerOf(object)
	return owner != nil && owner.APIVersion == apiVersion && owner.Kind == kind && owner.Name == name && owner.UID == uid
}

func populatePod(observation *observationpb.WorkloadObservation, pod *corev1.Pod) {
	observation.PodUid = string(pod.UID)
	observation.Running = pod.Status.Phase == corev1.PodRunning
	observation.Terminated = terminalPod(pod.Status.Phase)
	observation.Terminating = observation.Terminating || !pod.DeletionTimestamp.IsZero()
	observation.TerminationReason = pod.Status.Reason
	if pod.Status.PodIP != "" && pod.Status.Phase == corev1.PodRunning {
		observation.Endpoint = net.JoinHostPort(pod.Status.PodIP, strconv.Itoa(sandboxapi.EnvironmentRuntimeServicePort))
	}
	if pod.Status.StartTime != nil && !pod.Status.StartTime.IsZero() {
		observation.RunStartedAt = timestamppb.New(pod.Status.StartTime.Time)
	}
	observation.Containers, observation.TerminatedAt = containerObservations(pod)
}

func terminalPod(phase corev1.PodPhase) bool {
	return phase == corev1.PodSucceeded || phase == corev1.PodFailed
}

func terminalVMI(phase kubevirtv1.VirtualMachineInstancePhase) bool {
	return phase == kubevirtv1.Succeeded || phase == kubevirtv1.Failed
}

func containerObservations(pod *corev1.Pod) ([]*observationpb.ContainerObservation, *timestamppb.Timestamp) {
	var specs []corev1.Container
	specs = append(specs, pod.Spec.Containers...)
	for _, container := range pod.Spec.InitContainers {
		if container.RestartPolicy != nil && *container.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			specs = append(specs, container)
		}
	}
	statuses := make(map[string]corev1.ContainerStatus, len(pod.Status.ContainerStatuses)+len(pod.Status.InitContainerStatuses))
	for _, status := range pod.Status.ContainerStatuses {
		statuses[status.Name] = status
	}
	for _, status := range pod.Status.InitContainerStatuses {
		statuses[status.Name] = status
	}
	result := make([]*observationpb.ContainerObservation, 0, len(specs))
	var terminatedAt *timestamppb.Timestamp
	for _, spec := range specs {
		item := &observationpb.ContainerObservation{Name: spec.Name}
		if limit := spec.Resources.Limits.Memory(); limit != nil && limit.Sign() > 0 {
			value := limit.Value()
			item.MemoryLimitBytes = &value
		}
		if status, ok := statuses[spec.Name]; ok {
			item.RestartCount = status.RestartCount
			switch {
			case status.State.Running != nil:
				item.Running = true
				if !status.State.Running.StartedAt.IsZero() {
					item.StartedAt = timestamppb.New(status.State.Running.StartedAt.Time)
				}
			case status.State.Terminated != nil:
				terminated := status.State.Terminated
				item.Terminated = true
				item.TerminationReason = terminated.Reason
				item.ExitCode = terminated.ExitCode
				if !terminated.StartedAt.IsZero() {
					item.StartedAt = timestamppb.New(terminated.StartedAt.Time)
				}
				if !terminated.FinishedAt.IsZero() {
					item.FinishedAt = timestamppb.New(terminated.FinishedAt.Time)
					if terminatedAt == nil || item.FinishedAt.AsTime().After(terminatedAt.AsTime()) {
						terminatedAt = item.FinishedAt
					}
				}
			}
		}
		result = append(result, item)
	}
	return result, terminatedAt
}
