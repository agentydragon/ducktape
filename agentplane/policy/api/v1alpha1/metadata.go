package v1alpha1

import (
	"github.com/agentydragon/ducktape/agentplane/policy/resolution"
	"k8s.io/apimachinery/pkg/types"
)

// FluxKustomizationNameLabel marks a Policy object managed from Git by Flux.
const FluxKustomizationNameLabel = "kustomize.toolkit.fluxcd.io/name"

// OwnedByIdentity reports whether the identity-uid label names this Identity incarnation.
func (b *PolicyBinding) OwnedByIdentity(uid types.UID) bool {
	return uid != "" && b.Labels[resolution.IdentityUIDLabel] == string(uid)
}
