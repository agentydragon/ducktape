"""The SOPS-managed AIQuota API bearer and its per-consumer copies."""

from __future__ import annotations

from dataclasses import dataclass

from cdk8s import ApiObjectMetadata, App, Chart
from external_secrets_crds.io.external_secrets import (
    ExternalSecretSpecTargetCreationPolicy,
    ExternalSecretSpecTargetDeletionPolicy,
    ExternalSecretSpecTargetTemplate,
    ExternalSecretSpecTargetTemplateMetadata,
)

from cluster.cdk8s.agentplane.egress_credentials import STAGING_CREDENTIALS_NAMESPACE
from cluster.cdk8s.manifest_roots import HAND_WRITTEN_ROOT
from cluster.cdk8s.providers.external_secrets.external_secret import ExternalSecret, SecretStoreRef, remote_data
from cluster.cdk8s.reflector import mirror_annotations
from cluster.cdk8s.secret_ref import SecretKey, SecretRef

NAME = "aiquota"
OUTPUT_DIR = f"{HAND_WRITTEN_ROOT}/aiquota"
NAMESPACE = "cli-proxy-api"  # namespace of the SOPS-managed bearer
BEARER_SECRET_NAME = "aiquota-api-bearer"
BEARER_SECRET_FILE = f"cluster/cdk8s/{BEARER_SECRET_NAME}.sops.yaml"
_BEARER_KEY = "bearer-token"


@dataclass(frozen=True)
class BearerMirror:
    """A reflector-owned copy of the API bearer that only one consumer namespace receives,
    so that namespace never needs access to the broad cli-proxy-api SecretStore."""

    consumer: str
    namespace: str
    description: str

    @property
    def secret_key(self) -> SecretKey:
        """The reflected copy in `namespace`, which a consumer there reads."""
        return SecretRef(namespace=self.namespace, name=f"{BEARER_SECRET_NAME}-{self.consumer}").key(_BEARER_KEY)


# Agentplane egress consumes this Secret; its workload receives only a non-secret placeholder.
AGENTPLANE_STAGING_BEARER = BearerMirror(
    consumer="agentplane-staging",
    namespace=STAGING_CREDENTIALS_NAMESPACE,
    description="Shared AIQuota API bearer mirrored only to agentplane-staging's egress proxy credentials.",
)

BEARER_MIRRORS = (
    # Haku's runtimes outside the egress fence (the Claude Code web home, plain kubectl) read
    # /api/quota/v1/quotas directly with no per-call approval.
    BearerMirror(
        consumer="haku-sandbox",
        namespace="haku-sandbox",
        description="Shared AIQuota API bearer mirrored only to haku-sandbox for Haku's own quota reads.",
    ),
    AGENTPLANE_STAGING_BEARER,
)


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    for mirror in BEARER_MIRRORS:
        ExternalSecret(
            chart,
            f"bearer-{mirror.consumer}",
            metadata=ApiObjectMetadata(name=mirror.secret_key.secret.name, namespace=NAMESPACE),
            refresh_interval="1h",
            secret_store_ref=SecretStoreRef.cluster("kubernetes-cli-proxy-api-secret-store"),
            data=[remote_data(BEARER_SECRET_NAME, _BEARER_KEY)],
            creation_policy=ExternalSecretSpecTargetCreationPolicy.OWNER,
            deletion_policy=ExternalSecretSpecTargetDeletionPolicy.RETAIN,
            template=ExternalSecretSpecTargetTemplate(
                metadata=ExternalSecretSpecTargetTemplateMetadata(
                    annotations={"description": mirror.description, **mirror_annotations([mirror.namespace])}
                )
            ),
        )
    return chart
