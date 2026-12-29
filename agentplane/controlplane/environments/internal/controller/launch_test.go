package controller

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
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

// Simulate the launch ConfigMap left by a controller before #28424. Preserve
// the Environment and storage pins so only the absent control URI needs repair.
func seedNamespaceLaunch(t *testing.T, c client.Client) {
	t.Helper()
	cm, file := getLaunch(t, c)
	if cm == nil || file.GetEnvironment() == nil {
		t.Fatal("no launch to replace")
	}
	file.Environment.ControlUri = nil
	// Retired Environment field 1 was a length-delimited string.
	file.Environment.ProtoReflect().SetUnknown(append([]byte{0x0a, byte(len(namespace))}, namespace...))
	data, err := proto.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	cm.BinaryData[LaunchFile] = data
	if err := c.Update(t.Context(), cm); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeContainerMountsTheEnvironmentsLaunchFile(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)

	configMap, parsed := getLaunch(t, c)
	if configMap == nil || !ownedBy(configMap, getEnvironment(t, r)) {
		t.Fatalf("launch ConfigMap = %v, want one the Environment controls", configMap)
	}
	pod := getPod(t, c)
	if pod == nil {
		t.Fatal("no Pod")
	}
	checkLaunchPin(t, parsed, pod.Labels[environmentapi.EnvironmentRuntimeCredentialMetadataKey])
	var mounted bool
	for _, mount := range pod.Spec.Containers[0].VolumeMounts {
		mounted = mounted || mount.MountPath == legacyLaunchMountPath && mount.ReadOnly
	}
	if !mounted {
		t.Errorf("Environment Runtime container mounts = %v, want the launch ConfigMap at %s", pod.Spec.Containers[0].VolumeMounts, legacyLaunchMountPath)
	}
	var found bool
	for _, volume := range pod.Spec.Volumes {
		found = found || volume.ConfigMap != nil && volume.ConfigMap.Name == LaunchConfigMapName(environmentName)
	}
	if !found {
		t.Errorf("Pod volumes = %v, want the launch ConfigMap", pod.Spec.Volumes)
	}
}

func TestVMGetsTheLaunchFileAsADisk(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, vmSetupConfigMap("test-guest:v1"))
	reconcileOnce(t, r)

	vm := getVM(t, c)
	if vm == nil {
		t.Fatal("no VM")
	}
	_, parsed := getLaunch(t, c)
	checkLaunchPin(t, parsed, vm.Annotations[environmentapi.EnvironmentRuntimeCredentialMetadataKey])
	volume := volume(vm, launchVolume)
	if volume == nil || volume.ConfigMap == nil || volume.ConfigMap.Name != LaunchConfigMapName(environmentName) {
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
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	box := getEnvironment(t, r)
	box.Spec.HarnessStoreUID = "00000000-0000-4000-8000-000000000001"
	if waiting, err := r.Kube.ensureLaunch(t.Context(), box, requestIssued(t, r, box, nil)); err != nil || waiting != nil {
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

func checkLaunchPin(t *testing.T, launch *envconfig.Launch, id string) {
	t.Helper()
	want := &envconfig.EnvironmentIdentity{Name: proto.String(environmentName), Uid: proto.String(environmentUID), ControlUri: proto.String("spiffe://agentplane/" + namespace + "/" + environmentName + "/" + id)}
	if id == "" || !proto.Equal(launch.GetEnvironment(), want) {
		t.Fatalf("launch = %v, want %v", launch, want)
	}
}

func TestLaunchRejectsConflictingCredential(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	box := getEnvironment(t, r)
	issued := requestIssued(t, r, box, nil)
	issued.URI += "a"
	if _, err := r.Kube.ensureLaunch(t.Context(), box, issued); err == nil {
		t.Fatal("published a mismatched credential")
	}
	if cm, _ := getLaunch(t, c); cm != nil {
		t.Fatal("created a launch before checking the credential")
	}
}

func TestLaunchMountFollowsStoredRuntimeArgs(t *testing.T) {
	for _, tc := range []struct {
		args  []string
		mount string
	}{
		{[]string{"--launch-file", "/run/agentplane/sandbox/launch.pb"}, "/run/agentplane/sandbox"},
		{[]string{"--launch-file", "/run/agentplane/launch/launch.pb"}, "/run/agentplane/launch"},
		{[]string{"--launch-file=/run/agentplane/launch/launch.pb"}, "/run/agentplane/launch"},
		{[]string{"--launch-file", "/state/launch.pb"}, "/run/agentplane/sandbox"},
	} {
		spec := corev1.PodSpec{Containers: []corev1.Container{{Name: EnvironmentRuntimeContainer, Args: tc.args}}}
		if problem := withLaunch(&environmentapi.Environment{}, &spec); problem != nil {
			t.Fatal(problem)
		}
		mounts := spec.Containers[0].VolumeMounts
		if len(mounts) != 1 || !mounts[0].ReadOnly || mounts[0].MountPath != tc.mount {
			t.Fatalf("launch mounts for %v = %v, want read-only %s", tc.args, mounts, tc.mount)
		}
	}
}
