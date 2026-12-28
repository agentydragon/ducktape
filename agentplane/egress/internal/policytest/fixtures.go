// Package policytest builds matching egress policy objects and references for in-memory indexes.
package policytest

import (
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
)

func CredentialUID(name string) string { return "test-credential-" + name }

func CredentialRef(name string) *resourcepb.CredentialRef {
	return &resourcepb.CredentialRef{Name: name, Uid: CredentialUID(name)}
}

func setUID(name string) string { return "test-policy-set-" + name }

func Set(namespace, name string, rules ...*resourcepb.Grant) *policypb.PolicySet {
	return &policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Namespace: namespace, Name: name, Uid: setUID(name)},
		Spec:     &resourcepb.PolicySetSpec{Grants: rules},
	}
}

func SetRefs(names ...string) []*resourcepb.SetReference {
	refs := make([]*resourcepb.SetReference, len(names))
	for i, name := range names {
		refs[i] = &resourcepb.SetReference{Uid: setUID(name)}
	}
	return refs
}
