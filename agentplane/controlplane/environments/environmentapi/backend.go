package environmentapi

import (
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// ParseBackend reads a spec's backend; the record store keeps the same form.
func ParseBackend(spec *environmentpb.EnvironmentSpec) (*Backend, error) {
	switch backend := spec.GetBackend().(type) {
	case *environmentpb.EnvironmentSpec_KubernetesPod:
		pod, err := parseKubernetesPod(backend.KubernetesPod)
		if err != nil {
			return nil, err
		}
		return &Backend{KubernetesPod: pod}, nil
	case *environmentpb.EnvironmentSpec_KubernetesVm:
		return &Backend{KubernetesVM: &KubernetesVM{}}, nil
	default:
		return nil, errors.New("spec needs a backend this service supports")
	}
}

// Message is a spec with only its backend set.
func (b *Backend) Message() *environmentpb.EnvironmentSpec {
	if b.KubernetesVM != nil {
		return &environmentpb.EnvironmentSpec{Backend: &environmentpb.EnvironmentSpec_KubernetesVm{KubernetesVm: &environmentpb.KubernetesVm{}}}
	}
	return &environmentpb.EnvironmentSpec{Backend: &environmentpb.EnvironmentSpec_KubernetesPod{KubernetesPod: b.KubernetesPod.message()}}
}

// StateLayout is the layout every backend needs of its harness store.
func (b *Backend) StateLayout() templatespec.VolumeLayout {
	return templatespec.VolumeLayout{Type: templatespec.DirectoryTree}
}

// WorkspaceLayout is the layout the backend needs of its workspace. A VM mounts it as a disk of its own.
func (b *Backend) WorkspaceLayout() templatespec.VolumeLayout {
	if b.KubernetesVM != nil {
		return templatespec.VolumeLayout{Type: templatespec.BlockFilesystem, Filesystem: "ext4"}
	}
	return templatespec.VolumeLayout{Type: templatespec.DirectoryTree}
}

func parseKubernetesPod(message *environmentpb.KubernetesPod) (*KubernetesPod, error) {
	requests, err := parseResources("requests", message.GetResources().GetRequests())
	if err != nil {
		return nil, err
	}
	limits, err := parseResources("limits", message.GetResources().GetLimits())
	if err != nil {
		return nil, err
	}
	for name, limit := range limits {
		if request, found := requests[name]; found && request.Cmp(limit) > 0 {
			return nil, fmt.Errorf("%s request %s exceeds its limit %s", name, request.String(), limit.String())
		}
	}
	return &KubernetesPod{Resources: corev1.ResourceRequirements{Requests: requests, Limits: limits}}, nil
}

func parseResources(field string, message *environmentpb.KubernetesResources) (corev1.ResourceList, error) {
	if message.GetCpu() == "" || message.GetMemory() == "" {
		return nil, fmt.Errorf("%s needs cpu and memory", field)
	}
	parsed := corev1.ResourceList{}
	for name, raw := range map[corev1.ResourceName]string{
		corev1.ResourceCPU: message.GetCpu(), corev1.ResourceMemory: message.GetMemory(),
		corev1.ResourceEphemeralStorage: message.GetEphemeralStorage(),
	} {
		if raw == "" {
			continue
		}
		quantity, err := resource.ParseQuantity(raw)
		if err != nil {
			return nil, fmt.Errorf("%s.%s %q: %w", field, name, raw, err)
		}
		if quantity.Sign() <= 0 {
			return nil, fmt.Errorf("%s.%s %q must be positive", field, name, raw)
		}
		parsed[name] = quantity
	}
	return parsed, nil
}

func (p *KubernetesPod) message() *environmentpb.KubernetesPod {
	return &environmentpb.KubernetesPod{Resources: &environmentpb.KubernetesResourceRequirements{
		Requests: resourcesMessage(p.Resources.Requests), Limits: resourcesMessage(p.Resources.Limits),
	}}
}

func resourcesMessage(list corev1.ResourceList) *environmentpb.KubernetesResources {
	message := &environmentpb.KubernetesResources{Cpu: list.Cpu().String(), Memory: list.Memory().String()}
	if quantity, found := list[corev1.ResourceEphemeralStorage]; found {
		message.EphemeralStorage = quantity.String()
	}
	return message
}
