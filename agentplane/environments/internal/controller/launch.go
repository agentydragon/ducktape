package sandboxcontroller

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	corev1 "k8s.io/api/core/v1"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"
)

const (
	// EnvironmentRuntimeContainer is the template container that gets the launch file.
	EnvironmentRuntimeContainer = "environment-runtime"
	// LaunchMountPath is where the Environment Runtime container finds LaunchFile. It must equal
	// the Environment Runtime's --launch-file directory in cluster/cdk8s/agentplane/environment_sandbox.py.
	LaunchMountPath = "/run/agentplane/sandbox"
	// LaunchFile is the key of the Sandbox's launch ConfigMap that the Environment Runtime reads.
	// A VM guest finds the same file on the disk of serial
	// LaunchDiskSerial, mounted at the same LaunchMountPath by agentplane/env/images/vm.nix.
	LaunchFile       = "launch.json"
	LaunchDiskSerial = "agentplane-launch"

	launchVolume = "agentplane-launch"
)

// LaunchConfigMapName is the Sandbox's launch ConfigMap.
func LaunchConfigMapName(sandbox string) string { return sandbox + "-launch" }

// ensureLaunch keeps the Sandbox's launch ConfigMap. It returns why no Pod may start yet; a running
// Pod is never stopped for it. A changed bootstrap reaches the Sandbox's next incarnation only.
func (r *KubernetesBackend) ensureLaunch(ctx context.Context, sandbox *sandboxapi.Sandbox) (*unready, error) {
	// The launch file gives the Environment Runtime its Sandbox identity, the destination its Sessions give the
	// agent, and the bootstrap to run once before its first Session.
	file := &envconfig.Launch{
		Sandbox: &envconfig.Sandbox{Namespace: proto.String(sandbox.Namespace), Name: proto.String(sandbox.Name), Uid: proto.String(string(sandbox.UID))},
	}
	if sandbox.Spec.ScopeRuntimeState {
		file.ScopeRuntimeState = proto.Bool(true)
	}
	if sandbox.Spec.Bootstrap != "" {
		file.Bootstrap = proto.String(sandbox.Spec.Bootstrap)
	}
	// During the migration old images still read launch.json from this volume.
	binary, err := proto.MarshalOptions{Deterministic: true}.Marshal(file)
	if err != nil {
		return nil, err
	}
	marshaled, err := protojson.Marshal(file)
	if err != nil {
		return nil, err
	}
	// protojson varies its whitespace between builds; compact output keeps the ConfigMap stable across releases.
	var content bytes.Buffer
	if err := json.Compact(&content, marshaled); err != nil {
		return nil, err
	}
	// Keep this outside launch.json: older Runtime images reject unknown JSON fields.
	data := map[string]string{LaunchFile: content.String()}
	if uid := sandbox.Spec.HarnessStoreUID; uid != "" {
		data[LaunchFile+".harness-store-uid"] = uid
	}
	return r.applyOwned(ctx, sandbox,
		corev1ac.ConfigMap(LaunchConfigMapName(sandbox.Name), sandbox.Namespace).
			WithLabels(sandboxLabels(sandbox)).
			WithBinaryData(map[string][]byte{"launch.pb": binary}).WithData(data), "ConfigMapConflict")
}

// withLaunch mounts the Sandbox's launch ConfigMap into the template's Environment Runtime container.
func withLaunch(sandbox *sandboxapi.Sandbox, template *recordstore.Template, spec *corev1.PodSpec) *unready {
	i := slices.IndexFunc(spec.Containers, func(c corev1.Container) bool { return c.Name == EnvironmentRuntimeContainer })
	if i < 0 {
		return &unready{reason: "TemplateInvalid", message: fmt.Sprintf("template %s has no %s container", template.Name, EnvironmentRuntimeContainer)}
	}
	if slices.ContainsFunc(spec.Volumes, func(v corev1.Volume) bool { return v.Name == launchVolume }) {
		return &unready{reason: "TemplateInvalid", message: fmt.Sprintf("template %s defines the launch volume %s itself", template.Name, launchVolume)}
	}
	spec.Volumes = append(spec.Volumes, corev1.Volume{
		Name: launchVolume,
		VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
			LocalObjectReference: corev1.LocalObjectReference{Name: LaunchConfigMapName(sandbox.Name)},
		}},
	})
	spec.Containers[i].VolumeMounts = append(spec.Containers[i].VolumeMounts, corev1.VolumeMount{
		Name: launchVolume, MountPath: LaunchMountPath, ReadOnly: true,
	})
	return nil
}

// withLaunchDisk attaches the Sandbox's launch ConfigMap to the VM as a disk the guest finds by
// serial.
func withLaunchDisk(sandbox *sandboxapi.Sandbox, template *recordstore.Template, instance *kubevirtv1.VirtualMachineInstanceSpec) *unready {
	if slices.ContainsFunc(instance.Volumes, func(v kubevirtv1.Volume) bool { return v.Name == launchVolume }) ||
		slices.ContainsFunc(instance.Domain.Devices.Disks, func(d kubevirtv1.Disk) bool { return d.Name == launchVolume || d.Serial == LaunchDiskSerial }) {
		return &unready{reason: "TemplateInvalid", message: fmt.Sprintf("template %s defines the launch volume %s itself", template.Name, launchVolume)}
	}
	instance.Volumes = append(instance.Volumes, kubevirtv1.Volume{
		Name: launchVolume,
		VolumeSource: kubevirtv1.VolumeSource{ConfigMap: &kubevirtv1.ConfigMapVolumeSource{
			LocalObjectReference: corev1.LocalObjectReference{Name: LaunchConfigMapName(sandbox.Name)},
		}},
	})
	instance.Domain.Devices.Disks = append(instance.Domain.Devices.Disks, kubevirtv1.Disk{
		Name:       launchVolume,
		Serial:     LaunchDiskSerial,
		DiskDevice: kubevirtv1.DiskDevice{Disk: &kubevirtv1.DiskTarget{Bus: kubevirtv1.DiskBusVirtio}},
	})
	return nil
}
