package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/runtimecredentials"
	"github.com/bazelbuild/rules_go/go/runfiles"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

var vmGuestContractRlocation string

const workspaceVolume = "workspace"

type vmGuestContract struct {
	Disks struct {
		Launch struct {
			VolumeName string `json:"volume_name"`
			Serial     string `json:"serial"`
			Mount      string `json:"mount"`
		} `json:"launch"`
	} `json:"disks"`
	State struct {
		VolumeName string `json:"volume_name"`
	} `json:"state"`
	Files struct {
		Launch string `json:"launch"`
	} `json:"files"`
	EnvironmentRuntimeTLS struct {
		VolumeName  string `json:"volume_name"`
		RuntimePath string `json:"runtime_path"`
	} `json:"environment_runtime_tls"`
	EnvironmentRuntimeTrust struct {
		VolumeName string `json:"volume_name"`
		Mount      string `json:"mount"`
	} `json:"environment_runtime_trust"`
	EnvironmentRuntimeWorkloadTrust struct {
		VolumeName string `json:"volume_name"`
	} `json:"environment_runtime_workload_trust"`
}

func readVMGuestContract(t *testing.T) vmGuestContract {
	t.Helper()
	path, err := runfiles.Rlocation(vmGuestContractRlocation)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var contract vmGuestContract
	if err := json.Unmarshal(data, &contract); err != nil {
		t.Fatal(err)
	}
	return contract
}

func getWorkspacePVC(t *testing.T, c client.Client) *corev1.PersistentVolumeClaim {
	t.Helper()
	return getOrNil[corev1.PersistentVolumeClaim](t, c, client.ObjectKey{Namespace: namespace, Name: attachedWorkspace})
}

func getVM(t *testing.T, c client.Client) *kubevirtv1.VirtualMachine {
	t.Helper()
	return getOrNil[kubevirtv1.VirtualMachine](t, c, environmentKey)
}

func volume(vm *kubevirtv1.VirtualMachine, name string) *kubevirtv1.Volume {
	for i, v := range vm.Spec.Template.Spec.Volumes {
		if v.Name == name {
			return &vm.Spec.Template.Spec.Volumes[i]
		}
	}
	return nil
}

// startVMI is KubeVirt running the VM: its VMI in phase, and the VMI's virt-launcher Pod.
func startVMI(t *testing.T, c client.Client, phase kubevirtv1.VirtualMachineInstancePhase) (*kubevirtv1.VirtualMachineInstance, *corev1.Pod) {
	t.Helper()
	ctx := context.Background()
	vm := getVM(t, c)
	vmi := &kubevirtv1.VirtualMachineInstance{ObjectMeta: metav1.ObjectMeta{
		Namespace: namespace, Name: environmentName, UID: "uid-vmi",
		Labels:          vm.Spec.Template.ObjectMeta.Labels,
		OwnerReferences: []metav1.OwnerReference{controllerRef("VirtualMachine", vm.Name, vm.UID)},
	}}
	if err := c.Create(ctx, vmi); err != nil {
		t.Fatal(err)
	}
	vmi.Status.Phase = phase
	if err := c.Status().Update(ctx, vmi); err != nil {
		t.Fatal(err)
	}
	launcher := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: namespace, Name: "virt-launcher-" + environmentName + "-test", UID: "uid-launcher",
		Labels:          vmi.Labels,
		OwnerReferences: []metav1.OwnerReference{controllerRef("VirtualMachineInstance", vmi.Name, vmi.UID)},
	}}
	if phase == kubevirtv1.Running {
		launcher.Spec.NodeName = "test-node"
	}
	if err := c.Create(ctx, launcher); err != nil {
		t.Fatal(err)
	}
	return vmi, launcher
}

func controllerRef(kind, name string, uid types.UID) metav1.OwnerReference {
	controller := true
	return metav1.OwnerReference{APIVersion: kubevirtv1.SchemeGroupVersion.String(), Kind: kind, Name: name, UID: uid, Controller: &controller}
}

func TestVMEnvironmentGetsARunningVMWithStateOverVirtiofs(t *testing.T) {
	t.Parallel()
	contract := readVMGuestContract(t)
	r, c := newReconciler(t, true, vmSetupConfigMap("test-guest:v1"))
	reconcileOnce(t, r)

	if getPod(t, c) != nil {
		t.Fatal("a VM Environment started a Pod")
	}
	vm := getVM(t, c)
	if vm == nil {
		t.Fatal("no VM")
	}
	if !ownedBy(vm, getEnvironment(t, r)) {
		t.Errorf("VM owner references = %v", vm.OwnerReferences)
	}
	if !runtimecredentials.VMRunning(vm) {
		t.Errorf("VM run strategy = %v, want Always", vm.Spec.RunStrategy)
	}
	if labels := vm.Spec.Template.ObjectMeta.Labels; labels[reference.EnvironmentUIDLabel] != environmentUID || labels["app.kubernetes.io/name"] != "test-environment-vm" {
		t.Errorf("VMI template labels = %v; the VMI and its virt-launcher Pod need the Environment label", labels)
	}
	state := volume(vm, contract.State.VolumeName)
	if state == nil || state.PersistentVolumeClaim == nil || state.PersistentVolumeClaim.ClaimName != attachedState {
		t.Fatalf("VM state volume = %v, want the state PVC", state)
	}
	filesystems := vm.Spec.Template.Spec.Domain.Devices.Filesystems
	filesystemNames := make(map[string]bool, len(filesystems))
	for _, filesystem := range filesystems {
		filesystemNames[filesystem.Name] = filesystem.Virtiofs != nil
	}
	for _, tag := range []string{
		contract.State.VolumeName,
		contract.EnvironmentRuntimeTLS.VolumeName,
		contract.EnvironmentRuntimeTrust.VolumeName,
		contract.EnvironmentRuntimeWorkloadTrust.VolumeName,
	} {
		if got := len([]byte(tag)); got > maxVirtiofsTagBytes {
			t.Errorf("contract virtiofs tag %q is %d bytes, QEMU allows at most %d", tag, got, maxVirtiofsTagBytes)
		}
	}
	for _, filesystem := range filesystems {
		if got := len([]byte(filesystem.Name)); got > maxVirtiofsTagBytes {
			t.Errorf("emitted virtiofs tag %q is %d bytes, QEMU allows at most %d", filesystem.Name, got, maxVirtiofsTagBytes)
		}
	}
	if len(filesystems) != 4 || !filesystemNames[contract.State.VolumeName] || !filesystemNames[contract.EnvironmentRuntimeTLS.VolumeName] || !filesystemNames[contract.EnvironmentRuntimeTrust.VolumeName] || !filesystemNames[contract.EnvironmentRuntimeWorkloadTrust.VolumeName] {
		t.Errorf("VM filesystems = %v, want state and Environment Runtime TLS/trust/workload trust volumes over virtiofs", filesystems)
	}
	if trust := volume(vm, contract.EnvironmentRuntimeTrust.VolumeName); trust == nil || trust.ConfigMap == nil || trust.ConfigMap.Name != EnvironmentRuntimeTrustBundleName {
		t.Errorf("VM trust volume = %v, want the cluster bundle", trust)
	}
	if trust := volume(vm, contract.EnvironmentRuntimeWorkloadTrust.VolumeName); trust == nil || trust.ConfigMap == nil || trust.ConfigMap.Name != EnvironmentRuntimeWorkloadTrustBundleName {
		t.Errorf("VM workload trust volume = %v, want the workload CA bundle", trust)
	}
	if LaunchDiskSerial != contract.Disks.Launch.Serial || LaunchMountPath != contract.Disks.Launch.Mount || LaunchFile != contract.Files.Launch {
		t.Fatalf("launch disk contract = serial %q, mount %q, file %q; want %q, %q, %q", LaunchDiskSerial, LaunchMountPath, LaunchFile, contract.Disks.Launch.Serial, contract.Disks.Launch.Mount, contract.Files.Launch)
	}
	launchDisk := slices.IndexFunc(vm.Spec.Template.Spec.Domain.Devices.Disks, func(disk kubevirtv1.Disk) bool {
		return disk.Serial == contract.Disks.Launch.Serial && disk.Name == contract.Disks.Launch.VolumeName
	})
	if launchDisk < 0 {
		t.Fatalf("VM disks = %v, want launch disk %s with serial %s", vm.Spec.Template.Spec.Domain.Devices.Disks, contract.Disks.Launch.VolumeName, contract.Disks.Launch.Serial)
	}
	launchVolume := volume(vm, contract.Disks.Launch.VolumeName)
	if launchVolume == nil || launchVolume.ConfigMap == nil || launchVolume.ConfigMap.Name != LaunchConfigMapName(environmentName) {
		t.Fatalf("VM launch volume = %v, want the Environment launch ConfigMap", launchVolume)
	}
	if EnvironmentRuntimeTLSMountPath != contract.EnvironmentRuntimeTLS.RuntimePath || EnvironmentRuntimeTrustMountPath != contract.EnvironmentRuntimeTrust.Mount {
		t.Fatalf("Runtime credential paths = TLS %q, trust %q; want %q and %q", EnvironmentRuntimeTLSMountPath, EnvironmentRuntimeTrustMountPath, contract.EnvironmentRuntimeTLS.RuntimePath, contract.EnvironmentRuntimeTrust.Mount)
	}
	if reason := runningReason(t, r); reason != "Starting" {
		t.Errorf("Running reason = %s, want Starting", reason)
	}
}

func TestVirtiofsTagsOverQEMULimitAreRefused(t *testing.T) {
	t.Parallel()
	setup := vmSetupConfigMap("test-guest:v1")
	setup.Data["vm.json"] = fmt.Sprintf(`{"template": {"spec": {"domain": {"devices": {
		"disks": [{"name": "workspace", "disk": {}}], "filesystems": [{"name": %q, "virtiofs": {}}]}}}}}`,
		strings.Repeat("s", maxVirtiofsTagBytes-1)+"é")
	r, c := newReconciler(t, true, setup)
	reconcileOnce(t, r)
	if getVM(t, c) != nil {
		t.Fatal("created a VM with an overlength virtiofs tag")
	}
	if reason := runningReason(t, r); reason != "SetupInvalid" {
		t.Fatalf("Running reason = %s, want SetupInvalid for a 37-byte QEMU virtiofs tag", reason)
	}
}

func TestRunningVMReportsItsLauncherPodAsTheIncarnation(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, vmSetupConfigMap("test-guest:v1"))
	reconcileOnce(t, r)
	_, launcher := startVMI(t, c, kubevirtv1.Running)
	reconcileOnce(t, r)
	if reason := runningReason(t, r); reason != "VMRunning" {
		t.Errorf("Running reason = %s, want VMRunning", reason)
	}
	if incarnation := getEnvironment(t, r).Status.Incarnation; incarnation == nil || incarnation.Name != launcher.Name || incarnation.UID != string(launcher.UID) {
		t.Errorf("status incarnation = %v, want the virt-launcher Pod", incarnation)
	}
}

func TestVMEnvironmentIsReadyWhenItsLauncherPodIsReady(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, vmSetupConfigMap("test-guest:v1"))
	reconcileOnce(t, r)
	_, launcher := startVMI(t, c, kubevirtv1.Running)
	reconcileOnce(t, r)
	if got := getReadyCondition(t, r); got.Status != metav1.ConditionFalse || got.Reason != "PodNotReady" {
		t.Errorf("Ready = %s/%s with a launcher that is not Ready, want False/PodNotReady", got.Status, got.Reason)
	}
	setPodReady(t, c, launcher, corev1.ConditionTrue)
	reconcileOnce(t, r)
	if got := getCondition(t, r, environmentapi.ConditionWorkloadReady); got.Status != metav1.ConditionTrue {
		t.Errorf("WorkloadReady = %s/%s with a Ready launcher, want True", got.Status, got.Reason)
	}
	if got := getReadyCondition(t, r); got.Status != metav1.ConditionFalse || got.Reason != "NeverConnected" {
		t.Errorf("Ready = %s/%s with a guest Environment Runtime that never reached the Gateway, want False/NeverConnected", got.Status, got.Reason)
	}
	connect(t, r, string(launcher.UID))
	reconcileOnce(t, r)
	if got := getReadyCondition(t, r); got.Status != metav1.ConditionTrue {
		t.Errorf("Ready = %s/%s with a connected guest Environment Runtime, want True", got.Status, got.Reason)
	}
}

func TestStopHaltsTheVMAndKeepsIt(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, vmSetupConfigMap("test-guest:v1"))
	reconcileOnce(t, r)
	vmi, _ := startVMI(t, c, kubevirtv1.Running)
	setRunning(t, r, false)
	reconcileOnce(t, r)
	vm := getVM(t, c)
	if vm == nil || runtimecredentials.VMRunning(vm) {
		t.Fatalf("stopped VM = %v, want it kept and Halted", vm)
	}
	if reason := runningReason(t, r); reason != "Stopping" {
		t.Errorf("Running reason = %s, want Stopping while the VMI is there", reason)
	}
	if err := c.Delete(context.Background(), vmi); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if stage := getEnvironment(t, r).Status.StopStage; stage != observedstate.StopStageStopped {
		t.Errorf("stopStage = %q, want Stopped", stage)
	}
	if getPVC(t, c) == nil {
		t.Fatal("stopping deleted the state PVC")
	}
}

func TestSuspendVMWithUnscheduledLauncher(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name               string
		legacyPublished    bool
		scheduleBeforeStop bool
		scheduleOnDelete   bool
	}{
		{name: "unpublished"},
		{name: "scheduled while still unpublished", scheduleBeforeStop: true},
		{name: "already published and quiescing", legacyPublished: true},
		{name: "scheduler binds before deletion", legacyPublished: true, scheduleOnDelete: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			r, c := newReconciler(t, true, vmSetupConfigMap("test-guest:v1"))
			reconcileOnce(t, r)
			vmi, launcher := startVMI(t, c, kubevirtv1.Scheduling)
			reconcileOnce(t, r)
			environment := getEnvironment(t, r)
			if environment.Status.Incarnation != nil {
				t.Errorf("published the unscheduled launcher: %+v", environment.Status.Incarnation)
			}
			if tc.legacyPublished {
				environment.Status.Incarnation = &environmentapi.Incarnation{Name: launcher.Name, UID: string(launcher.UID)}
				if !tc.scheduleOnDelete {
					environment.Status.StopStage = observedstate.StopStageQuiescing
					environment.Status.QuiesceAttempt = &environmentapi.QuiesceAttempt{
						RunnerPodUID: string(launcher.UID), AttemptedAt: metav1.NewTime(testNow),
					}
				}
				if err := r.Rows.WriteStatus(ctx, environment); err != nil {
					t.Fatal(err)
				}
			}
			setRunning(t, r, false)
			if tc.scheduleBeforeStop {
				launcher.Spec.NodeName = "test-node"
				if err := c.Update(ctx, launcher); err != nil {
					t.Fatal(err)
				}
			}
			quiescer := r.Quiescer.(*fakeQuiescer)
			quiescer.err = errors.New("Environment Runtime unreachable")
			if tc.scheduleOnDelete {
				r.Kube.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
					Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
						options := (&client.DeleteOptions{}).ApplyOptions(opts)
						if options.Preconditions == nil || options.Preconditions.UID == nil || *options.Preconditions.UID != launcher.UID {
							t.Fatalf("launcher delete lacks its UID precondition: %+v", options.Preconditions)
						}
						launcher.Spec.NodeName = "test-node"
						if err := c.Update(ctx, launcher); err != nil {
							return err
						}
						return c.Delete(ctx, obj, opts...)
					},
				})
				if _, err := r.Reconcile(ctx, request); !apierrors.IsConflict(err) {
					t.Fatalf("reconcile after scheduler bind = %v, want conflict", err)
				}
				reconcileOnce(t, r)
				if !runtimecredentials.VMRunning(getVM(t, c)) || quiescer.calls != 1 {
					t.Fatalf("scheduler won: VM running=%v, quiesce calls=%d, want running and one call",
						runtimecredentials.VMRunning(getVM(t, c)), quiescer.calls)
				}
				return
			}
			reconcileOnce(t, r)
			if runtimecredentials.VMRunning(getVM(t, c)) || quiescer.calls != 0 {
				t.Fatalf("VM running=%v, quiesce calls=%d, want Halted and no calls",
					runtimecredentials.VMRunning(getVM(t, c)), quiescer.calls)
			}
			if tc.legacyPublished {
				if err := c.Get(ctx, client.ObjectKeyFromObject(launcher), &corev1.Pod{}); !apierrors.IsNotFound(err) {
					t.Fatalf("the published launcher can still be bound: get returned %v", err)
				}
			}
			// KubeVirt removes the VMI after its launcher is gone.
			if err := c.Delete(ctx, vmi); err != nil {
				t.Fatal(err)
			}
			reconcileOnce(t, r)
			status := getEnvironment(t, r).Status
			if status.StopStage != observedstate.StopStageStopped || status.QuiesceAttempt != nil || status.QuiescedIncarnation != nil {
				t.Fatalf("stage=%q, attempt=%v, sealed=%v, want Stopped without a seal", status.StopStage, status.QuiesceAttempt, status.QuiescedIncarnation)
			}
			if tc.legacyPublished && (status.Incarnation == nil || status.Incarnation.UID != string(launcher.UID)) {
				t.Fatalf("lost the previously published incarnation needed for journal recovery: %+v", status.Incarnation)
			}
			if !tc.legacyPublished && status.Incarnation != nil {
				t.Fatalf("published a launcher while stopping: %+v", status.Incarnation)
			}
			if getPVC(t, c) == nil {
				t.Fatal("suspend removed the state volume")
			}
		})
	}
}

func TestStartRendersAHaltedVMFromTheSetupAsItIsThen(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, false, vmSetupConfigMap("test-guest:v1"))
	reconcileOnce(t, r)
	setRunning(t, r, true)
	reconcileOnce(t, r)
	setRunning(t, r, false)
	reconcileOnce(t, r)
	before := getVM(t, c)
	seedNamespaceLaunch(t, c)

	replaceSetup(t, c, vmSetupConfigMap("test-guest:v2"))
	setRunning(t, r, true)
	reconcileOnce(t, r)
	vm := getVM(t, c)
	_, launch := getLaunch(t, c)
	checkLaunchPin(t, launch, vm.Annotations[environmentapi.EnvironmentRuntimeCredentialMetadataKey])
	if vm.UID != before.UID {
		t.Fatal("start replaced the halted VM, and with it its disks")
	}
	if !runtimecredentials.VMRunning(vm) || volume(vm, "root").ContainerDisk.Image != "test-guest:v2" {
		t.Errorf("started VM runs %v with image %s, want Always with the setup's new image", vm.Spec.RunStrategy, volume(vm, "root").ContainerDisk.Image)
	}
}

func TestVMDeletionWaitsForTheVMIBeforeTheStateVolume(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, vmSetupConfigMap("test-guest:v1"))
	reconcileOnce(t, r)
	vmi, launcher := startVMI(t, c, kubevirtv1.Running)
	reconcileOnce(t, r) // Accept the VMI and publish its launcher as the Environment Runtime incarnation.
	connect(t, r, string(launcher.UID))
	stateKey, _ := makeLegacy(t, r, c)
	r.Quiescer.(*fakeQuiescer).err = errors.New("Environment Runtime unreachable")
	deleteEnvironment(t, r)
	reconcileOnce(t, r)
	if getVM(t, c) == nil {
		t.Fatal("deletion removed the VM before the Sessions were sealed")
	}
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	if getVM(t, c) != nil {
		t.Fatal("deletion left the VM once the Sessions were sealed")
	}
	reconcileOnce(t, r)
	if getOrNil[corev1.PersistentVolumeClaim](t, c, stateKey) == nil {
		t.Fatal("the state PVC went while the VMI's guest could still be writing to it")
	}
	if getOrNil[corev1.Pod](t, c, client.ObjectKeyFromObject(launcher)) == nil {
		t.Fatal("teardown deleted the virt-launcher Pod instead of leaving it to its VMI")
	}
	// KubeVirt deletes the virt-launcher Pod, then the VMI.
	for _, object := range []client.Object{launcher, vmi} {
		if err := c.Delete(context.Background(), object); err != nil {
			t.Fatal(err)
		}
	}
	reconcileOnce(t, r)
	if getOrNil[corev1.PersistentVolumeClaim](t, c, stateKey) != nil {
		t.Fatal("the state PVC outlived the VMI")
	}
	reconcileOnce(t, r)
	if _, err := r.Rows.Get(context.Background(), environmentKey); !errors.Is(err, recordstore.ErrNotFound) {
		t.Fatalf("Environment still present once the VMI was gone: %v", err)
	}
}

func TestHaltedVMKeepsItsWorkspaceVolume(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, vmSetupConfigMap("test-guest:v1"))
	reconcileOnce(t, r)
	setRunning(t, r, false)
	reconcileOnce(t, r)
	setRunning(t, r, true)
	reconcileOnce(t, r)

	if pvc := getWorkspacePVC(t, c); pvc == nil || pvc.UID != attachedClaimUID || !pvc.DeletionTimestamp.IsZero() {
		t.Errorf("workspace PVC after stop and start = %v, want the one from before", pvc)
	}
	if v := volume(getVM(t, c), workspaceVolume); v == nil || v.PersistentVolumeClaim == nil || v.PersistentVolumeClaim.ClaimName != attachedWorkspace {
		t.Errorf("restarted VM workspace volume = %v, want the PVC", v)
	}
}

// A halted pre-retirement VM still describes its last boot, including the
// Runtime virtiofs share. The next start must rebuild the attachments while
// retaining the binding needed to clean up the old claim at deletion.
func TestResumeVMWithRetiredRuntimeClaim(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, vmSetupConfigMap("guest:v1"))
	reconcileOnce(t, r)
	box := getEnvironment(t, r)
	legacy := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: environmentName + "-runtime", Labels: environmentLabels(box)}}
	if err := c.Create(t.Context(), legacy); err != nil {
		t.Fatal(err)
	}
	box.Status.Volumes.Runtime = &environmentapi.StateBinding{Name: legacy.Name, UID: string(legacy.UID), Layout: environmentapi.VolumeLayout{Type: environmentapi.DirectoryTree}}
	if err := r.Rows.WriteStatus(t.Context(), box); err != nil {
		t.Fatal(err)
	}
	vm := getVM(t, c)
	instance := &vm.Spec.Template.Spec
	instance.Volumes = append(instance.Volumes, pvcVolume("runtime", legacy.Name))
	instance.Domain.Devices.Filesystems = append(instance.Domain.Devices.Filesystems, kubevirtv1.Filesystem{Name: "runtime", Virtiofs: &kubevirtv1.FilesystemVirtiofs{}})
	if err := c.Update(t.Context(), vm); err != nil {
		t.Fatal(err)
	}
	setRunning(t, r, false)
	reconcileOnce(t, r)
	if halted := getVM(t, c); runtimecredentials.VMRunning(halted) || volume(halted, "runtime") == nil {
		t.Fatal("expected the suspended VM to retain its original Runtime attachment")
	}

	replaceSetup(t, c, vmSetupConfigMap("guest:v2"))
	setRunning(t, r, true)
	reconcileOnce(t, r)
	resumed := getVM(t, c)
	if !runtimecredentials.VMRunning(resumed) || volume(resumed, "root").ContainerDisk.Image != "guest:v2" {
		t.Fatalf("upgraded VM did not start: %s", runningReason(t, r))
	}
	if !apiequality.Semantic.DeepEqual(getEnvironment(t, r).Status.Volumes, box.Status.Volumes) {
		t.Fatal("resume changed the recorded claim bindings")
	}
	for name, pvc := range map[string]*corev1.PersistentVolumeClaim{"state": getPVC(t, c), workspaceVolume: getWorkspacePVC(t, c)} {
		v := volume(resumed, name)
		if pvc == nil || !pvc.DeletionTimestamp.IsZero() || v == nil || v.PersistentVolumeClaim == nil || v.PersistentVolumeClaim.ClaimName != pvc.Name {
			t.Fatalf("missing retained %s attachment", name)
		}
	}
	if string(getPVC(t, c).UID) != box.Status.Volumes.State.UID || string(getWorkspacePVC(t, c).UID) != box.Status.Volumes.Workspace.UID {
		t.Fatal("resume replaced a durable claim")
	}
	if old := getRuntimePVC(t, c); old == nil || old.UID != legacy.UID || !old.DeletionTimestamp.IsZero() {
		t.Fatal("resume removed or replaced the retired claim")
	}
	spec := resumed.Spec.Template.Spec
	for _, v := range spec.Volumes {
		if v.Name == "runtime" || (v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == legacy.Name) {
			t.Fatalf("resumed VM still attaches retired volume %q", v.Name)
		}
	}
	if slices.ContainsFunc(spec.Domain.Devices.Filesystems, func(f kubevirtv1.Filesystem) bool { return f.Name == "runtime" }) ||
		slices.ContainsFunc(spec.Domain.Devices.Disks, func(d kubevirtv1.Disk) bool { return d.Name == "runtime" }) {
		t.Fatal("resumed VM still requires a Runtime device")
	}
}
