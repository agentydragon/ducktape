"""The personal dashboard and its quota and spend runtime configuration."""

from __future__ import annotations

import tomli_w
from cdk8s import ApiObjectMetadata, App, Chart
from cdk8s_plus_34 import ConfigMap, ServiceAccount, k8s
from external_secrets_crds.io.external_secrets import (
    ExternalSecretSpecTargetCreationPolicy,
    ExternalSecretSpecTargetDeletionPolicy,
)
from prometheus_operator_crds.com.coreos.monitoring import ServiceMonitor

from cluster.cdk8s import aiquota, attendant, cilium, namespaces, public_web_pki
from cluster.cdk8s.agentplane.egress_credentials import STAGING_CREDENTIALS_NAMESPACE
from cluster.cdk8s.cli_proxy_api import cli_proxy_api
from cluster.cdk8s.clickhouse import client as clickhouse
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.dashboard.endpoint import HOST, NAME, SERVICE, SPEND_READ_BEARER
from cluster.cdk8s.external_creds import app as external_creds
from cluster.cdk8s.external_secrets.minted_secret import mint_bearer_secret
from cluster.cdk8s.flux import ConfigMapArgs
from cluster.cdk8s.gateway import https_route
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.plaid_mcp import db
from cluster.cdk8s.plaid_mcp.finance_config import FINANCE_CONFIG_READER, POLICY_SOURCE
from cluster.cdk8s.plaid_mcp.secret_copy import copy_secret
from cluster.cdk8s.pod_policy import harden
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, IngressRule, NetworkPolicy
from cluster.cdk8s.providers.external_secrets.external_secret import ExternalSecret, remote_data
from cluster.cdk8s.providers.prometheus_operator.service_monitor import Endpoint
from cluster.cdk8s.reflector import mirror_annotations
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.vpa_policy import ContainerPolicy
from dashboard.aiquota.config import (
    AnthropicPlatformSettings,
    ClaudeSettings,
    CLIProxyAPISettings,
    CodexSettings,
    Config,
    OpenAIPlatformAccountSettings,
    OpenAIPlatformSettings,
    ZaiSettings,
)
from dashboard.server.settings import DashboardSettings, QuotaSettings
from util.settings_contract import checked_value, env_name

NAMESPACE = SERVICE.pods.namespace
_SPEND_CONFIG_MAP = "dashboard-spend-config"
_POLICY = SecretRef(namespace=NAMESPACE, name=POLICY_SOURCE.name)
_WEB_OIDC_CREDENTIALS = SecretRef(namespace=NAMESPACE, name="dashboard-web-oidc-config")
_COINBASE_CREDENTIALS_NAME = "coinbase-api-credentials"
_COINBASE_CREDENTIALS = SecretRef(namespace=NAMESPACE, name=_COINBASE_CREDENTIALS_NAME)

_SPEND_CONFIG_PATH = DashboardSettings.model_fields["config_path"].default
_DESKTOP_CLIENT_ID = "dashboard-desktop"
_DESKTOP_OIDC_ISSUER = f"https://auth.allegedly.works/application/o/{_DESKTOP_CLIENT_ID}/"
_WEB_OIDC_ISSUER = "https://auth.allegedly.works/application/o/dashboard-web/"
_SPEND_CONFIG = {
    env_name(DashboardSettings, "config_path"): str(_SPEND_CONFIG_PATH),
    env_name(DashboardSettings, "api_oidc_issuer"): _DESKTOP_OIDC_ISSUER,
    env_name(DashboardSettings, "api_oidc_client_id"): _DESKTOP_CLIENT_ID,
    env_name(DashboardSettings, "api_oidc_discovered_issuer"): _DESKTOP_OIDC_ISSUER,
    env_name(DashboardSettings, "api_oidc_jwks_uri"): f"{_DESKTOP_OIDC_ISSUER}jwks/",
    env_name(DashboardSettings, "web_oidc_issuer"): _WEB_OIDC_ISSUER,
    env_name(DashboardSettings, "web_oidc_public_base_url"): f"https://{HOST}",
}

_QUOTA_CONFIG_PATH = QuotaSettings.model_fields["config_path"].default
_QUOTA_BEARER = SecretRef(namespace=NAMESPACE, name=aiquota.BEARER_SECRET_NAME).key("bearer-token")
_QUOTA_API_MANAGEMENT = SecretRef(namespace=NAMESPACE, name=cli_proxy_api.MANAGEMENT_PASSWORD.secret.name).key(
    cli_proxy_api.MANAGEMENT_PASSWORD.key
)
_CLICKHOUSE = SecretRef(namespace=NAMESPACE, name=clickhouse.AIQUOTA_INGEST_CREDENTIALS)
_ATTENDANT_BILLING_TOKEN = SecretRef(namespace=NAMESPACE, name=attendant.BILLING_SECRET).key("token")
_QUOTA_CONFIG = Config(
    cli_proxy_api=CLIProxyAPISettings(url=f"{cli_proxy_api.SERVICE.url}/v0/management"),
    claude=ClaudeSettings(enabled=True),
    codex=CodexSettings(enabled=True),
    openai_platform=OpenAIPlatformSettings(
        enabled=True,
        accounts={
            "openai": OpenAIPlatformAccountSettings(url=f"{attendant.BILLING.url}/proxy/openai", label="Main"),
            "openai-alt": OpenAIPlatformAccountSettings(url=f"{attendant.BILLING.url}/proxy/openai-alt", label="Alt"),
        },
    ),
    anthropic_platform=AnthropicPlatformSettings(enabled=True, url=f"{attendant.BILLING.url}/proxy/anthropic"),
    zai=ZaiSettings(enabled=False),
)
QUOTA_CONFIG = ConfigMapArgs(
    name="dashboard-quota-config",
    namespace=NAMESPACE,
    data={_QUOTA_CONFIG_PATH.name: tomli_w.dumps(_QUOTA_CONFIG.model_dump(mode="json", exclude_unset=True))},
)


def _quota_env() -> list[k8s.EnvVar]:
    return [
        _QUOTA_BEARER.env_var(env_name(QuotaSettings, "api_bearer_token")),
        _QUOTA_API_MANAGEMENT.env_var(env_name(QuotaSettings, "cli_proxy_api_key")),
        _ATTENDANT_BILLING_TOKEN.env_var(env_name(QuotaSettings, "openai_platform_token"), optional=True),
        _ATTENDANT_BILLING_TOKEN.env_var(env_name(QuotaSettings, "anthropic_platform_token"), optional=True),
        k8s.EnvVar(name=env_name(QuotaSettings, "clickhouse_url"), value=clickhouse.HTTP.url),
        k8s.EnvVar(name=env_name(QuotaSettings, "clickhouse_database"), value="aiquota"),
        _CLICKHOUSE.key("username").env_var(env_name(QuotaSettings, "clickhouse_username")),
        _CLICKHOUSE.key(clickhouse.PASSWORD_KEY).env_var(env_name(QuotaSettings, "clickhouse_password")),
        k8s.EnvVar(
            name=env_name(QuotaSettings, "poll_interval_seconds"),
            value=str(checked_value(QuotaSettings, "poll_interval_seconds", 300)),
        ),
        # History endpoints restate the same months, so hourly is enough to watch the current day accrue.
        k8s.EnvVar(
            name=env_name(QuotaSettings, "history_interval_seconds"),
            value=str(checked_value(QuotaSettings, "history_interval_seconds", 3600)),
        ),
    ]


def _coinbase_credentials(chart: Chart) -> None:
    ServiceAccount(
        chart,
        external_creds.READER_NAME,
        metadata=ApiObjectMetadata(name=external_creds.READER_NAME, namespace=NAMESPACE),
        automount_token=False,
    )
    ExternalSecret(
        chart,
        "coinbase-credentials-external-secret",
        metadata=ApiObjectMetadata(name=_COINBASE_CREDENTIALS_NAME, namespace=NAMESPACE),
        refresh_interval="1h",
        secret_store_ref=external_creds.STORE,
        data=[
            remote_data(_COINBASE_CREDENTIALS_NAME, "api_key"),
            remote_data(_COINBASE_CREDENTIALS_NAME, "api_secret"),
        ],
        creation_policy=ExternalSecretSpecTargetCreationPolicy.OWNER,
        deletion_policy=ExternalSecretSpecTargetDeletionPolicy.RETAIN,
    )


def _deployment(chart: Chart) -> None:
    port = k8s.IntOrString.from_number(SERVICE.pod_port)
    health = k8s.HttpGetAction(path="/healthz", port=port)
    ready = k8s.HttpGetAction(path="/readyz", port=port)
    k8s.KubeServiceAccount(
        chart,
        "service-account",
        metadata=k8s.ObjectMeta(name=NAME, namespace=NAMESPACE),
        automount_service_account_token=False,
    )
    deployment = k8s.KubeDeployment(
        chart,
        "deployment",
        metadata=k8s.ObjectMeta(
            name=NAME,
            namespace=NAMESPACE,
            labels=SERVICE.pods.selector,
            annotations={
                **namespaces.initial_request_annotations(
                    # Peak 30-day working set was 338Mi.
                    ContainerPolicy.cpu_and_memory_requests_only(NAME, memory_floor="448Mi")
                ),
                "description": ("Personal dashboard for AI subscription quotas and the configured card spend view."),
            },
        ),
        spec=k8s.DeploymentSpec(
            replicas=1,
            # Only one process should poll providers and persist quota observations.
            strategy=k8s.DeploymentStrategy(type="Recreate"),
            selector=k8s.LabelSelector(match_labels=SERVICE.pods.selector),
            template=k8s.PodTemplateSpec(
                metadata=k8s.ObjectMeta(labels=SERVICE.pods.selector),
                spec=k8s.PodSpec(
                    service_account_name=NAME,
                    automount_service_account_token=False,
                    image_pull_secrets=[k8s.LocalObjectReference(name=image_automation.GITLAB_PULL_SECRET)],
                    volumes=[
                        k8s.Volume(name="spend-config", secret=k8s.SecretVolumeSource(secret_name=_POLICY.name)),
                        k8s.Volume(name="quota-config", config_map=k8s.ConfigMapVolumeSource(name=QUOTA_CONFIG.name)),
                        public_web_pki.VOLUME,
                    ],
                    containers=[
                        k8s.Container(
                            name=NAME,
                            image=f"{image_automation.GITLAB_REGISTRY}/plaid-spend:unset",
                            image_pull_policy="Always",
                            security_context=k8s.SecurityContext(
                                run_as_user=1000, run_as_group=1000, run_as_non_root=True
                            ),
                            ports=[SERVICE.k8s_container_port()],
                            env=[
                                *(
                                    k8s.EnvVar(
                                        name=key,
                                        value_from=k8s.EnvVarSource(
                                            config_map_key_ref=k8s.ConfigMapKeySelector(name=_SPEND_CONFIG_MAP, key=key)
                                        ),
                                    )
                                    for key in _SPEND_CONFIG
                                ),
                                _WEB_OIDC_CREDENTIALS.key("client_id").env_var(
                                    env_name(DashboardSettings, "web_oidc_client_id")
                                ),
                                _WEB_OIDC_CREDENTIALS.key("client_secret").env_var(
                                    env_name(DashboardSettings, "web_oidc_client_secret")
                                ),
                                _WEB_OIDC_CREDENTIALS.key("session_secret").env_var(
                                    env_name(DashboardSettings, "web_oidc_session_secret")
                                ),
                                db.SPEND.key("DATABASE_URL").env_var(env_name(DashboardSettings, "database_url")),
                                SPEND_READ_BEARER.env_var(
                                    env_name(DashboardSettings, "view_bearer_token"), optional=True
                                ),
                                *_quota_env(),
                                # OIDC discovery runs on httpx2, which verifies against the system trust store.
                                public_web_pki.SSL_CERT_FILE,
                                _COINBASE_CREDENTIALS.key("api_key").env_var(
                                    env_name(DashboardSettings, "coinbase", "api_key"), optional=True
                                ),
                                _COINBASE_CREDENTIALS.key("api_secret").env_var(
                                    env_name(DashboardSettings, "coinbase", "api_secret"), optional=True
                                ),
                            ],
                            volume_mounts=[
                                k8s.VolumeMount(
                                    name="spend-config", mount_path=str(_SPEND_CONFIG_PATH.parent), read_only=True
                                ),
                                k8s.VolumeMount(
                                    name="quota-config", mount_path=str(_QUOTA_CONFIG_PATH.parent), read_only=True
                                ),
                                public_web_pki.VOLUME_MOUNT,
                            ],
                            resources=container_resources(
                                cpu="75m", memory="192Mi", cpu_limit="750m", memory_limit="768Mi"
                            ),
                            readiness_probe=k8s.Probe(http_get=ready, initial_delay_seconds=5, period_seconds=10),
                            liveness_probe=k8s.Probe(http_get=health, initial_delay_seconds=20, period_seconds=20),
                        )
                    ],
                ),
            ),
        ),
    )
    harden(deployment)


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    ConfigMap(
        chart,
        "spend-config",
        metadata=ApiObjectMetadata(name=_SPEND_CONFIG_MAP, namespace=NAMESPACE),
        data=_SPEND_CONFIG,
    )
    k8s.KubeRole(
        chart,
        "finance-config-reader",
        metadata=k8s.ObjectMeta(name=FINANCE_CONFIG_READER, namespace=NAMESPACE),
        rules=[k8s.PolicyRule(api_groups=[""], resources=["secrets"], resource_names=[_POLICY.name], verbs=["get"])],
    )
    copy_secret(chart, "dashboard-web-oidc", source_namespace="authentik", target=_WEB_OIDC_CREDENTIALS)
    copy_secret(chart, "dashboard-quota-bearer", source_namespace=aiquota.NAMESPACE, target=_QUOTA_BEARER.secret)
    copy_secret(
        chart,
        "dashboard-cli-proxy-api-management",
        source_namespace=cli_proxy_api.NAMESPACE,
        target=_QUOTA_API_MANAGEMENT.secret,
    )
    copy_secret(chart, "dashboard-clickhouse-quota-ingest", source_namespace=clickhouse.NAMESPACE, target=_CLICKHOUSE)
    # Only the staging egress proxy can present this bearer. No preset binds the spending policy.
    mint_bearer_secret(
        chart,
        "spend-read-bearer",
        target=SPEND_READ_BEARER,
        creation_policy=ExternalSecretSpecTargetCreationPolicy.OWNER,
        deletion_policy=ExternalSecretSpecTargetDeletionPolicy.RETAIN,
        immutable=True,
        target_annotations=mirror_annotations([STAGING_CREDENTIALS_NAMESPACE]),
    )
    copy_secret(chart, _POLICY.name, source_namespace=POLICY_SOURCE.namespace, target=_POLICY)
    _coinbase_credentials(chart)
    _deployment(chart)
    k8s.KubeService(
        chart,
        "service",
        metadata=k8s.ObjectMeta(name=SERVICE.name, namespace=NAMESPACE, labels=SERVICE.labels),
        spec=k8s.ServiceSpec(selector=SERVICE.pods.selector, ports=[SERVICE.k8s_service_port()], type="ClusterIP"),
    )
    https_route(
        chart,
        "public-route",
        metadata=ApiObjectMetadata(
            name=NAME,
            namespace=NAMESPACE,
            annotations={"description": "Personal dashboard browser login and scoped desktop and agent APIs."},
        ),
        hostnames=[HOST],
        backend=SERVICE,
        listener=None,
    )
    ServiceMonitor(
        chart,
        "servicemonitor",
        metadata=ApiObjectMetadata(name=NAME, namespace=NAMESPACE),
        spec=SERVICE.service_monitor_spec(Endpoint.plain(port=SERVICE.port.name, scrape_timeout="15s")),
    )
    NetworkPolicy(
        chart,
        "ingress-policy",
        metadata=ApiObjectMetadata(name=NAME, namespace=NAMESPACE),
        endpoint_selector=SERVICE.pods.selector,
        ingress=[
            IngressRule.from_gateway(SERVICE.pod_port),
            cilium.AGENTPLANE_STAGING_PROXY.admit(SERVICE.pod_port),
            cilium.SCRAPERS.admit(SERVICE.pod_port),
        ],
        egress=[
            cilium.dns_egress(resolves=["*"]),
            db.POSTGRES.rw.egress(),
            cli_proxy_api.SERVICE.egress(),
            attendant.BILLING.egress(),
            clickhouse.HTTP.egress(),
            cilium.egress_via_gateway("auth.allegedly.works"),
            EgressRule.to_fqdns("api.coinbase.com"),
        ],
    )
    return chart
