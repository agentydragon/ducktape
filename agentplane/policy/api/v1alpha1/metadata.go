package v1alpha1

import "k8s.io/apimachinery/pkg/types"

// FluxKustomizationNameLabel marks a Policy object managed from Git by Flux.
const FluxKustomizationNameLabel = "kustomize.toolkit.fluxcd.io/name"

// IdentityUIDLabel on a PolicyBinding names the UID of the one Identity incarnation that owns it: PolicyService
// deletes the binding with that Identity, and a same-named successor inherits nothing. It is a label, not an
// ownerReference, so that the owner may be a record that is no Kubernetes object's metadata.uid.
const IdentityUIDLabel = "agentplane.allegedly.works/identity-uid"

// OwnedByIdentity reports whether the identity-uid label names this Identity incarnation.
func (b *PolicyBinding) OwnedByIdentity(uid types.UID) bool {
	return uid != "" && b.Labels[IdentityUIDLabel] == string(uid)
}
