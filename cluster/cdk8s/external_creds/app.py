"""Build source-side grants; see README.md for the ownership contract."""

from __future__ import annotations

from dataclasses import dataclass

from cdk8s import ApiObjectMetadata, App, Chart
from cdk8s_plus_34 import Role, RoleBinding, RolePolicyRule, Secret, ServiceAccount

from cluster.cdk8s.manifest_roots import HAND_WRITTEN_ROOT
from cluster.cdk8s.providers.external_secrets.external_secret import SecretStoreRef
from cluster.cdk8s.secret_ref import SecretRef

NAMESPACE = "ducktape-flux"
OUTPUT_DIR = f"{HAND_WRITTEN_ROOT}/external-creds"
_SOURCE_DIR = "cluster/cdk8s/external_creds"
READER_NAME = "external-creds-reader"
STORE_NAME = "kubernetes-external-creds-secret-store"
STORE = SecretStoreRef.cluster(STORE_NAME)
TANA_PAT = SecretRef(namespace=NAMESPACE, name="tana-agentydragon-gmail-com-account-pat").key("token")


@dataclass(frozen=True)
class ApprovedConsumer:
    """An approved reader namespace, with an override for existing nonstandard RoleBinding names."""

    namespace: str
    binding_name: str | None = None


@dataclass(frozen=True)
class Credential:
    """Non-secret metadata needed to render a credential's source-side grant."""

    secret_file: str
    secret_name: str
    consumers: tuple[ApprovedConsumer, ...] = ()


# This roster is the authorization boundary: each consumer is an explicit approval.
# Analysis AI has a source Secret but no consumer grant yet.
CREDENTIALS = (
    Credential(secret_file="analysis-ai.sops.yaml", secret_name="analysis-ai-api-key"),
    Credential(
        secret_file="ankiweb-credentials.sops.yaml",
        secret_name="ankiweb-credentials",
        consumers=(ApprovedConsumer("haku-sandbox"),),
    ),
    Credential(
        secret_file="anthropic-haku.sops.yaml",
        secret_name="llm-anthropic-haku",
        consumers=(
            ApprovedConsumer("litellm"),
            ApprovedConsumer("flux-system", binding_name="llm-anthropic-haku-flux-reader"),
        ),
    ),
    Credential(
        secret_file="aws-route53-cert-manager.sops.yaml",
        secret_name="aws-route53-cert-manager-credentials",
        consumers=(ApprovedConsumer("cert-manager"),),
    ),
    Credential(
        secret_file="aws-route53-dns-automation.sops.yaml",
        secret_name="aws-route53-dns-automation-credentials",
        consumers=(ApprovedConsumer("flux-system"),),
    ),
    Credential(
        secret_file="aws-route53-external-dns.sops.yaml",
        secret_name="aws-route53-external-dns-credentials",
        consumers=(ApprovedConsumer("external-dns"),),
    ),
    Credential(
        secret_file="brave-search-api-key.sops.yaml",
        secret_name="brave-search-api-key",
        consumers=(ApprovedConsumer("agentplane-staging-egress-credentials"),),
    ),
    Credential(
        secret_file="ovh-billing-credentials.sops.yaml",
        secret_name="ovh-billing-credentials",
        consumers=(ApprovedConsumer("agentplane-staging"),),
    ),
    Credential(
        secret_file="coinbase-api-credentials.sops.yaml",
        secret_name="coinbase-api-credentials",
        consumers=(
            ApprovedConsumer("haku-sandbox"),
            ApprovedConsumer("agentplane-staging"),
            ApprovedConsumer("plaid-mcp"),
        ),
    ),
    Credential(
        secret_file="buildbuddy-api-key.sops.yaml",
        secret_name="buildbuddy-api-key",
        consumers=(
            ApprovedConsumer("claude-sandbox"),
            ApprovedConsumer("agentplane-staging"),
            ApprovedConsumer("flux-system"),
            ApprovedConsumer("agentplane-staging-egress-credentials"),
        ),
    ),
    Credential(
        secret_file="gaffer-repo-fetch-pat.sops.yaml",
        secret_name="gaffer-repo-fetch-pat",
        consumers=(ApprovedConsumer("flux-system"),),
    ),
    Credential(secret_file="gemini.sops.yaml", secret_name="llm-gemini", consumers=(ApprovedConsumer("litellm"),)),
    Credential(
        secret_file="github-agentydragon-agent.sops.yaml",
        secret_name="github-agentydragon-agent",
        consumers=(
            ApprovedConsumer("haku-console"),
            ApprovedConsumer("monitoring"),
            ApprovedConsumer("agentplane-staging-egress-credentials"),
        ),
    ),
    Credential(
        secret_file="github-agentydragon-2.sops.yaml",
        secret_name="github-agentydragon-2",
        consumers=(
            ApprovedConsumer("flux-system"),
            ApprovedConsumer("agents-infra"),
            ApprovedConsumer("nix-cache"),
            ApprovedConsumer("monitoring"),
        ),
    ),
    Credential(
        secret_file="github-agentydragon.sops.yaml",
        secret_name="github-agentydragon",
        consumers=(
            ApprovedConsumer("flux-system"),
            ApprovedConsumer("agents-infra"),
            ApprovedConsumer("nix-cache"),
            ApprovedConsumer("monitoring"),
        ),
    ),
    Credential(secret_file="groq.sops.yaml", secret_name="llm-groq", consumers=(ApprovedConsumer("litellm"),)),
    Credential(secret_file="mistral.sops.yaml", secret_name="llm-mistral", consumers=(ApprovedConsumer("litellm"),)),
    Credential(secret_file="openai.sops.yaml", secret_name="llm-openai", consumers=(ApprovedConsumer("litellm"),)),
    Credential(secret_file="openai-alt.sops.yaml", secret_name="llm-openai-alt"),
    Credential(secret_file="sfpl-credentials.sops.yaml", secret_name="sfpl-credentials"),
    Credential(
        secret_file=f"{TANA_PAT.secret.name}.sops.yaml",
        secret_name=TANA_PAT.secret.name,
        consumers=(ApprovedConsumer("agentplane-staging"), ApprovedConsumer("tana-mcp")),
    ),
)
SOURCE_FILES = (
    *(f"{_SOURCE_DIR}/{credential.secret_file}" for credential in CREDENTIALS),
    f"{_SOURCE_DIR}/postscanmail-namespace.yaml",
    f"{_SOURCE_DIR}/postscanmail-api-key.sops.yaml",
)


def chart(app: App) -> Chart:
    """Build exact-name, get-only credential reader Roles and RoleBindings in one chart."""
    chart = Chart(app, "external-creds", disable_resource_name_hashes=True)
    for credential in CREDENTIALS:
        if credential.consumers:
            role = Role(
                chart,
                f"role-{credential.secret_name}",
                metadata=ApiObjectMetadata(name=f"{credential.secret_name}-reader", namespace=NAMESPACE),
                rules=[
                    RolePolicyRule(
                        resources=[
                            Secret.from_secret_name(
                                chart, f"secret-{credential.secret_name}-reader", credential.secret_name
                            )
                        ],
                        verbs=["get"],
                    )
                ],
            )
            for index, consumer in enumerate(credential.consumers):
                RoleBinding(
                    chart,
                    f"binding-{credential.secret_name}-{index}",
                    metadata=ApiObjectMetadata(
                        name=consumer.binding_name or f"{credential.secret_name}-{consumer.namespace}-reader",
                        namespace=NAMESPACE,
                    ),
                    role=role,
                ).add_subjects(
                    ServiceAccount.from_service_account_name(
                        chart,
                        f"service-account-ref-{credential.secret_name}-{index}",
                        READER_NAME,
                        namespace_name=consumer.namespace,
                    )
                )
    return chart
