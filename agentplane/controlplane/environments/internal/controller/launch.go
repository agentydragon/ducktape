package controller

import (
	"context"
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"google.golang.org/protobuf/proto"
	corev1 "k8s.io/api/core/v1"
	corev1ac "k8s.io/client-go/applyconfigurations/core/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"
)

const (
	// EnvironmentRuntimeContainer is the setup container that gets the launch file.
	EnvironmentRuntimeContainer = "environment-runtime"
	// Persisted Pod setups can still request the previous mount.
	legacyLaunchMountPath = "/run/agentplane/sandbox"
	LaunchMountPath       = "/run/agentplane/launch"
	// LaunchFile is the key of the Environment's launch ConfigMap that the Environment Runtime reads.
	// A VM guest finds the same file on the disk of serial
	// LaunchDiskSerial, mounted at the same LaunchMountPath by agentplane/env/images/vm.nix.
	LaunchFile       = "launch.pb"
	LaunchDiskSerial = "agentplane-launch"

	launchVolume = "agentplane-launch"
)

// LaunchConfigMapName is the Environment's launch ConfigMap.
func LaunchConfigMapName(environment string) string { return environment + "-launch" }

// ensureLaunch keeps the Environment's launch ConfigMap. It returns why no Pod may start yet; a running
// Pod is never stopped for it.
func (r *KubernetesBackend) ensureLaunch(ctx context.Context, environment *environmentapi.Environment, issued requester.Issued) (*unready, error) {
	expected, err := (workloadid.ID{Namespace: environment.Namespace, Name: environment.Name, CredentialID: issued.ID}).URI()
	if err != nil || issued.URI != expected {
		return nil, fmt.Errorf("issued control credential does not match Environment %q", environment.Name)
	}
	file := &envconfig.Launch{
		Environment: &envconfig.EnvironmentIdentity{ControlUri: proto.String(issued.URI), Name: proto.String(environment.Name), Uid: proto.String(string(environment.UID))},
	}
	if environment.Spec.ScopeRuntimeState {
		file.ScopeRuntimeState = proto.Bool(true)
	}
	if uid := environment.Spec.HarnessStoreUID; uid != "" {
		file.HarnessStoreUid = proto.String(uid)
	}
	binary, err := proto.MarshalOptions{Deterministic: true}.Marshal(file)
	if err != nil {
		return nil, err
	}
	return r.applyOwned(ctx, environment,
		corev1ac.ConfigMap(LaunchConfigMapName(environment.Name), environment.Namespace).
			WithLabels(environmentLabels(environment)).
			WithBinaryData(map[string][]byte{LaunchFile: binary}), "ConfigMapConflict")
}

// withLaunch mounts the Environment's launch ConfigMap into the setup's Environment Runtime container.
func withLaunch(environment *environmentapi.Environment, spec *corev1.PodSpec) *unready {
	i := slices.IndexFunc(spec.Containers, func(c corev1.Container) bool { return c.Name == EnvironmentRuntimeContainer })
	if i < 0 {
		return setupInvalid(fmt.Sprintf("the Pod setup has no %s container", EnvironmentRuntimeContainer))
	}
	if slices.ContainsFunc(spec.Volumes, func(v corev1.Volume) bool { return v.Name == launchVolume }) {
		return setupInvalid(fmt.Sprintf("the setup defines the launch volume %s itself", launchVolume))
	}
	spec.Volumes = append(spec.Volumes, corev1.Volume{
		Name: launchVolume,
		VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
			LocalObjectReference: corev1.LocalObjectReference{Name: LaunchConfigMapName(environment.Name)},
		}},
	})
	// Persisted Pod setups carry the Runtime arguments. Only switch mounts for
	// the new launch file; never let a setup choose an arbitrary mount path.
	mountPath := legacyLaunchMountPath
	args := spec.Containers[i].Args
	const file = LaunchMountPath + "/" + LaunchFile
	for j, arg := range args {
		if arg == "--launch-file="+file || (arg == "--launch-file" && j+1 < len(args) && args[j+1] == file) {
			mountPath = LaunchMountPath
			break
		}
	}
	spec.Containers[i].VolumeMounts = append(spec.Containers[i].VolumeMounts, corev1.VolumeMount{
		Name: launchVolume, MountPath: mountPath, ReadOnly: true,
	})
	return nil
}

// withLaunchDisk attaches the Environment's launch ConfigMap to the VM as a disk the guest finds by
// serial.
func withLaunchDisk(environment *environmentapi.Environment, instance *kubevirtv1.VirtualMachineInstanceSpec) *unready {
	if slices.ContainsFunc(instance.Volumes, func(v kubevirtv1.Volume) bool { return v.Name == launchVolume }) ||
		slices.ContainsFunc(instance.Domain.Devices.Disks, func(d kubevirtv1.Disk) bool { return d.Name == launchVolume || d.Serial == LaunchDiskSerial }) {
		return setupInvalid(fmt.Sprintf("the setup defines the launch volume %s itself", launchVolume))
	}
	instance.Volumes = append(instance.Volumes, kubevirtv1.Volume{
		Name: launchVolume,
		VolumeSource: kubevirtv1.VolumeSource{ConfigMap: &kubevirtv1.ConfigMapVolumeSource{
			LocalObjectReference: corev1.LocalObjectReference{Name: LaunchConfigMapName(environment.Name)},
		}},
	})
	instance.Domain.Devices.Disks = append(instance.Domain.Devices.Disks, kubevirtv1.Disk{
		Name:       launchVolume,
		Serial:     LaunchDiskSerial,
		DiskDevice: kubevirtv1.DiskDevice{Disk: &kubevirtv1.DiskTarget{Bus: kubevirtv1.DiskBusVirtio}},
	})
	return nil
}
