// Package policytest builds matching egress policy objects and references for in-memory indexes.
package policytest

import (
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func CredentialUID(name string) string { return "test-credential-" + name }

func CredentialRef(name string) *policyapi.CredentialRef {
	return &policyapi.CredentialRef{Name: name, UID: CredentialUID(name)}
}

func setUID(name string) string { return "test-policy-set-" + name }

func Set(namespace, name string, rules ...policyapi.Rule) *policyapi.PolicySet {
	return &policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, UID: types.UID(setUID(name))},
		Spec:       policyapi.PolicySetSpec{Rules: rules},
	}
}

func SetRefs(names ...string) []policyapi.SetReference {
	refs := make([]policyapi.SetReference, len(names))
	for i, name := range names {
		refs[i] = policyapi.SetReference{Name: name, UID: setUID(name)}
	}
	return refs
}
