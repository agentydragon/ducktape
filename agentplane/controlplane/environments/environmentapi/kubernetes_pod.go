package environmentapi

import (
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// ParseKubernetesPod reads the wire form, which the record store also keeps.
func ParseKubernetesPod(message *environmentpb.KubernetesPod) (*KubernetesPod, error) {
	if message == nil {
		return nil, errors.New("kubernetes_pod is required")
	}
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

// Message is the wire form.
func (p *KubernetesPod) Message() *environmentpb.KubernetesPod {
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
