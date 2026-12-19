"""Point the Attic Crossplane provider at the Attic server.

No `Cache` objects exist yet: the live caches are created by the bootstrap Job
(`attic.py`) until an operator adopts them.
"""

from attic_providerconfig_crds.works.allegedly.m.attic import (
    ProviderConfig,
    ProviderConfigSpec,
    ProviderConfigSpecCredentials,
    ProviderConfigSpecCredentialsSecretRef,
)
from cdk8s import ApiObjectMetadata, App, Chart

from cluster.cdk8s.flux import Kustomization, RenderedDirectory, flux_kustomization, flux_kustomization_depends_on_many
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.nix_cache import attic

NAME = "attic-crossplane"
OUTPUT_DIR = f"{GENERATED_ROOT}/{NAME}"
# The candidate Service in front of the Attic server pods (`attic.py`), which the cache bootstrap Job also uses.
_SERVER_URL = f"http://attic-next.{attic.NAMESPACE}.svc.cluster.local:8080"
# Holds the server's HS256 signing secret as base64 (`ATTIC_SERVER_TOKEN_HS256_SECRET_BASE64`), the
# same Secret the server reads.
_SIGNING_SECRET = "attic-jwt-token"
_SIGNING_KEY = "jwt-token"


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    ProviderConfig(
        chart,
        "provider-config",
        metadata=ApiObjectMetadata(name="default", namespace=attic.NAMESPACE),
        spec=ProviderConfigSpec(
            server_url=_SERVER_URL,
            credentials=ProviderConfigSpecCredentials(
                source="Secret",
                secret_ref=ProviderConfigSpecCredentialsSecretRef(
                    name=_SIGNING_SECRET, namespace=attic.NAMESPACE, key=_SIGNING_KEY
                ),
            ),
        ),
    )
    return chart


def resources(
    chart: Chart, directory: RenderedDirectory, provider: Kustomization, nix_cache: Kustomization
) -> Kustomization:
    return flux_kustomization(
        chart,
        NAME,
        directory,
        wait=False,
        depends_on=flux_kustomization_depends_on_many(provider, nix_cache),
        description="Configure the Attic Crossplane provider for the Attic server.",
    )
