"""Declare a PolicyService grant through the Crossplane provider."""

from __future__ import annotations

from collections.abc import Sequence

from agentplane_m_kubernetesroleset_crds.works.allegedly.m.agentplane import KubernetesRoleSet
from agentplane_m_serviceaccountgrant_crds.works.allegedly.m.agentplane import (
    ServiceAccountGrant as _ServiceAccountGrant,
    ServiceAccountGrantSpec,
    ServiceAccountGrantSpecForProvider,
    ServiceAccountGrantSpecForProviderServiceAccount,
    ServiceAccountGrantSpecReferencePolicies,
    ServiceAccountGrantSpecReferencePoliciesRoleSets,
    ServiceAccountGrantSpecReferencePoliciesRoleSetsResolve,
)
from cdk8s import ApiObjectMetadata
from cdk8s_plus_34 import ServiceAccount
from constructs import Construct


class ServiceAccountGrant(_ServiceAccountGrant):
    """Agentplane's `ServiceAccountGrant`: attaches the Git-owned `role_sets` in the grant's
    namespace to `service_account`. No `expiresAt`: a Flux-owned grant would be recreated."""

    def __init__(
        self,
        scope: Construct,
        id: str,
        *,
        metadata: ApiObjectMetadata,
        service_account: ServiceAccount,
        role_sets: Sequence[KubernetesRoleSet],
    ) -> None:
        namespace = service_account.metadata.namespace
        assert namespace is not None, f"{service_account.name=} has no namespace"
        super().__init__(
            scope,
            id,
            metadata=metadata,
            spec=ServiceAccountGrantSpec(
                for_provider=ServiceAccountGrantSpecForProvider(
                    service_account=ServiceAccountGrantSpecForProviderServiceAccount(
                        namespace=namespace, name=service_account.name
                    ),
                    role_sets=[role_set.name for role_set in role_sets],
                ),
                reference_policies=ServiceAccountGrantSpecReferencePolicies(
                    role_sets={
                        role_set.name: ServiceAccountGrantSpecReferencePoliciesRoleSets(
                            resolve=ServiceAccountGrantSpecReferencePoliciesRoleSetsResolve.ALWAYS
                        )
                        for role_set in role_sets
                    }
                ),
            ),
        )
