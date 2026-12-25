"""plaid-mcp's web UI Deployment, webhook receiver and daily sync CronJob,
their shared config, the Secret-managing RBAC, the Service and ingress policy.

The images' tags are the placeholder "unset"; the hand-written `image-pins/kustomization.yaml`
overrides them at `kustomize build` time via Flux's image-automation markers
(cluster/cdk8s/AGENTS.md § the `:tag` Setters marker). `plaid-client-credentials.sops.yaml`
stays hand-written beside the generated output in the flat Plaid manifest directory.
"""

from __future__ import annotations

from cdk8s import ApiObjectMetadata, App, Chart
from cdk8s_plus_34 import ConfigMap, k8s

from cluster.cdk8s import public_web_pki
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.gateway import https_route
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.namespaces import initial_request_annotations
from cluster.cdk8s.plaid_mcp.db import NAMESPACE, POSTGRES
from cluster.cdk8s.plaid_mcp.secret_copy import copy_secret
from cluster.cdk8s.pod_policy import harden
from cluster.cdk8s.providers.cilium.network_policy import IngressRule, NetworkPolicy
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.service_ref import Port, ServiceRef
from cluster.cdk8s.vpa_policy import ContainerPolicy

_NAME = "plaid-mcp"
_CONFIG_MAP = "config"
_SECRET_MANAGER = "secret-manager"
_CREDENTIALS = SecretRef(namespace=NAMESPACE, name="plaid-client-credentials")
_OIDC_CREDENTIALS = SecretRef(namespace=NAMESPACE, name="plaid-link-oidc-config")
# The link web UI authenticates browser sessions with Authentik OIDC.
_WEB = ServiceRef.for_app(namespace=NAMESPACE, name=_NAME, port=Port(name="http", number=8080))
_OIDC_ISSUER = "https://auth.allegedly.works/application/o/plaid-link/"
_WEBHOOK_HOST = "plaid-mcp.allegedly.works"
_WEBHOOK_URL = f"https://{_WEBHOOK_HOST}/webhooks/plaid"
_CONFIG = {
    "PLAID_MCP_PLAID_ENV": "production",
    "PLAID_MCP_PUBLIC_BASE_URL": f"https://{_WEBHOOK_HOST}",
    "PLAID_MCP_WEBHOOK_URL": _WEBHOOK_URL,
    "PLAID_MCP_TRANSACTION_DAYS": "730",
    "PLAID_MCP_INVESTMENT_TRANSACTION_DAYS": "730",
}


def _env() -> list[k8s.EnvVar]:
    """The environment the web UI and the sync job share."""
    return [
        *(
            k8s.EnvVar(
                name=key,
                value_from=k8s.EnvVarSource(config_map_key_ref=k8s.ConfigMapKeySelector(name=_CONFIG_MAP, key=key)),
            )
            for key in _CONFIG
        ),
        POSTGRES.app_secret.key("uri").env_var("DATABASE_URL"),
        _CREDENTIALS.key("client_id").env_var("PLAID_MCP_CLIENT_ID"),
        _CREDENTIALS.key("client_secret").env_var("PLAID_MCP_CLIENT_SECRET"),
    ]


def _resources() -> k8s.ResourceRequirements:
    return container_resources(cpu="50m", memory="128Mi", cpu_limit="500m", memory_limit="512Mi")


def _rbac(chart: Chart) -> None:
    k8s.KubeServiceAccount(
        chart,
        "service-account",
        metadata=k8s.ObjectMeta(name=_NAME, namespace=NAMESPACE),
        image_pull_secrets=[k8s.LocalObjectReference(name=image_automation.GITLAB_PULL_SECRET)],
    )
    k8s.KubeRole(
        chart,
        "role",
        metadata=k8s.ObjectMeta(name=_SECRET_MANAGER, namespace=NAMESPACE),
        rules=[
            k8s.PolicyRule(
                api_groups=[""], resources=["secrets"], verbs=["get", "list", "create", "update", "patch", "delete"]
            )
        ],
    )
    k8s.KubeRoleBinding(
        chart,
        "role-binding",
        metadata=k8s.ObjectMeta(name=_SECRET_MANAGER, namespace=NAMESPACE),
        subjects=[k8s.Subject(kind="ServiceAccount", name=_NAME, namespace=NAMESPACE)],
        role_ref=k8s.RoleRef(api_group="rbac.authorization.k8s.io", kind="Role", name=_SECRET_MANAGER),
    )


def _deployment(chart: Chart) -> None:
    health = k8s.HttpGetAction(path="/healthz", port=k8s.IntOrString.from_number(_WEB.pod_port))
    deployment = k8s.KubeDeployment(
        chart,
        "deployment",
        metadata=k8s.ObjectMeta(
            name=_NAME,
            namespace=NAMESPACE,
            labels=_WEB.pods.selector,
            annotations={
                "description": (
                    "Plaid Link UI authenticates users with Authentik OIDC; verified webhooks queue transaction"
                    " syncs, with the daily Cron catching up the mirror."
                ),
                # Web startup reached 48m CPU, and working set peaked at 316 MiB.
                **initial_request_annotations(
                    ContainerPolicy.cpu_and_memory_requests_only("plaid-web", cpu_floor="50m", memory_floor="384Mi")
                ),
            },
        ),
        spec=k8s.DeploymentSpec(
            replicas=1,
            selector=k8s.LabelSelector(match_labels=_WEB.pods.selector),
            template=k8s.PodTemplateSpec(
                metadata=k8s.ObjectMeta(labels=_WEB.pods.selector),
                spec=k8s.PodSpec(
                    image_pull_secrets=[k8s.LocalObjectReference(name=image_automation.GITLAB_PULL_SECRET)],
                    service_account_name=_NAME,
                    # K8sSecretStore.from_incluster (finance/plaid/db/secret_store.py) writes the
                    # access-token Secrets with this token.
                    automount_service_account_token=True,
                    containers=[
                        k8s.Container(
                            name="plaid-web",
                            image=f"{image_automation.GITLAB_REGISTRY}/plaid-mcp-server:unset",
                            image_pull_policy="Always",
                            security_context=k8s.SecurityContext(
                                run_as_user=1000, run_as_group=1000, run_as_non_root=True
                            ),
                            ports=[_WEB.k8s_container_port()],
                            env=[
                                *_env(),
                                k8s.EnvVar(name="PLAID_MCP_OIDC_ISSUER", value=_OIDC_ISSUER),
                                _OIDC_CREDENTIALS.key("client_id").env_var("PLAID_MCP_OIDC_CLIENT_ID"),
                                _OIDC_CREDENTIALS.key("client_secret").env_var("PLAID_MCP_OIDC_CLIENT_SECRET"),
                                _OIDC_CREDENTIALS.key("session_secret").env_var("PLAID_MCP_OIDC_SESSION_SECRET"),
                                # OIDC discovery runs on httpx2, which verifies against the system trust store.
                                public_web_pki.SSL_CERT_FILE,
                            ],
                            volume_mounts=[public_web_pki.VOLUME_MOUNT],
                            resources=_resources(),
                            readiness_probe=k8s.Probe(http_get=health, initial_delay_seconds=5, period_seconds=10),
                            liveness_probe=k8s.Probe(http_get=health, initial_delay_seconds=20, period_seconds=20),
                        )
                    ],
                    volumes=[public_web_pki.VOLUME],
                ),
            ),
        ),
    )
    harden(deployment)


def _sync_cronjob(chart: Chart) -> None:
    cronjob = k8s.KubeCronJob(
        chart,
        "sync",
        metadata=k8s.ObjectMeta(
            name="sync",
            namespace=NAMESPACE,
            annotations={
                "description": (
                    "Daily catch-up sync for transactions, accounts, holdings and liabilities. Transaction history"
                    " uses Plaid cursors; no real-time balance endpoint calls."
                )
            },
        ),
        spec=k8s.CronJobSpec(
            schedule="17 0 * * *",
            concurrency_policy="Forbid",
            successful_jobs_history_limit=3,
            failed_jobs_history_limit=3,
            job_template=k8s.JobTemplateSpec(
                spec=k8s.JobSpec(
                    backoff_limit=1,
                    template=k8s.PodTemplateSpec(
                        metadata=k8s.ObjectMeta(labels={"app.kubernetes.io/name": "plaid-mcp-sync"}),
                        spec=k8s.PodSpec(
                            service_account_name=_NAME,
                            # The sync reads the access-token Secrets through K8sSecretStore.
                            automount_service_account_token=True,
                            restart_policy="Never",
                            containers=[
                                k8s.Container(
                                    name="sync",
                                    image=f"{image_automation.GITLAB_REGISTRY}/plaid-mcp-sync:unset",
                                    image_pull_policy="Always",
                                    security_context=k8s.SecurityContext(
                                        run_as_user=1000, run_as_group=1000, run_as_non_root=True
                                    ),
                                    env=_env(),
                                    resources=_resources(),
                                )
                            ],
                        ),
                    ),
                )
            ),
        ),
    )
    harden(cronjob)


def chart(app: App) -> Chart:
    chart = Chart(app, _NAME, disable_resource_name_hashes=True)
    ConfigMap(chart, "config", metadata=ApiObjectMetadata(name=_CONFIG_MAP, namespace=NAMESPACE), data=_CONFIG)
    _rbac(chart)
    copy_secret(chart, "plaid-link-oidc", source_namespace="authentik", target=_OIDC_CREDENTIALS)
    _deployment(chart)
    _sync_cronjob(chart)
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
            annotations={"description": "Plaid Link UI; browser access authenticates with Authentik OIDC."},
        ),
        hostnames=[_WEBHOOK_HOST],
        backend=_WEB,
        listener=None,
    )
    NetworkPolicy(
        chart,
        "ingress-policy",
        metadata=ApiObjectMetadata(
            name="ingress",
            namespace=NAMESPACE,
            annotations={
                "description": (
                    "Default-deny ingress for plaid-mcp pods. Only the cluster Gateway can reach the public"
                    " Link UI and Plaid webhook routes."
                )
            },
        ),
        endpoint_selector=_WEB.pods.selector,
        ingress=[IngressRule.from_gateway(_WEB.pod_port)],
    )
    return chart
