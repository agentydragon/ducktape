"""PolicyBinding specs that follow Git-owned PolicySets and named Identities."""

from collections.abc import Sequence

from agentplane_m_policybinding_crds.works.allegedly.m.agentplane import (
    PolicyBindingSpec,
    PolicyBindingSpecForProvider,
    PolicyBindingSpecForProviderPolicySetRefs,
    PolicyBindingSpecForProviderSubject,
    PolicyBindingSpecReferencePolicies,
    PolicyBindingSpecReferencePoliciesIdentity,
    PolicyBindingSpecReferencePoliciesIdentityResolve,
    PolicyBindingSpecReferencePoliciesPolicySets,
    PolicyBindingSpecReferencePoliciesPolicySetsResolve,
)


def git_owned_policy_binding_spec(
    *, subject: PolicyBindingSpecForProviderSubject, policy_sets: Sequence[str]
) -> PolicyBindingSpec:
    return PolicyBindingSpec(
        for_provider=PolicyBindingSpecForProvider(
            subject=subject,
            policy_set_refs=[PolicyBindingSpecForProviderPolicySetRefs(name=name) for name in policy_sets],
        ),
        reference_policies=PolicyBindingSpecReferencePolicies(
            identity=PolicyBindingSpecReferencePoliciesIdentity(
                resolve=PolicyBindingSpecReferencePoliciesIdentityResolve.ALWAYS
            )
            if subject.identity_name is not None
            else None,
            policy_sets={
                name: PolicyBindingSpecReferencePoliciesPolicySets(
                    resolve=PolicyBindingSpecReferencePoliciesPolicySetsResolve.ALWAYS
                )
                for name in policy_sets
            },
        ),
    )
