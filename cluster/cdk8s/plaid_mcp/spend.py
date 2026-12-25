"""The separate plaid-spend API and its Flux-managed private card policy."""

from __future__ import annotations

from cdk8s import ApiObjectMetadata, App, Chart
from cdk8s_plus_34 import ConfigMap, ServiceAccount, k8s
from external_secrets_crds.io.external_secrets import (
    ExternalSecretSpecTargetCreationPolicy,
    ExternalSecretSpecTargetDeletionPolicy,
)

from cluster.cdk8s import cilium, external_creds, namespaces, public_web_pki
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.gateway import https_route
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.plaid_mcp import db
from cluster.cdk8s.plaid_mcp.secret_copy import copy_secret
from cluster.cdk8s.pod_policy import harden
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, IngressRule, NetworkPolicy
from cluster.cdk8s.providers.external_secrets.external_secret import ExternalSecret, remote_data
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.service_ref import Port, ServiceRef
from cluster.cdk8s.vpa_policy import ContainerPolicy
from finance.plaid.spend.settings import SpendSettings
from util.settings_contract import env_name

NAMESPACE = db.NAMESPACE
_NAME = "plaid-spend"
_CPU_REQUEST = "50m"
_MEMORY_LIMIT = "512Mi"
_HOST = "plaid-spend.allegedly.works"
_CONFIG_MAP = "plaid-spend-config"
POLICY_SOURCE = SecretRef(namespace="finance-spend-config", name="plaid-spend-policy")
_POLICY = SecretRef(namespace=NAMESPACE, name=POLICY_SOURCE.name)
FINANCE_CONFIG_READER = "plaid-spend-finance-config-reader"
_WEB_OIDC_CREDENTIALS = SecretRef(namespace=NAMESPACE, name="plaid-spend-web-oidc-config")
_COINBASE_CREDENTIALS_NAME = "coinbase-api-credentials"
_COINBASE_CREDENTIALS = SecretRef(namespace=NAMESPACE, name=_COINBASE_CREDENTIALS_NAME)
_DB = db.SPEND
_CONFIG_PATH = SpendSettings.model_fields["config_path"].default
_DESKTOP_OIDC_ISSUER = "https://auth.allegedly.works/application/o/plaid-spend-desktop/"
_DESKTOP_CLIENT_ID = "plaid-spend-desktop"
_WEB_OIDC_ISSUER = "https://auth.allegedly.works/application/o/plaid-spend-web/"
_WEB_PUBLIC_BASE_URL = f"https://{_HOST}"
_WEB = ServiceRef.for_app(namespace=NAMESPACE, name=_NAME, port=Port(name="http", number=8080))
_CONFIG = {
    env_name(SpendSettings, "config_path"): str(_CONFIG_PATH),
    "PLAID_SPEND_API_OIDC_ISSUER": _DESKTOP_OIDC_ISSUER,
    "PLAID_SPEND_API_OIDC_CLIENT_ID": _DESKTOP_CLIENT_ID,
    "PLAID_SPEND_API_OIDC_DISCOVERED_ISSUER": _DESKTOP_OIDC_ISSUER,
    "PLAID_SPEND_API_OIDC_JWKS_URI": f"{_DESKTOP_OIDC_ISSUER}jwks/",
    env_name(SpendSettings, "web_oidc_issuer"): _WEB_OIDC_ISSUER,
    env_name(SpendSettings, "web_oidc_public_base_url"): _WEB_PUBLIC_BASE_URL,
}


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
    health = k8s.HttpGetAction(path="/healthz", port=k8s.IntOrString.from_number(_WEB.pod_port))
    k8s.KubeServiceAccount(
        chart,
        "service-account",
        metadata=k8s.ObjectMeta(name=_NAME, namespace=NAMESPACE),
        automount_service_account_token=False,
    )
    deployment = k8s.KubeDeployment(
        chart,
        "deployment",
        metadata=k8s.ObjectMeta(
            name=_NAME,
            namespace=NAMESPACE,
            labels=_WEB.pods.selector,
            annotations={
                **namespaces.initial_request_annotations(
                    # Peak 30-day working set was 338Mi.
                    ContainerPolicy.cpu_and_memory_requests_only("plaid-spend", memory_floor="384Mi")
                ),
                "description": (
                    "Plaid Spend serves its Authentik-protected browser UI and desktop API from the same"
                    " configured card view and subscribes to committed plaid_spend_changed invalidations."
                ),
            },
        ),
        spec=k8s.DeploymentSpec(
            replicas=1,
            selector=k8s.LabelSelector(match_labels=_WEB.pods.selector),
            template=k8s.PodTemplateSpec(
                metadata=k8s.ObjectMeta(labels=_WEB.pods.selector),
                spec=k8s.PodSpec(
                    service_account_name=_NAME,
                    automount_service_account_token=False,
                    image_pull_secrets=[k8s.LocalObjectReference(name=image_automation.GITLAB_PULL_SECRET)],
                    volumes=[
                        k8s.Volume(name="config", secret=k8s.SecretVolumeSource(secret_name=_POLICY.name)),
                        public_web_pki.VOLUME,
                    ],
                    containers=[
                        k8s.Container(
                            name=_NAME,
                            image=f"{image_automation.GITLAB_REGISTRY}/plaid-spend:unset",
                            image_pull_policy="Always",
                            security_context=k8s.SecurityContext(
                                run_as_user=1000, run_as_group=1000, run_as_non_root=True
                            ),
                            ports=[_WEB.k8s_container_port()],
                            env=[
                                *(
                                    k8s.EnvVar(
                                        name=key,
                                        value_from=k8s.EnvVarSource(
                                            config_map_key_ref=k8s.ConfigMapKeySelector(name=_CONFIG_MAP, key=key)
                                        ),
                                    )
                                    for key in _CONFIG
                                ),
                                _WEB_OIDC_CREDENTIALS.key("client_id").env_var(
                                    env_name(SpendSettings, "web_oidc_client_id")
                                ),
                                _WEB_OIDC_CREDENTIALS.key("client_secret").env_var(
                                    env_name(SpendSettings, "web_oidc_client_secret")
                                ),
                                _WEB_OIDC_CREDENTIALS.key("session_secret").env_var(
                                    env_name(SpendSettings, "web_oidc_session_secret")
                                ),
                                _DB.key("DATABASE_URL").env_var("DATABASE_URL"),
                                # OIDC discovery runs on httpx2, which verifies against the system trust store.
                                public_web_pki.SSL_CERT_FILE,
                                _COINBASE_CREDENTIALS.key("api_key").env_var(
                                    env_name(SpendSettings, "coinbase", "api_key"), optional=True
                                ),
                                _COINBASE_CREDENTIALS.key("api_secret").env_var(
                                    env_name(SpendSettings, "coinbase", "api_secret"), optional=True
                                ),
                            ],
                            volume_mounts=[
                                k8s.VolumeMount(name="config", mount_path=str(_CONFIG_PATH.parent), read_only=True),
                                public_web_pki.VOLUME_MOUNT,
                            ],
                            resources=container_resources(
                                cpu=_CPU_REQUEST, memory="128Mi", cpu_limit="500m", memory_limit=_MEMORY_LIMIT
                            ),
                            readiness_probe=k8s.Probe(http_get=health, initial_delay_seconds=5, period_seconds=10),
                            liveness_probe=k8s.Probe(http_get=health, initial_delay_seconds=20, period_seconds=20),
                        )
                    ],
                ),
            ),
        ),
    )
    harden(deployment)


def chart(app: App) -> Chart:
    chart = Chart(app, _NAME, disable_resource_name_hashes=True)
    ConfigMap(chart, "config", metadata=ApiObjectMetadata(name=_CONFIG_MAP, namespace=NAMESPACE), data=_CONFIG)
    k8s.KubeRole(
        chart,
        "finance-config-reader",
        metadata=k8s.ObjectMeta(name=FINANCE_CONFIG_READER, namespace=NAMESPACE),
        rules=[k8s.PolicyRule(api_groups=[""], resources=["secrets"], resource_names=[_POLICY.name], verbs=["get"])],
    )
    copy_secret(chart, "plaid-spend-web-oidc", source_namespace="authentik", target=_WEB_OIDC_CREDENTIALS)
    copy_secret(chart, _POLICY.name, source_namespace=POLICY_SOURCE.namespace, target=_POLICY)
    _coinbase_credentials(chart)
    _deployment(chart)
    k8s.KubeService(
        chart,
        "service",
        metadata=k8s.ObjectMeta(name=_WEB.name, namespace=NAMESPACE, labels=_WEB.labels),
        spec=k8s.ServiceSpec(selector=_WEB.pods.selector, ports=[_WEB.k8s_service_port()], type="ClusterIP"),
    )
    https_route(
        chart,
        "public-route",
        metadata=ApiObjectMetadata(
            name=_NAME,
            namespace=NAMESPACE,
            annotations={"description": "Authentik-authenticated web view and desktop API for Plaid card spend."},
        ),
        hostnames=[_HOST],
        backend=_WEB,
        listener=None,
    )
    NetworkPolicy(
        chart,
        "ingress-policy",
        metadata=ApiObjectMetadata(
            name="plaid-spend-ingress",
            namespace=NAMESPACE,
            annotations={
                "description": (
                    "Only the cluster Gateway may reach the Plaid spend API. Outbound access is limited to the Plaid "
                    "database, the Authentik Gateway, and Coinbase HTTPS."
                )
            },
        ),
        endpoint_selector=_WEB.pods.selector,
        ingress=[IngressRule.from_gateway(_WEB.pod_port)],
        egress=[
            cilium.dns_egress(resolves=["*"]),
            db.POSTGRES.rw.egress(),
            cilium.egress_via_gateway("auth.allegedly.works"),
            EgressRule.to_fqdns("api.coinbase.com"),
        ],
    )
    return chart
