// Package templatespec defines the schema used by the EnvironmentService and the Crossplane template provider.
//
// +kubebuilder:object:generate=true
package templatespec

import (
	corev1 "k8s.io/api/core/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"
)

// StateVolume is a PVC of retained environment state. Pod and VM backends keep a directory tree.
type StateVolume struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Type=object
	Claim corev1.PersistentVolumeClaimSpec `json:"claim"`
	// +kubebuilder:validation:XValidation:rule="self.type == 'DirectoryTree' || self.type == 'RawDiskImage'",message="state volume requires DirectoryTree or RawDiskImage"
	Layout VolumeLayout `json:"layout"`
}

type VolumeLayoutType string

const (
	DirectoryTree   VolumeLayoutType = "DirectoryTree"
	RawDiskImage    VolumeLayoutType = "RawDiskImage"
	BlockFilesystem VolumeLayoutType = "BlockFilesystem"
)

// VolumeLayout describes contents independently of the workload attachment.
// +kubebuilder:validation:XValidation:rule="self.type == 'DirectoryTree' ? !has(self.filesystem) : has(self.filesystem)",message="DirectoryTree omits filesystem; disk layouts require it"
type VolumeLayout struct {
	// +kubebuilder:validation:Enum=DirectoryTree;RawDiskImage;BlockFilesystem
	Type VolumeLayoutType `json:"type"`
	// +kubebuilder:validation:Enum=ext4
	Filesystem string `json:"filesystem,omitempty"`
}

// WorkspaceVolume is retained by the Sandbox across workload replacements.
// +kubebuilder:validation:XValidation:rule="self.layout.type == 'BlockFilesystem' ? has(self.claim.volumeMode) && self.claim.volumeMode == 'Block' : !has(self.claim.volumeMode) || self.claim.volumeMode == 'Filesystem'",message="BlockFilesystem needs Block volumeMode; other layouts use Filesystem"
type WorkspaceVolume struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// +kubebuilder:pruning:PreserveUnknownFields
	Claim  corev1.PersistentVolumeClaimSpec `json:"claim"`
	Layout VolumeLayout                     `json:"layout"`
}

// EnvironmentTemplateSpec sets the Sandbox's kind: exactly one of Pod or VM.
// +kubebuilder:validation:ExactlyOneOf=pod;vm
// +kubebuilder:validation:XValidation:rule="!has(self.workspaceVolume) || !has(self.pod) || self.workspaceVolume.layout.type == 'DirectoryTree'",message="Pod workspaces require DirectoryTree layout"
// +kubebuilder:validation:XValidation:rule="has(self.pod) || has(self.runtimeVolume)",message="VM templates require a Runtime volume"
// +kubebuilder:validation:XValidation:rule="(self.stateVolume.layout.type == 'DirectoryTree' && (!has(self.runtimeVolume) || self.runtimeVolume.layout.type == 'DirectoryTree'))",message="Pod and VM state and Runtime volumes require DirectoryTree without a filesystem"
// +kubebuilder:validation:XValidation:rule="!has(self.runtimeVolume) || (self.runtimeVolume.name != self.stateVolume.name && (!has(self.workspaceVolume) || self.workspaceVolume.name != self.runtimeVolume.name))",message="Runtime volume name must differ from state and workspace"
// +kubebuilder:validation:XValidation:rule="!has(self.workspaceVolume) || self.workspaceVolume.name != self.stateVolume.name",message="state and workspace volumes need distinct names"
type EnvironmentTemplateSpec struct {
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Type=object
	Pod *corev1.PodTemplateSpec `json:"pod,omitempty"`
	// VM is the VirtualMachine's spec; the controller sets its run strategy from spec.running.
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Type=object
	VM *kubevirtv1.VirtualMachineSpec `json:"vm,omitempty"`
	// StateVolume holds Session journals, harness homes and Session records. A Sandbox may attach an
	// independent HarnessStore Volume here, which can move to another Sandbox.
	StateVolume StateVolume `json:"stateVolume"`
	// RuntimeVolume is a Sandbox-owned claim deleted with the Sandbox. Native Pods may omit it.
	RuntimeVolume   *StateVolume     `json:"runtimeVolume,omitempty"`
	WorkspaceVolume *WorkspaceVolume `json:"workspaceVolume,omitempty"`
}
