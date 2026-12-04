package v1alpha1

import (
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// FluxKustomizationNameLabel marks a Policy object managed from Git by Flux.
const FluxKustomizationNameLabel = "kustomize.toolkit.fluxcd.io/name"

// IdentityUIDLabel on a PolicyBinding names the UID of the one Identity incarnation that owns it: PolicyService
// deletes the binding with that Identity, and a same-named successor inherits nothing. It is a label, not an
// ownerReference, so that the owner may be a record that is no Kubernetes object's metadata.uid.
const IdentityUIDLabel = "agentplane.allegedly.works/identity-uid"

// IdentityOwners are the Identity incarnations that own the binding, named by name and UID: the IdentityUIDLabel
// owner, followed by each ownerReference to an Identity that the label does not repeat.
//
// CLEANUP(added 2026-11-30): Drop the ownerReference form once no PolicyBinding in staging or gaffer-private carries
// an Identity ownerReference (slice 4.10 of agentplane/plans/identity_ownership.md; bindings created before slice
// 4.3 hold one until Kubernetes garbage collection or DeleteIdentity removes them).
func (b *PolicyBinding) IdentityOwners() []metav1.OwnerReference {
	var owners []metav1.OwnerReference
	if uid := b.Labels[IdentityUIDLabel]; uid != "" {
		owner := metav1.OwnerReference{APIVersion: SchemeGroupVersion.String(), Kind: "Identity", UID: types.UID(uid)}
		if b.Spec.Subject.Identity != nil {
			owner.Name = b.Spec.Subject.Identity.Name
		}
		owners = append(owners, owner)
	}
	for _, owner := range b.OwnerReferences {
		if owner.Kind == "Identity" && strings.HasPrefix(owner.APIVersion, SchemeGroupVersion.Group+"/") &&
			!slices.ContainsFunc(owners, func(known metav1.OwnerReference) bool { return known.UID == owner.UID }) {
			owners = append(owners, owner)
		}
	}
	return owners
}

// OwnedByIdentity reports whether the Identity incarnation uid owns the binding.
func (b *PolicyBinding) OwnedByIdentity(uid types.UID) bool {
	return slices.ContainsFunc(b.IdentityOwners(), func(owner metav1.OwnerReference) bool { return owner.UID == uid })
}
