package rpc

import (
	"context"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// identityUIDs reads Identity CRs in namespace through objects: the Policy Controller is the only
// component that reads them (agentplane/AGENTS.md § Identities). A missing or deleting Identity is
// not found.
type identityUIDs struct {
	objects   client.Reader
	namespace string
}

func (r identityUIDs) GetIdentityUID(ctx context.Context, name string) (string, bool, error) {
	var identity policyapi.Identity
	if err := r.objects.Get(ctx, types.NamespacedName{Namespace: r.namespace, Name: name}, &identity); apierrors.IsNotFound(err) {
		return "", false, nil
	} else if err != nil {
		return "", false, err
	}
	if !identity.DeletionTimestamp.IsZero() {
		return "", false, nil
	}
	return string(identity.UID), true, nil
}
