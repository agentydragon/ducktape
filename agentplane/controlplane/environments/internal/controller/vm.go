package sandboxcontroller

import (
	"context"
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/runtimecredentials"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// KubeVirt maps Filesystem.Name to QEMU's virtiofs tag, which is limited to 36 UTF-8 bytes.
const maxVirtiofsTagBytes = 36

func invalidVirtiofsTag(template string, filesystems []kubevirtv1.Filesystem) *unready {
	for _, filesystem := range filesystems {
		if filesystem.Virtiofs == nil {
			continue
		}
		// Go string length is the UTF-8 byte length passed through to QEMU.
		if tagBytes := len(filesystem.Name); tagBytes > maxVirtiofsTagBytes {
			return &unready{
				reason: "TemplateInvalid",
				message: fmt.Sprintf(
					"template %s defines virtiofs tag %q with %d UTF-8 bytes; QEMU allows at most %d",
					template, filesystem.Name, tagBytes, maxVirtiofsTagBytes,
				),
			}
		}
	}
	return nil
}

// haltVM stops the VM and keeps it, with its disks.
func (r *KubernetesBackend) haltVM(ctx context.Context, vm *kubevirtv1.VirtualMachine) error {
	if vm == nil || !vm.DeletionTimestamp.IsZero() || !runtimecredentials.VMRunning(vm) {
		return nil
	}
	halted := kubevirtv1.RunStrategyHalted
	vm.Spec.Running, vm.Spec.RunStrategy = nil, &halted
	return client.IgnoreNotFound(r.client.Update(ctx, vm))
}

func (r *KubernetesBackend) recordVMStartCredential(ctx context.Context, vm *kubevirtv1.VirtualMachine, issued requester.Issued) error {
	accepted := vm.Annotations[runtimecredentials.VMIUIDAnnotation]
	if vm.Annotations[environmentapi.EnvironmentRuntimeCredentialMetadataKey] == issued.ID && accepted == "" {
		return nil
	}
	ensureAnnotations(&vm.ObjectMeta)
	if accepted != "" {
		vm.Annotations[runtimecredentials.LastVMIUIDAnnotation] = accepted
	}
	vm.Annotations[environmentapi.EnvironmentRuntimeCredentialMetadataKey] = issued.ID
	vm.Annotations[runtimecredentials.VMIUIDAnnotation] = ""
	return r.client.Update(ctx, vm)
}

func (r *KubernetesBackend) acceptVMICredential(ctx context.Context, vm *kubevirtv1.VirtualMachine, vmi *kubevirtv1.VirtualMachineInstance) error {
	if vm.Annotations[runtimecredentials.VMIUIDAnnotation] != "" {
		return nil
	}
	ensureAnnotations(&vm.ObjectMeta)
	vm.Annotations[runtimecredentials.VMIUIDAnnotation] = string(vmi.UID)
	vm.Annotations[runtimecredentials.LastVMIUIDAnnotation] = string(vmi.UID)
	return r.client.Update(ctx, vm)
}

func (r *KubernetesBackend) rotateVMICredential(ctx context.Context, vm *kubevirtv1.VirtualMachine) error {
	ensureAnnotations(&vm.ObjectMeta)
	vm.Annotations[runtimecredentials.LastVMIUIDAnnotation] = vm.Annotations[runtimecredentials.VMIUIDAnnotation]
	vm.Annotations[runtimecredentials.VMIUIDAnnotation] = ""
	if runtimecredentials.VMRunning(vm) {
		halted := kubevirtv1.RunStrategyHalted
		vm.Spec.Running, vm.Spec.RunStrategy = nil, &halted
	}
	return r.client.Update(ctx, vm)
}

// startVM creates the Sandbox's VM, or starts its halted one with the template as it is now, so a
// changed image or template applies at this start; a halted VM's disks are kept.
func (r *KubernetesBackend) startVM(ctx context.Context, environment *environmentapi.Environment, w workload, template *recordstore.Template) (workload, *unready, error) {
	if !runtimecredentials.ValidID(w.credential.ID) {
		return w, &unready{reason: "RunnerCredentialMissing", message: "no Environment Runtime credential is issued for the next VMI"}, nil
	}
	vm, blocked := renderVM(environment, template, w.credential)
	if blocked != nil {
		return w, blocked, nil
	}
	if w.vm != nil {
		lastVMIUID := w.vm.Annotations[runtimecredentials.LastVMIUIDAnnotation]
		w.vm.Labels, w.vm.Annotations, w.vm.Spec = vm.Labels, vm.Annotations, vm.Spec
		if lastVMIUID != "" {
			w.vm.Annotations[runtimecredentials.LastVMIUIDAnnotation] = lastVMIUID
		}
		return w, nil, r.client.Update(ctx, w.vm)
	}
	if err := r.createChild(ctx, environment, "VirtualMachine", vm); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return w, &unready{reason: "VMConflict", message: fmt.Sprintf("VM %s exists and is not this Sandbox's", vm.Name)}, nil
		}
		return w, nil, err
	}
	w.vm = vm
	return w, nil, nil
}

// renderVM is the template's VM for this Sandbox, running, with the state and Runtime PVCs as virtiofs
// filesystems of their volumes' names and, where the template has a workspace volume, the
// workspace PVC as the volume of its name. The launcher's ServiceAccount is not set here: KubeVirt
// sets it only from a serviceAccount volume, which would hand the guest the token, so the
// namespace's launcher admission sets the Sandbox's.
func renderVM(environment *environmentapi.Environment, template *recordstore.Template, credential requester.Issued) (*kubevirtv1.VirtualMachine, *unready) {
	if blocked := validTemplate(template); blocked != nil {
		return nil, blocked
	}
	spec := template.Spec.VM.DeepCopy()
	if spec.Template == nil {
		return nil, &unready{reason: "TemplateInvalid", message: fmt.Sprintf("template %s has no VM template", template.Name)}
	}
	instance := &spec.Template.Spec
	volume, runtimeVolume := template.Spec.StateVolume.Name, template.Spec.RuntimeVolume.Name
	for _, name := range []string{volume, runtimeVolume} {
		if slices.ContainsFunc(instance.Volumes, func(v kubevirtv1.Volume) bool { return v.Name == name }) ||
			slices.ContainsFunc(instance.Domain.Devices.Filesystems, func(f kubevirtv1.Filesystem) bool { return f.Name == name }) {
			return nil, &unready{reason: "TemplateInvalid", message: fmt.Sprintf("template %s defines the managed volume %s itself", template.Name, name)}
		}
	}
	workspace := template.Spec.WorkspaceVolume
	if workspace != nil && (workspace.Name == volume || workspace.Name == runtimeVolume ||
		slices.ContainsFunc(instance.Volumes, func(v kubevirtv1.Volume) bool { return v.Name == workspace.Name })) {
		return nil, &unready{reason: "TemplateInvalid", message: fmt.Sprintf("template %s defines the workspace volume %s itself, or as the state or Runtime volume", template.Name, workspace.Name)}
	}
	if blocked := withLaunchDisk(environment, template, instance); blocked != nil {
		return nil, blocked
	}
	if blocked := withEnvironmentRuntimeTLSDisk(template, instance, credential.SecretName); blocked != nil {
		return nil, blocked
	}
	// DataVolume names are per namespace, so each Sandbox's VM gets its own, prefixed with the
	// Sandbox's name. They belong to the VM: kept while it is halted, deleted with it.
	renamed := map[string]string{}
	for i := range spec.DataVolumeTemplates {
		dv := &spec.DataVolumeTemplates[i]
		renamed[dv.Name] = environment.Name + "-" + dv.Name
		dv.Name = renamed[dv.Name]
	}
	for _, v := range instance.Volumes {
		if v.DataVolume != nil {
			if name, ok := renamed[v.DataVolume.Name]; ok {
				v.DataVolume.Name = name
			}
		}
	}
	instance.Volumes = append(instance.Volumes, pvcVolume(volume, stateClaimName(environment)), pvcVolume(runtimeVolume, RuntimeVolumeName(environment.Name)))
	if workspace != nil {
		instance.Volumes = append(instance.Volumes, pvcVolume(workspace.Name, workspaceClaimName(environment)))
		if workspace.Layout.Type == templatespec.DirectoryTree {
			instance.Domain.Devices.Filesystems = append(instance.Domain.Devices.Filesystems, kubevirtv1.Filesystem{
				Name: workspace.Name, Virtiofs: &kubevirtv1.FilesystemVirtiofs{},
			})
		}
	}
	instance.Domain.Devices.Filesystems = append(instance.Domain.Devices.Filesystems,
		kubevirtv1.Filesystem{Name: volume, Virtiofs: &kubevirtv1.FilesystemVirtiofs{}},
		kubevirtv1.Filesystem{Name: runtimeVolume, Virtiofs: &kubevirtv1.FilesystemVirtiofs{}},
	)
	if blocked := invalidVirtiofsTag(template.Name, instance.Domain.Devices.Filesystems); blocked != nil {
		return nil, blocked
	}
	// The VMI and its virt-launcher Pod carry the Sandbox labels too.
	spec.Template.ObjectMeta.Labels = withEnvironmentLabels(spec.Template.ObjectMeta.Labels, environment)
	spec.Template.ObjectMeta.Labels[environmentapi.EnvironmentRuntimeCredentialMetadataKey] = credential.ID
	always := kubevirtv1.RunStrategyAlways
	spec.Running, spec.RunStrategy = nil, &always
	meta := owned(environment)
	meta.Annotations = map[string]string{
		RenderedSpecAnnotation:                                 renderedSpec(spec),
		environmentapi.EnvironmentRuntimeCredentialMetadataKey: credential.ID,
		runtimecredentials.VMIUIDAnnotation:                    "",
		runtimecredentials.LastVMIUIDAnnotation:                "",
	}
	return &kubevirtv1.VirtualMachine{ObjectMeta: meta, Spec: *spec}, nil
}

func pvcVolume(name, claim string) kubevirtv1.Volume {
	return kubevirtv1.Volume{
		Name: name,
		VolumeSource: kubevirtv1.VolumeSource{PersistentVolumeClaim: &kubevirtv1.PersistentVolumeClaimVolumeSource{
			PersistentVolumeClaimVolumeSource: corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim},
		}},
	}
}

func vmCondition(condition *metav1.Condition, environment *environmentapi.Environment, w workload) {
	vmi := w.vmi
	switch {
	case vmi == nil:
		condition.Reason, condition.Message = "Starting", fmt.Sprintf("VM %s has no VMI yet", w.vm.Name)
	case !vmi.DeletionTimestamp.IsZero() || !environmentRunning(environment) || !runtimecredentials.VMRunning(w.vm):
		condition.Reason, condition.Message = "Stopping", fmt.Sprintf("VMI %s is stopping", vmi.Name)
	case w.launcher != nil && podHasSchedulingFailure(w.launcher):
		reason, message, _ := podSchedulingFailure(w.launcher)
		condition.Reason, condition.Message = reason, message
	case vmi.Status.Phase == kubevirtv1.Running && w.launcher != nil:
		condition.Status, condition.Reason = metav1.ConditionTrue, "VMRunning"
		condition.Message = fmt.Sprintf("VMI %s is running in Pod %s", vmi.Name, w.launcher.Name)
	case vmi.Status.Phase == kubevirtv1.Succeeded || vmi.Status.Phase == kubevirtv1.Failed:
		condition.Reason, condition.Message = "VMEnded", fmt.Sprintf("VMI %s ended (%s); KubeVirt starts a new one", vmi.Name, vmi.Status.Phase)
	default:
		condition.Reason, condition.Message = "Starting", fmt.Sprintf("VMI %s is not running yet (%s)", vmi.Name, vmi.Status.Phase)
	}
}
