package templatespec

import (
	"slices"

	corev1 "k8s.io/api/core/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"
)

// TemplateInvalidError is why a template cannot start a Sandbox of any kind.
type TemplateInvalidError struct{ Message string }

func (e *TemplateInvalidError) Error() string { return e.Message }

// VolumeLayoutError is why a template's state, Runtime or workspace volume cannot hold its declared layout.
type VolumeLayoutError struct{ Message string }

func (e *VolumeLayoutError) Error() string { return e.Message }

func layoutMismatch(message string) error { return &VolumeLayoutError{Message: message} }

// ClaimMode is the claim's volume mode, Filesystem when unset.
func ClaimMode(spec corev1.PersistentVolumeClaimSpec) corev1.PersistentVolumeMode {
	if spec.VolumeMode == nil {
		return corev1.PersistentVolumeFilesystem
	}
	return *spec.VolumeMode
}

// ValidateTemplateSpec checks what a template must hold to start a Sandbox: exactly one of Pod or VM,
// and state, Runtime and workspace volumes whose layouts that kind can attach. It returns a TemplateInvalidError or a
// VolumeLayoutError.
func ValidateTemplateSpec(spec *EnvironmentTemplateSpec) error {
	kinds := 0
	for _, set := range []bool{spec.Pod != nil, spec.VM != nil} {
		if set {
			kinds++
		}
	}
	if kinds != 1 {
		return &TemplateInvalidError{Message: "must set exactly one of pod or vm"}
	}
	if err := validateRetainedVolume(spec, "state", spec.StateVolume); err != nil {
		return err
	}
	if runtime := spec.RuntimeVolume; runtime != nil {
		if err := validateRetainedVolume(spec, "Runtime", *runtime); err != nil {
			return err
		}
		if runtime.Name == spec.StateVolume.Name {
			return layoutMismatch("Runtime volume name conflicts with the state volume")
		}
	} else if spec.Pod == nil {
		return layoutMismatch("VM templates require a Runtime volume")
	}
	return validateWorkspace(spec)
}

func validateRetainedVolume(spec *EnvironmentTemplateSpec, role string, volume StateVolume) error {
	if volume.Name == "" {
		return layoutMismatch(role + " volume name is empty")
	}
	layout := volume.Layout
	if ClaimMode(volume.Claim) != corev1.PersistentVolumeFilesystem {
		return layoutMismatch(role + " volume requires a Filesystem claim")
	}
	if layout.Type != DirectoryTree || layout.Filesystem != "" {
		return layoutMismatch("Pod and VM " + role + " volumes require DirectoryTree")
	}
	return nil
}

func validateWorkspace(spec *EnvironmentTemplateSpec) error {
	w := spec.WorkspaceVolume
	if w == nil {
		return nil
	}
	if w.Name == "" || w.Name == spec.StateVolume.Name || (spec.RuntimeVolume != nil && w.Name == spec.RuntimeVolume.Name) {
		return layoutMismatch("workspace volume name is empty or conflicts with the state or Runtime volume")
	}
	switch w.Layout.Type {
	case DirectoryTree:
		if w.Layout.Filesystem != "" || ClaimMode(w.Claim) != corev1.PersistentVolumeFilesystem {
			return layoutMismatch("DirectoryTree requires a Filesystem claim and no filesystem field")
		}
	case RawDiskImage, BlockFilesystem:
		mode := corev1.PersistentVolumeFilesystem
		if w.Layout.Type == BlockFilesystem {
			mode = corev1.PersistentVolumeBlock
		}
		if w.Layout.Filesystem != "ext4" || ClaimMode(w.Claim) != mode {
			return layoutMismatch("disk layouts require explicit ext4 and a matching claim volumeMode")
		}
		if spec.Pod != nil {
			return layoutMismatch("disk workspaces cannot attach to a Pod")
		}
	default:
		return layoutMismatch("workspace layout type is not supported")
	}
	if spec.Pod != nil {
		if slices.ContainsFunc(spec.Pod.Spec.Volumes, func(v corev1.Volume) bool { return v.Name == w.Name }) {
			return layoutMismatch("template defines the managed workspace volume itself")
		}
		mounted := false
		for _, container := range append(slices.Clone(spec.Pod.Spec.Containers), spec.Pod.Spec.InitContainers...) {
			if slices.ContainsFunc(container.VolumeDevices, func(v corev1.VolumeDevice) bool { return v.Name == w.Name }) {
				return layoutMismatch("DirectoryTree requires a regular Pod volume mount")
			}
			mounted = mounted || slices.ContainsFunc(container.VolumeMounts, func(v corev1.VolumeMount) bool { return v.Name == w.Name && v.MountPath != "" })
		}
		if !mounted {
			return layoutMismatch("Pod workspace has no volume mount of its declared name")
		}
		return nil
	}
	if spec.VM.Template == nil {
		return layoutMismatch("VM template is missing its instance template")
	}
	instance := &spec.VM.Template.Spec
	if slices.ContainsFunc(instance.Volumes, func(v kubevirtv1.Volume) bool { return v.Name == w.Name }) ||
		slices.ContainsFunc(spec.VM.DataVolumeTemplates, func(v kubevirtv1.DataVolumeTemplateSpec) bool { return v.Name == w.Name }) ||
		slices.ContainsFunc(instance.Domain.Devices.Filesystems, func(v kubevirtv1.Filesystem) bool { return v.Name == w.Name }) {
		return layoutMismatch("template defines the managed workspace attachment itself")
	}
	disk := slices.ContainsFunc(instance.Domain.Devices.Disks, func(d kubevirtv1.Disk) bool { return d.Name == w.Name && d.Disk != nil })
	if w.Layout.Type == DirectoryTree {
		if slices.ContainsFunc(instance.Domain.Devices.Disks, func(d kubevirtv1.Disk) bool { return d.Name == w.Name }) {
			return layoutMismatch("DirectoryTree attaches to a VM through virtiofs, not a disk")
		}
	} else if !disk {
		return layoutMismatch("disk workspace needs a disk device of its declared name")
	}
	return nil
}
