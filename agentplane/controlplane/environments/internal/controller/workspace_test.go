package sandboxcontroller

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/runtimecredentials"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	kubevirtv1 "kubevirt.io/api/core/v1"
)

func workspaceBinding(environment *environmentapi.Environment) *environmentapi.WorkspaceBinding {
	if environment.Status.Volumes == nil {
		return nil
	}
	return environment.Status.Volumes.Workspace
}

func workspaceTemplate(kind string, layout templatespec.VolumeLayoutType) *recordstore.Template {
	template := testWorkspaceVMTemplate("guest:v1")
	w := template.Spec.WorkspaceVolume
	w.Layout = templatespec.VolumeLayout{Type: layout}
	if layout != templatespec.DirectoryTree {
		w.Layout.Filesystem = "ext4"
	}
	if layout == templatespec.BlockFilesystem {
		mode := corev1.PersistentVolumeBlock
		w.Claim.VolumeMode = &mode
	}
	if kind == "pod" {
		pod := testTemplate("runner:v1")
		pod.Spec.WorkspaceVolume = w
		pod.Spec.Pod.Spec.Containers[0].VolumeMounts = append(pod.Spec.Pod.Spec.Containers[0].VolumeMounts,
			corev1.VolumeMount{Name: w.Name, MountPath: "/workspace"})
		return pod
	}
	if layout == templatespec.DirectoryTree {
		template.Spec.VM.Template.Spec.Domain.Devices.Disks = slices.DeleteFunc(template.Spec.VM.Template.Spec.Domain.Devices.Disks,
			func(d kubevirtv1.Disk) bool { return d.Name == w.Name })
	}
	return template
}

func TestPodWithoutHarnessStoreMountsOnlyWorkspace(t *testing.T) {
	t.Parallel()
	template := workspaceTemplate("pod", templatespec.DirectoryTree)
	workspace := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "external-workspace", UID: "original"}}
	r, c := newReconciler(t, true, template, workspace)
	box := getEnvironment(t, r)
	box.Spec.Attachments = &environmentapi.VolumeAttachments{WorkspaceVolumeUID: uuid.NewString()}
	box.Status.Volumes = &environmentapi.EnvironmentVolumes{Workspace: &environmentapi.WorkspaceBinding{Name: workspace.Name, UID: string(workspace.UID), Layout: template.Spec.WorkspaceVolume.Layout}}
	recordLegacyEnvironment(t, r, box)
	reconcileOnce(t, r)
	if getPVC(t, c) != nil || getRuntimePVC(t, c) != nil || getWorkspacePVC(t, c) != nil {
		t.Fatal("expected only a workspace claim")
	}
	_, launch := getLaunch(t, c)
	if launch.GetSandbox() != nil || launch.GetWorkspace().GetSandbox().GetUid() != string(box.UID) || launch.GetWorkspace().GetVolumeUid() != box.Spec.Attachments.WorkspaceVolumeUID || launch.GetHarnessStoreUid() != "" {
		t.Fatalf("unexpected launch: %v", launch)
	}
	pod := getPod(t, c)
	if pod == nil || !slices.ContainsFunc(pod.Spec.Volumes, func(v corev1.Volume) bool {
		return v.Name == template.Spec.StateVolume.Name && v.EmptyDir != nil
	}) {
		t.Fatalf("expected Pod with ephemeral state mount: %v", pod)
	}
}

func TestWorkspaceCreationRecordsLayoutAndRendersSupportedAttachments(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		kind   string
		layout templatespec.VolumeLayoutType
	}{
		{"pod", templatespec.DirectoryTree}, {"vm", templatespec.DirectoryTree}, {"vm", templatespec.RawDiskImage}, {"vm", templatespec.BlockFilesystem},
	} {
		t.Run(scenario.kind+"/"+string(scenario.layout), func(t *testing.T) {
			template := workspaceTemplate(scenario.kind, scenario.layout)
			r, c := newReconciler(t, true, template)
			reconcileOnce(t, r)
			pvc := getWorkspacePVC(t, c)
			if pvc == nil {
				t.Fatal("no workspace claim")
			}
			var record workspaceRecord
			if err := json.Unmarshal([]byte(pvc.Annotations[WorkspaceRecordAnnotation]), &record); err != nil {
				t.Fatal(err)
			}
			if record.Layout != template.Spec.WorkspaceVolume.Layout {
				t.Fatalf("layout = %v", record.Layout)
			}
			binding := getEnvironment(t, r).Status.Volumes.Workspace
			if binding.Name != pvc.Name || binding.UID != string(pvc.UID) || binding.Layout != record.Layout {
				t.Fatalf("binding = %v", binding)
			}
			if scenario.kind == "pod" {
				pod := getPod(t, c)
				if !slices.ContainsFunc(pod.Spec.Volumes, func(v corev1.Volume) bool {
					return v.Name == workspaceVolume && v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == pvc.Name
				}) {
					t.Fatal("Pod did not attach retained workspace")
				}
			} else {
				vm := getVM(t, c)
				if volume(vm, workspaceVolume).PersistentVolumeClaim.ClaimName != pvc.Name {
					t.Fatal("VM did not attach retained claim")
				}
				virtiofs := slices.ContainsFunc(vm.Spec.Template.Spec.Domain.Devices.Filesystems, func(f kubevirtv1.Filesystem) bool { return f.Name == workspaceVolume && f.Virtiofs != nil })
				if virtiofs != (scenario.layout == templatespec.DirectoryTree) {
					t.Fatalf("virtiofs = %v", virtiofs)
				}
			}
		})
	}
}

func TestWorkspaceChangeRefusesResumeAndRetainsClaimAndHaltedVM(t *testing.T) {
	t.Parallel()
	changes := map[string]func(*recordstore.Template){
		"layout": func(s *recordstore.Template) {
			s.Spec.WorkspaceVolume.Layout = templatespec.VolumeLayout{Type: templatespec.DirectoryTree}
			s.Spec.VM.Template.Spec.Domain.Devices.Disks = slices.DeleteFunc(s.Spec.VM.Template.Spec.Domain.Devices.Disks, func(d kubevirtv1.Disk) bool { return d.Name == workspaceVolume })
		},
		"filesystem": func(s *recordstore.Template) { s.Spec.WorkspaceVolume.Layout.Filesystem = "xfs" },
		"mode": func(s *recordstore.Template) {
			mode := corev1.PersistentVolumeBlock
			s.Spec.WorkspaceVolume.Claim.VolumeMode = &mode
			s.Spec.WorkspaceVolume.Layout.Type = templatespec.BlockFilesystem
		},
		"claim": func(s *recordstore.Template) {
			s.Spec.WorkspaceVolume.Claim.Resources.Requests[corev1.ResourceStorage] = resource.MustParse("3Gi")
		},
		"removed": func(s *recordstore.Template) { s.Spec.WorkspaceVolume = nil },
		"pod":     func(s *recordstore.Template) { *s = *workspaceTemplate("pod", templatespec.DirectoryTree) },
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			template := workspaceTemplate("vm", templatespec.RawDiskImage)
			r, c := newReconciler(t, true, template)
			reconcileOnce(t, r)
			pvc := getWorkspacePVC(t, c)
			pvc.Annotations["test.example/data-marker"] = "retain"
			if err := c.Update(context.Background(), pvc); err != nil {
				t.Fatal(err)
			}
			setRunning(t, r, false)
			reconcileOnce(t, r)
			before := getVM(t, c)
			change(template)
			replaceTemplate(t, r, template)
			setRunning(t, r, true)
			reconcileOnce(t, r)
			after := getWorkspacePVC(t, c)
			if after.UID != pvc.UID || after.Annotations["test.example/data-marker"] != "retain" {
				t.Fatal("workspace data/identity was replaced")
			}
			if !equality.Semantic.DeepEqual(getVM(t, c).Spec, before.Spec) || getPod(t, c) != nil {
				t.Fatal("mismatch changed workload before refusing")
			}
			if runningReason(t, r) != "VolumeLayoutMismatch" {
				t.Fatalf("reason = %s", runningReason(t, r))
			}
		})
	}
}

// A Pod's directory workspace is held to its creation record the same way: a template edit to its claim refuses the
// resume before any Pod starts, and the claim keeps its data.
func TestPodWorkspaceClaimChangeRefusesResumeAndRetainsClaim(t *testing.T) {
	t.Parallel()
	template := workspaceTemplate("pod", templatespec.DirectoryTree)
	r, c := newReconciler(t, true, template)
	reconcileOnce(t, r)
	pvc := getWorkspacePVC(t, c)
	pvc.Annotations["test.example/data-marker"] = "retain"
	if err := c.Update(context.Background(), pvc); err != nil {
		t.Fatal(err)
	}
	setRunning(t, r, false)
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("the suspended Sandbox kept its Pod")
	}
	template.Spec.WorkspaceVolume.Claim.Resources.Requests[corev1.ResourceStorage] = resource.MustParse("3Gi")
	replaceTemplate(t, r, template)
	setRunning(t, r, true)
	reconcileOnce(t, r)
	after := getWorkspacePVC(t, c)
	if after.UID != pvc.UID || after.Annotations["test.example/data-marker"] != "retain" {
		t.Fatal("workspace data/identity was replaced")
	}
	if getPod(t, c) != nil {
		t.Fatal("a Pod started despite the changed claim")
	}
	if runningReason(t, r) != "VolumeLayoutMismatch" {
		t.Fatalf("reason = %s", runningReason(t, r))
	}
}

func TestWorkspaceRestartRecoversCreationRecordAfterFailedStatusWrite(t *testing.T) {
	t.Parallel()
	template := workspaceTemplate("vm", templatespec.RawDiskImage)
	r, c := newReconciler(t, true, template)
	// This reconcile requests the Environment Runtime credential and waits for it. Install the injected failure
	// only once the issued credential lets the next reconcile reach workspace binding.
	if _, err := r.Reconcile(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	issueCredential(t, r, environmentKey)
	allow := refuseRecordWrites(t, r, `EXISTS (SELECT FROM environment_owned_claim WHERE environment_uid=NEW.environment_uid AND purpose='Workspace')`) // The controller stops before the binding persists.
	if _, err := r.Reconcile(context.Background(), request); !recordstoretesting.Refused(err) {
		t.Fatalf("error = %v, want the refused binding write", err)
	}
	pvc := getWorkspacePVC(t, c)
	if pvc == nil || getVM(t, c) != nil || workspaceBinding(getEnvironment(t, r)) != nil {
		t.Fatal("claim creation and binding/start ordering was not preserved")
	}
	allow()
	reconcileOnce(t, r)
	if got := getEnvironment(t, r).Status.Volumes.Workspace; got.UID != string(pvc.UID) || got.Layout != template.Spec.WorkspaceVolume.Layout {
		t.Fatalf("recovered binding = %v", got)
	}
	if getVM(t, c) == nil {
		t.Fatal("recorded claim did not recover")
	}
}

func TestWorkspaceClaimCollisionsFailClosed(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"unrecorded", "foreign", "deleting", "replaced-uid", "record-conflict", "actual-mode"} {
		t.Run(change, func(t *testing.T) {
			r, c := newReconciler(t, true, workspaceTemplate("vm", templatespec.RawDiskImage))
			reconcileOnce(t, r)
			setRunning(t, r, false)
			reconcileOnce(t, r)
			before := getVM(t, c)
			pvc := getWorkspacePVC(t, c)
			switch change {
			case "unrecorded":
				delete(pvc.Annotations, WorkspaceRecordAnnotation)
			case "foreign":
				pvc.Labels[reference.SandboxUIDLabel] = "another-sandbox"
			case "deleting":
				pvc.Finalizers = []string{"test.example/hold"}
			case "replaced-uid":
				if err := c.Delete(context.Background(), pvc); err != nil {
					t.Fatal(err)
				}
				pvc.ResourceVersion = ""
				pvc.UID = types.UID("replacement")
				if err := c.Create(context.Background(), pvc); err != nil {
					t.Fatal(err)
				}
			case "record-conflict":
				pvc.Annotations[WorkspaceRecordAnnotation] = `{"layout":{"type":"DirectoryTree"}}`
			case "actual-mode":
				mode := corev1.PersistentVolumeBlock
				pvc.Spec.VolumeMode = &mode
			}
			if change != "replaced-uid" {
				if err := c.Update(context.Background(), pvc); err != nil {
					t.Fatal(err)
				}
			}
			if change == "deleting" {
				if err := c.Delete(context.Background(), pvc); err != nil {
					t.Fatal(err)
				}
			}
			setRunning(t, r, true)
			reconcileOnce(t, r)
			if runningReason(t, r) != "VolumeLayoutMismatch" {
				t.Fatalf("reason = %s", runningReason(t, r))
			}
			if !equality.Semantic.DeepEqual(getVM(t, c).Spec, before.Spec) {
				t.Fatal("collision changed halted VM")
			}
		})
	}
}

func TestInvalidWorkspaceDeclarationStartsNothing(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"missing-layout", "missing-filesystem", "unsupported-filesystem", "mode", "pod-disk", "directory-filesystem", "pod-no-mount"} {
		t.Run(change, func(t *testing.T) {
			template := workspaceTemplate("vm", templatespec.RawDiskImage)
			switch change {
			case "missing-layout":
				template.Spec.WorkspaceVolume.Layout = templatespec.VolumeLayout{}
			case "missing-filesystem":
				template.Spec.WorkspaceVolume.Layout.Filesystem = ""
			case "unsupported-filesystem":
				template.Spec.WorkspaceVolume.Layout.Filesystem = "xfs"
			case "mode":
				mode := corev1.PersistentVolumeBlock
				template.Spec.WorkspaceVolume.Claim.VolumeMode = &mode
			case "pod-disk":
				template = workspaceTemplate("pod", templatespec.RawDiskImage)
			case "directory-filesystem":
				template = workspaceTemplate("pod", templatespec.DirectoryTree)
				template.Spec.WorkspaceVolume.Layout.Filesystem = "ext4"
			case "pod-no-mount":
				template = workspaceTemplate("pod", templatespec.DirectoryTree)
				template.Spec.Pod.Spec.Containers[0].VolumeMounts = nil
			}
			r, c := newReconciler(t, true, template)
			reconcileOnce(t, r)
			if getWorkspacePVC(t, c) != nil || getVM(t, c) != nil || getPod(t, c) != nil {
				t.Fatal("invalid declaration created workspace/workload")
			}
			if runningReason(t, r) != "VolumeLayoutMismatch" {
				t.Fatalf("reason = %s", runningReason(t, r))
			}
		})
	}
}

func TestCustomVMDataVolumeWorkspaceResumesWithoutManagedDeclaration(t *testing.T) {
	t.Parallel()
	legacy := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: WorkspaceVolumeName(sandboxName), UID: "legacy-dv-pvc"}}
	r, c := newReconciler(t, true, testVMTemplate("guest:v1"), legacy)
	reconcileOnce(t, r)
	setRunning(t, r, false)
	reconcileOnce(t, r)
	setRunning(t, r, true)
	reconcileOnce(t, r)
	if !runtimecredentials.VMRunning(getVM(t, c)) || getWorkspacePVC(t, c).UID != legacy.UID || workspaceBinding(getEnvironment(t, r)) != nil {
		t.Fatal("custom VM DataVolume workspace was adopted or blocked")
	}
}

func TestOwnedUnrecordedWorkspaceIsNeverAdoptedOnFirstStart(t *testing.T) {
	t.Parallel()
	claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
		Namespace: namespace, Name: WorkspaceVolumeName(sandboxName), UID: "unrecorded-claim",
		Labels: map[string]string{reference.SandboxUIDLabel: environmentUID},
	}}
	r, c := newReconciler(t, true, workspaceTemplate("vm", templatespec.RawDiskImage), claim)
	reconcileOnce(t, r)
	if getVM(t, c) != nil || workspaceBinding(getEnvironment(t, r)) != nil || getWorkspacePVC(t, c).UID != claim.UID {
		t.Fatal("unrecorded owned claim was adopted or replaced")
	}
	if runningReason(t, r) != "VolumeLayoutMismatch" {
		t.Fatalf("reason = %s", runningReason(t, r))
	}
}

func TestLaunchGateKeepsEndedWorkloadBeforeReplacement(t *testing.T) {
	t.Parallel()
	template := workspaceTemplate("pod", templatespec.DirectoryTree)
	r, c := newReconciler(t, true, template)
	reconcileOnce(t, r)
	pod := getPod(t, c)
	pod.Status.Phase = corev1.PodFailed
	if err := c.Status().Update(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	// The Identity goes, so no replacement may start: the gate must keep the ended Pod.
	deleteIdentity(t, r, defaultIdentityOf(t, r))
	template.Spec.WorkspaceVolume.Layout = templatespec.VolumeLayout{Type: templatespec.RawDiskImage, Filesystem: "ext4"}
	replaceTemplate(t, r, template)
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatal("launch gate bypassed the retained-volume validation before deleting the ended Pod")
	}
}

func TestDirectoryWorkspaceSurvivesCompatibleVMToPodTransition(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, workspaceTemplate("vm", templatespec.DirectoryTree))
	reconcileOnce(t, r)
	claim := getWorkspacePVC(t, c)
	setRunning(t, r, false)
	reconcileOnce(t, r)
	replaceTemplate(t, r, workspaceTemplate("pod", templatespec.DirectoryTree))
	setRunning(t, r, true)
	reconcileOnce(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) == nil || getVM(t, c) != nil || getWorkspacePVC(t, c).UID != claim.UID {
		t.Fatal("compatible attachment transition lost the retained claim")
	}
}

func TestKindChangeCannotDiscardCustomVMDataVolumeDisks(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, testVMTemplate("guest:v1"))
	reconcileOnce(t, r)
	setRunning(t, r, false)
	reconcileOnce(t, r)
	before := getVM(t, c)
	replaceTemplate(t, r, testTemplate("runner:v1"))
	setRunning(t, r, true)
	reconcileOnce(t, r)
	if getPod(t, c) != nil || !equality.Semantic.DeepEqual(before.Spec, getVM(t, c).Spec) {
		t.Fatal("kind change discarded a VM's retained disks")
	}
	if runningReason(t, r) != "VolumeLayoutMismatch" {
		t.Fatalf("reason = %s", runningReason(t, r))
	}
}

func TestSealedSuspendedEnvironmentCanDeleteDespiteChangedWorkspaceLayout(t *testing.T) {
	t.Parallel()
	template := workspaceTemplate("vm", templatespec.RawDiskImage)
	r, _ := newReconciler(t, true, template)
	reconcileOnce(t, r)
	setRunning(t, r, false)
	reconcileOnce(t, r)
	environment := getEnvironment(t, r)
	meta.SetStatusCondition(&environment.Status.Conditions, metav1.Condition{Type: environmentapi.ConditionQuiesced, Status: metav1.ConditionTrue, Reason: "Quiesced", Message: "sealed before suspend", LastTransitionTime: metav1.NewTime(testNow)})
	if err := r.Rows.WriteStatus(context.Background(), environment); err != nil {
		t.Fatal(err)
	}
	template.Spec.WorkspaceVolume.Layout.Filesystem = "xfs"
	replaceTemplate(t, r, template)
	deleteEnvironment(t, r)
	// One pass deletes the VM, the next its volumes, the last lets the Sandbox go.
	for range 3 {
		reconcileOnce(t, r)
	}
	if _, err := r.Rows.Get(context.Background(), environmentKey); !errors.Is(err, recordstore.ErrNotFound) {
		t.Fatalf("sealed Sandbox deletion blocked: %v", err)
	}
}

func TestTemplateEditAfterBindingPersistenceCannotChangeValidatedAttachment(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, workspaceTemplate("vm", templatespec.RawDiskImage))
	templates := r.Templates.(testTemplates)
	r.Templates = hookedTemplates{testTemplates: templates, beforeRead: func() {
		// Every template read after the workspace binding is persisted sees a changed layout.
		if workspaceBinding(getEnvironment(t, r)) != nil {
			edited := templates[templateName]
			edited.Spec = workspaceTemplate("vm", templatespec.DirectoryTree).Spec
			templates[templateName] = edited
		}
	}}
	reconcileOnce(t, r)
	vm := getVM(t, c)
	if vm == nil {
		t.Fatal("validated workload did not start")
	}
	if slices.ContainsFunc(vm.Spec.Template.Spec.Domain.Devices.Filesystems, func(f kubevirtv1.Filesystem) bool { return f.Name == workspaceVolume }) {
		t.Fatal("a template reread attached the recorded raw disk image as a directory tree")
	}
	if !slices.ContainsFunc(vm.Spec.Template.Spec.Domain.Devices.Disks, func(d kubevirtv1.Disk) bool { return d.Name == workspaceVolume && d.Disk != nil }) {
		t.Fatal("validated disk attachment was lost")
	}
	if got := getEnvironment(t, r).Status.Volumes.Workspace.Layout.Type; got != templatespec.RawDiskImage {
		t.Fatalf("recorded layout = %s", got)
	}
}

func TestRetainedClaimsMountAndSurviveTeardown(t *testing.T) {
	t.Parallel()
	template := workspaceTemplate("pod", templatespec.DirectoryTree)
	state := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "external-state", UID: "original-state"}}
	workspace := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "external-workspace", UID: "original-workspace"}}
	r, c := newReconciler(t, true, template, state, workspace)
	box := getEnvironment(t, r)
	box.Spec.HarnessStoreUID = "store"
	box.Spec.WorkspaceVolumeUID = "workspace"
	box.Status.Volumes = &environmentapi.EnvironmentVolumes{
		State:     &environmentapi.StateBinding{Name: state.Name, UID: string(state.UID), Layout: template.Spec.StateVolume.Layout},
		Workspace: &environmentapi.WorkspaceBinding{Name: workspace.Name, UID: string(workspace.UID), Layout: template.Spec.WorkspaceVolume.Layout},
	}
	recordLegacyEnvironment(t, r, box)
	reconcileOnce(t, r)
	pod := getPod(t, c)
	if pod == nil {
		t.Fatal(getEnvironment(t, r).Status)
	}
	if getRuntimePVC(t, c) != nil {
		t.Fatal("unexpected Runtime claim alongside retained volumes")
	}
	for _, claim := range []*corev1.PersistentVolumeClaim{state, workspace} {
		if !slices.ContainsFunc(pod.Spec.Volumes, func(v corev1.Volume) bool {
			return v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == claim.Name
		}) {
			t.Fatalf("missing attachment %s", claim.Name)
		}
	}
	deleteEnvironment(t, r)
	for range 5 {
		reconcileOnce(t, r)
	}
	if _, err := r.Rows.Get(t.Context(), environmentKey); !errors.Is(err, recordstore.ErrNotFound) {
		t.Fatalf("teardown: %v", err)
	}
	for _, pvc := range []*corev1.PersistentVolumeClaim{state, workspace} {
		if err := c.Get(t.Context(), types.NamespacedName{Namespace: namespace, Name: pvc.Name}, pvc); err != nil || !pvc.DeletionTimestamp.IsZero() {
			t.Fatalf("retained claim %s: %v", pvc.Name, err)
		}
	}
}

func TestProvisionReservedVolumesBeforeLaunch(t *testing.T) {
	t.Parallel()
	template := workspaceTemplate("pod", templatespec.DirectoryTree)
	r, c := newReconciler(t, true, template)
	box := getEnvironment(t, r)
	box.Spec.HarnessStoreUID = uuid.NewString()
	box.Spec.WorkspaceVolumeUID = uuid.NewString()
	recordLegacyEnvironment(t, r, box)
	for _, v := range []recordstore.Volume{
		{UID: uuid.MustParse(box.Spec.HarnessStoreUID), Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE, Layout: template.Spec.StateVolume.Layout, Kubernetes: recordstore.KubernetesVolume{StorageClass: "ssd"}, CapacityBytes: 10 << 30},
		{UID: uuid.MustParse(box.Spec.WorkspaceVolumeUID), Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE, Layout: template.Spec.WorkspaceVolume.Layout, Kubernetes: recordstore.KubernetesVolume{StorageClass: "hdd"}, CapacityBytes: 100 << 30},
	} {
		if _, err := r.Rows.CreateVolume(t.Context(), v); err != nil {
			t.Fatal(err)
		}
	}
	reconcileOnce(t, r)
	b := getEnvironment(t, r).Status.Volumes
	if b == nil || b.State == nil || b.Workspace == nil || getPod(t, c) != nil {
		t.Fatalf("before launch: %+v", b)
	}
	reconcileOnce(t, r)
	pod := getPod(t, c)
	if pod == nil {
		t.Fatal(getEnvironment(t, r).Status)
	}
	for name, class := range map[string]string{b.State.Name: "ssd", b.Workspace.Name: "hdd"} {
		var pvc corev1.PersistentVolumeClaim
		if err := c.Get(t.Context(), types.NamespacedName{Namespace: namespace, Name: name}, &pvc); err != nil {
			t.Fatal(err)
		}
		if *pvc.Spec.StorageClassName != class || !slices.ContainsFunc(pod.Spec.Volumes, func(v corev1.Volume) bool {
			return v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == name
		}) {
			t.Fatalf("attachment %s: %v", name, pvc.Spec)
		}
	}
}
