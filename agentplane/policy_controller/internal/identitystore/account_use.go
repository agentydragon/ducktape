package identitystore

import (
	"errors"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kschema "k8s.io/apimachinery/pkg/runtime/schema"
)

var ManagedAccountOwnerKind = kschema.GroupVersionKind{
	Group: "policy.agentplane.allegedly.works", Version: "v1", Kind: "PostgresManagedServiceAccount",
}

func AccountCredentialName(name string) string { return "k8s-account-" + name }

func OwnsAccountUse(object, account metav1.Object) bool {
	ref := metav1.GetControllerOf(object)
	return ref != nil && ref.Kind == ManagedAccountOwnerKind.Kind &&
		ref.APIVersion == ManagedAccountOwnerKind.GroupVersion().String() &&
		ref.UID == account.GetUID() && ref.Name == account.GetName()
}

// RemoveAccountUse revokes the pair without touching a same-named record with a foreign
// owner. The account deletion marker and this removal share a database transaction.
func (p *PolicyTx) RemoveAccountUse(account metav1.Object) error {
	for _, kind := range []PolicyKind{Credential, Set} {
		record, err := p.Policy(kind, AccountCredentialName(account.GetName()))
		if errors.Is(err, ErrPolicyNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		var obj metav1.PartialObjectMetadata
		if err := record.Decode(&obj); err != nil {
			return err
		}
		if OwnsAccountUse(&obj, account) {
			if err := p.Delete(record); err != nil {
				return err
			}
		}
	}
	return nil
}
