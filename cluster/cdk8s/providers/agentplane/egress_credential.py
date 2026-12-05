"""Git-authored, value-free definitions reconciled through ordinary PolicyService CRUD."""

from __future__ import annotations

from agentplane_m_egresscredential_crds.works.allegedly.m.agentplane import (
    EgressCredential as ManagedEgressCredential,
    EgressCredentialSpec,
    EgressCredentialSpecForProvider,
    EgressCredentialSpecForProviderSource,
    EgressCredentialSpecForProviderSourceKubernetesServiceAccount,
    EgressCredentialSpecForProviderSourceSecretRef,
)
from cdk8s import ApiObjectMetadata
from cdk8s_plus_34 import ServiceAccount
from constructs import Construct


class EgressCredential(ManagedEgressCredential):
    def __init__(
        self, scope: Construct, id: str, *, metadata: ApiObjectMetadata, definition: EgressCredentialSpecForProvider
    ) -> None:
        super().__init__(scope, id, metadata=metadata, spec=EgressCredentialSpec(for_provider=definition))


class Source:
    """A Kubernetes Secret key in the proxy's credential namespace, or an account to impersonate."""

    @staticmethod
    def secret_ref(*, name: str, key: str) -> EgressCredentialSpecForProviderSource:
        return EgressCredentialSpecForProviderSource(
            secret_ref=EgressCredentialSpecForProviderSourceSecretRef(name=name, key=key)
        )

    @staticmethod
    def kubernetes_service_account(*, service_account: ServiceAccount) -> EgressCredentialSpecForProviderSource:
        namespace = service_account.metadata.namespace
        assert namespace is not None, f"{service_account.name=} has no namespace"
        return EgressCredentialSpecForProviderSource(
            kubernetes_service_account=EgressCredentialSpecForProviderSourceKubernetesServiceAccount(
                namespace=namespace, name=service_account.name
            )
        )
