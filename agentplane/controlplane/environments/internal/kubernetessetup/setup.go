// Package kubernetessetup reads the part of an Environment's Pod or VM that Agentplane supplies: images,
// certificates, configuration and security settings.
package kubernetessetup

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	corev1 "k8s.io/api/core/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Each ConfigMap holds its object under one of these keys. Each image in the object names another key of the
// ConfigMap, which holds the reference.
const (
	podKey = "pod.json"
	vmKey  = "vm.json"
)

// InvalidError is a setup that nothing can start from until the ConfigMap changes.
type InvalidError struct{ Reason string }

func (e *InvalidError) Error() string { return "invalid Environment setup: " + e.Reason }

// LoadPod reads a Pod's setup. Call it for each start, with an uncached reader, so that a new Pod gets the images
// current then.
func LoadPod(ctx context.Context, reader client.Reader, key client.ObjectKey) (*corev1.PodTemplateSpec, error) {
	return load(ctx, reader, key, podKey, podImages)
}

// MergeNodeSelector adds caller-supplied labels without letting a caller take ownership of setup labels.
func MergeNodeSelector(setup, chosen map[string]string) (map[string]string, error) {
	for _, key := range slices.Sorted(maps.Keys(chosen)) {
		if _, owned := setup[key]; owned {
			return nil, fmt.Errorf("node selector key %q is set by the Pod setup", key)
		}
	}
	if len(chosen) == 0 {
		return setup, nil
	}
	merged := make(map[string]string, len(setup)+len(chosen))
	maps.Copy(merged, setup)
	maps.Copy(merged, chosen)
	return merged, nil
}

// LoadVM is LoadPod for a VirtualMachine.
func LoadVM(ctx context.Context, reader client.Reader, key client.ObjectKey) (*kubevirtv1.VirtualMachineSpec, error) {
	return load(ctx, reader, key, vmKey, vmImages)
}

func load[T any](ctx context.Context, reader client.Reader, key client.ObjectKey, dataKey string, images func(*T) []*string) (*T, error) {
	var stored corev1.ConfigMap
	if err := reader.Get(ctx, key, &stored); err != nil {
		return nil, fmt.Errorf("read Environment setup: %w", err)
	}
	object, err := parse(stored.Data, dataKey, images)
	if err != nil {
		return nil, &InvalidError{Reason: err.Error()}
	}
	return object, nil
}

func parse[T any](data map[string]string, dataKey string, images func(*T) []*string) (*T, error) {
	raw, found := data[dataKey]
	if !found {
		return nil, fmt.Errorf("no %s", dataKey)
	}
	decoder := json.NewDecoder(bytes.NewBufferString(raw))
	decoder.DisallowUnknownFields()
	object := new(T)
	if err := decoder.Decode(object); err != nil {
		return nil, fmt.Errorf("%s: %w", dataKey, err)
	}
	for _, image := range images(object) {
		reference := data[*image]
		if *image == dataKey || reference == "" {
			return nil, fmt.Errorf("no image under key %q", *image)
		}
		*image = reference
	}
	return object, nil
}

func podImages(pod *corev1.PodTemplateSpec) []*string {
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
	return images
}

func vmImages(vm *kubevirtv1.VirtualMachineSpec) []*string {
	if vm.Template == nil {
		return nil
	}
	instance := &vm.Template.Spec
	var images []*string
	for i := range instance.Volumes {
		if disk := instance.Volumes[i].ContainerDisk; disk != nil {
			images = append(images, &disk.Image)
		}
	}
	if firmware := instance.Domain.Firmware; firmware != nil && firmware.KernelBoot != nil && firmware.KernelBoot.Container != nil {
		images = append(images, &firmware.KernelBoot.Container.Image)
	}
	return images
}
