package sandboxcontroller

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
	"google.golang.org/protobuf/proto"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func getLaunch(t *testing.T, c client.Client) (*corev1.ConfigMap, *envconfig.Launch) {
	t.Helper()
	parsed := &envconfig.Launch{}
	configMap := getOrNil[corev1.ConfigMap](t, c, launchKey)
	if configMap == nil {
		return nil, parsed
	}
	if _, ok := configMap.Data["launch.json"]; ok {
		t.Fatal("launch ConfigMap still contains JSON")
	}
	if err := proto.Unmarshal(configMap.BinaryData[LaunchFile], parsed); err != nil {
		t.Fatal(err)
	}
	return configMap, parsed
}

func TestRuntimeContainerMountsTheEnvironmentsLaunchFile(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)

	configMap, parsed := getLaunch(t, c)
	if configMap == nil || !ownedBy(configMap, getEnvironment(t, r)) {
		t.Fatalf("launch ConfigMap = %v, want one the Sandbox controls", configMap)
	}
	want := &envconfig.Launch{
		Sandbox: &envconfig.Sandbox{Namespace: proto.String(namespace), Name: proto.String(sandboxName), Uid: proto.String(environmentUID)},
	}
	if !proto.Equal(parsed, want) {
		t.Errorf("launch = %+v, want %+v", parsed, want)
	}
	pod := getPod(t, c)
	if pod == nil {
		t.Fatal("no Pod")
	}
	var mounted bool
	for _, mount := range pod.Spec.Containers[0].VolumeMounts {
		mounted = mounted || mount.MountPath == LaunchMountPath && mount.ReadOnly
	}
	if !mounted {
		t.Errorf("Environment Runtime container mounts = %v, want the launch ConfigMap at %s", pod.Spec.Containers[0].VolumeMounts, LaunchMountPath)
	}
	var found bool
	for _, volume := range pod.Spec.Volumes {
		found = found || volume.ConfigMap != nil && volume.ConfigMap.Name == LaunchConfigMapName(sandboxName)
	}
	if !found {
		t.Errorf("Pod volumes = %v, want the launch ConfigMap", pod.Spec.Volumes)
	}
}

func TestVMGetsTheLaunchFileAsADisk(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, testVMTemplate("test-guest:v1"))
	reconcileOnce(t, r)

	vm := getVM(t, c)
	if vm == nil {
		t.Fatal("no VM")
	}
	volume := volume(vm, launchVolume)
	if volume == nil || volume.ConfigMap == nil || volume.ConfigMap.Name != LaunchConfigMapName(sandboxName) {
		t.Fatalf("VM launch volume = %v, want the launch ConfigMap", volume)
	}
	var serial string
	for _, disk := range vm.Spec.Template.Spec.Domain.Devices.Disks {
		if disk.Name == launchVolume {
			serial = disk.Serial
		}
	}
	if serial != LaunchDiskSerial {
		t.Errorf("launch disk serial = %q, want %q", serial, LaunchDiskSerial)
	}
}

func TestLaunchPublishesHarnessStorePin(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	box := getEnvironment(t, r)
	box.Spec.HarnessStoreUID = "00000000-0000-4000-8000-000000000001"
	if waiting, err := r.Kube.ensureLaunch(t.Context(), box); err != nil || waiting != nil {
		t.Fatalf("launch: %v, %v", waiting, err)
	}
	cm, launch := getLaunch(t, c)
	if cm == nil || launch.GetHarnessStoreUid() != box.Spec.HarnessStoreUID {
		t.Fatal("missing binary launch store pin")
	}
	if _, ok := cm.Data["launch.json.harness-store-uid"]; ok {
		t.Fatal("launch ConfigMap still contains the redundant HarnessStore UID sidecar")
	}
}
