"""Build source-side grants; see external_creds.md for the ownership contract."""

from __future__ import annotations

from dataclasses import dataclass

from cdk8s import ApiObjectMetadata, App, Chart
from cdk8s_plus_34 import Role, RoleBinding, RolePolicyRule, Secret, ServiceAccount

from cluster.cdk8s.manifest_roots import HAND_WRITTEN_ROOT
from cluster.cdk8s.providers.external_secrets.external_secret import SecretStoreRef
from cluster.cdk8s.secret_ref import SecretRef

NAMESPACE = "ducktape-flux"
OUTPUT_DIR = f"{HAND_WRITTEN_ROOT}/external-creds"
_READER_SERVICE_ACCOUNT = "external-creds-reader"
STORE = SecretStoreRef.cluster("kubernetes-external-creds-secret-store")
TANA_PAT = SecretRef(namespace=NAMESPACE, name="tana-agentydragon-gmail-com-account-pat").key("token")


@dataclass(frozen=True)
class ApprovedConsumer:
    """One explicitly approved ServiceAccount and its stable RoleBinding name."""

    namespace: str
    binding_name: str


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
        consumers=(ApprovedConsumer("haku-sandbox", "ankiweb-credentials-haku-sandbox-reader"),),
    ),
    Credential(
        secret_file="anthropic-haku.sops.yaml",
        secret_name="llm-anthropic-haku",
        consumers=(
            ApprovedConsumer("litellm", "llm-anthropic-haku-litellm-reader"),
            ApprovedConsumer("flux-system", "llm-anthropic-haku-flux-reader"),
        ),
    ),
    Credential(
        secret_file="aws-route53-cert-manager.sops.yaml",
        secret_name="aws-route53-cert-manager-credentials",
        consumers=(ApprovedConsumer("cert-manager", "aws-route53-cert-manager-credentials-cert-manager-reader"),),
    ),
    Credential(
        secret_file="aws-route53-dns-automation.sops.yaml",
        secret_name="aws-route53-dns-automation-credentials",
        consumers=(ApprovedConsumer("flux-system", "aws-route53-dns-automation-credentials-flux-system-reader"),),
    ),
    Credential(
        secret_file="aws-route53-external-dns.sops.yaml",
        secret_name="aws-route53-external-dns-credentials",
        consumers=(ApprovedConsumer("external-dns", "aws-route53-external-dns-credentials-external-dns-reader"),),
    ),
    Credential(
        secret_file="brave-search-api-key.sops.yaml",
        secret_name="brave-search-api-key",
        consumers=(
            ApprovedConsumer(
                "agentplane-staging-egress-credentials",
                "brave-search-api-key-agentplane-staging-egress-credentials-reader",
            ),
        ),
    ),
    Credential(
        secret_file="ovh-billing-credentials.sops.yaml",
        secret_name="ovh-billing-credentials",
        consumers=(ApprovedConsumer("agentplane-staging", "ovh-billing-credentials-agentplane-staging-reader"),),
    ),
    Credential(
        secret_file="coinbase-api-credentials.sops.yaml",
        secret_name="coinbase-api-credentials",
        consumers=(
            ApprovedConsumer("haku-sandbox", "coinbase-api-credentials-haku-sandbox-reader"),
            ApprovedConsumer("agentplane-staging", "coinbase-api-credentials-agentplane-staging-reader"),
            ApprovedConsumer("plaid-mcp", "coinbase-api-credentials-plaid-mcp-reader"),
        ),
    ),
    Credential(
        secret_file="buildbuddy-api-key.sops.yaml",
        secret_name="buildbuddy-api-key",
        consumers=(
            ApprovedConsumer("claude-sandbox", "buildbuddy-api-key-claude-sandbox-reader"),
            ApprovedConsumer("agentplane-staging", "buildbuddy-api-key-agentplane-staging-reader"),
            ApprovedConsumer("flux-system", "buildbuddy-api-key-flux-system-reader"),
            ApprovedConsumer(
                "agentplane-staging-egress-credentials",
                "buildbuddy-api-key-agentplane-staging-egress-credentials-reader",
            ),
        ),
    ),
    Credential(
        secret_file="gaffer-repo-fetch-pat.sops.yaml",
        secret_name="gaffer-repo-fetch-pat",
        consumers=(ApprovedConsumer("flux-system", "gaffer-repo-fetch-pat-flux-system-reader"),),
    ),
    Credential(
        secret_file="gemini.sops.yaml",
        secret_name="llm-gemini",
        consumers=(ApprovedConsumer("litellm", "llm-gemini-litellm-reader"),),
    ),
    Credential(
        secret_file="github-agentydragon-agent.sops.yaml",
        secret_name="github-agentydragon-agent",
        consumers=(
            ApprovedConsumer("haku-console", "github-agentydragon-agent-haku-console-reader"),
            ApprovedConsumer("monitoring", "github-agentydragon-agent-monitoring-reader"),
            ApprovedConsumer(
                "agentplane-staging-egress-credentials",
                "github-agentydragon-agent-agentplane-staging-egress-credentials-reader",
            ),
        ),
    ),
    Credential(
        secret_file="github-agentydragon-2.sops.yaml",
        secret_name="github-agentydragon-2",
        consumers=(
            ApprovedConsumer("flux-system", "github-agentydragon-2-flux-system-reader"),
            ApprovedConsumer("agents-infra", "github-agentydragon-2-agents-infra-reader"),
            ApprovedConsumer("nix-cache", "github-agentydragon-2-nix-cache-reader"),
            ApprovedConsumer("monitoring", "github-agentydragon-2-monitoring-reader"),
        ),
    ),
    Credential(
        secret_file="github-agentydragon.sops.yaml",
        secret_name="github-agentydragon",
        consumers=(
            ApprovedConsumer("flux-system", "github-agentydragon-flux-system-reader"),
            ApprovedConsumer("agents-infra", "github-agentydragon-agents-infra-reader"),
            ApprovedConsumer("nix-cache", "github-agentydragon-nix-cache-reader"),
            ApprovedConsumer("monitoring", "github-agentydragon-monitoring-reader"),
        ),
    ),
    Credential(
        secret_file="groq.sops.yaml",
        secret_name="llm-groq",
        consumers=(ApprovedConsumer("litellm", "llm-groq-litellm-reader"),),
    ),
    Credential(
        secret_file="mistral.sops.yaml",
        secret_name="llm-mistral",
        consumers=(ApprovedConsumer("litellm", "llm-mistral-litellm-reader"),),
    ),
    Credential(
        secret_file="openai.sops.yaml",
        secret_name="llm-openai",
        consumers=(ApprovedConsumer("litellm", "llm-openai-litellm-reader"),),
    ),
    Credential(
        secret_file="openclaw-telegram-bot-token.sops.yaml",
        secret_name="openclaw-telegram-bot-token",
        consumers=(ApprovedConsumer("claude-sandbox", "openclaw-telegram-bot-token-claude-sandbox-reader"),),
    ),
    Credential(secret_file="sfpl-credentials.sops.yaml", secret_name="sfpl-credentials"),
    Credential(
        secret_file=f"{TANA_PAT.secret.name}.sops.yaml",
        secret_name=TANA_PAT.secret.name,
        consumers=(
            ApprovedConsumer("agentplane-staging", "tana-agentydragon-gmail-com-account-pat-agentplane-staging-reader"),
            ApprovedConsumer("tana-mcp", "tana-agentydragon-gmail-com-account-pat-tana-mcp-reader"),
        ),
    ),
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
                    metadata=ApiObjectMetadata(name=consumer.binding_name, namespace=NAMESPACE),
                    role=role,
                ).add_subjects(
                    ServiceAccount.from_service_account_name(
                        chart,
                        f"service-account-ref-{credential.secret_name}-{index}",
                        _READER_SERVICE_ACCOUNT,
                        namespace_name=consumer.namespace,
                    )
                )
    return chart
