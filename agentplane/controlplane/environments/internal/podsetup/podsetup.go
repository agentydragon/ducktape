// Package podsetup reads the part of an Environment Pod that Agentplane supplies: images, sidecar,
// certificates and security settings.
package podsetup

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// podKey holds the Pod template. Each image in it names another key of the ConfigMap, which holds the reference.
const podKey = "pod.json"

// InvalidError is a setup that no Pod can start from until the ConfigMap changes.
type InvalidError struct{ Reason string }

func (e *InvalidError) Error() string { return "invalid Environment Pod setup: " + e.Reason }

// Load reads the setup from its ConfigMap. Call it for each start, with an uncached reader, so that a new
// Pod gets the images current then.
func Load(ctx context.Context, reader client.Reader, key client.ObjectKey) (*corev1.PodTemplateSpec, error) {
	var stored corev1.ConfigMap
	if err := reader.Get(ctx, key, &stored); err != nil {
		return nil, fmt.Errorf("read Environment Pod setup: %w", err)
	}
	pod, err := parse(stored.Data)
	if err != nil {
		return nil, &InvalidError{Reason: err.Error()}
	}
	return pod, nil
}

func parse(data map[string]string) (*corev1.PodTemplateSpec, error) {
	raw, found := data[podKey]
	if !found {
		return nil, fmt.Errorf("no %s", podKey)
	}
	decoder := json.NewDecoder(bytes.NewBufferString(raw))
	decoder.DisallowUnknownFields()
	var pod corev1.PodTemplateSpec
	if err := decoder.Decode(&pod); err != nil {
		return nil, fmt.Errorf("%s: %w", podKey, err)
	}
	var images []*string
	for i := range pod.Spec.InitContainers {
		images = append(images, &pod.Spec.InitContainers[i].Image)
	}
	for i := range pod.Spec.Containers {
		images = append(images, &pod.Spec.Containers[i].Image)
	}
	for i := range pod.Spec.Volumes {
		if source := pod.Spec.Volumes[i].Image; source != nil {
			images = append(images, &source.Reference)
		}
	}
	for _, image := range images {
		reference := data[*image]
		if *image == podKey || reference == "" {
			return nil, fmt.Errorf("no image under key %q", *image)
		}
		*image = reference
	}
	return &pod, nil
}
