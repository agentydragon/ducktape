"""Notification-owned persistence and workload API; Environments proxies Runtime calls."""

from collections.abc import Mapping

from cdk8s import ApiObjectMetadata, Size
from cdk8s_plus_34 import ContainerResources, Cpu, CpuResources, EnvValue, MemoryResources
from constructs import Construct
from google.protobuf.duration_pb2 import Duration
from pydantic import AnyHttpUrl

from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this service's config_pb2
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    APP_URI,
    NOTIFICATIONS_URI,
    POLICY_CONTROLLER_URI,
    SESSION_DISPATCHER_URI,
)
from agentplane.notification_service import config_pb2
from cluster.cdk8s import cilium, node_scheduling
from cluster.cdk8s.agentplane import database, policy_controller, workload_tls
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.service_workload import add_service_workload
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.forgejo_registry import image_automation
from cluster.cdk8s.probes import TlsGrpcHealth
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, NetworkPolicy
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef
from cluster.cdk8s.settings_file import SettingsFile

NAME = "notifications"
CONFIG_FILE_ENV = "AGENTPLANE_NOTIFICATIONS_CONFIG_FILE"
_IMAGE = f"{image_automation.GITLAB_REGISTRY}/agentplane-notification-service"
# The health service whose verdict is "the process answers"; the empty name is readiness. Keep equal to
# `LivenessService` in agentplane/postgres/probes/probes.go.
_LIVENESS_HEALTH_SERVICE = "livez"


_DEFAULT_MEMORY_REQUEST = Size.mebibytes(128)
_DEFAULT_MEMORY_LIMIT = Size.mebibytes(512)


def service(namespace: str) -> ServiceRef:
    """The gRPC listener: the servicers and health."""
    return ServiceRef.for_app(namespace=namespace, name=NAME, port=Port(name="grpc", number=8080))


def webhook_service(namespace: str) -> ServiceRef:
    """The HTTP listener, used only for the signed GitHub webhook."""
    return ServiceRef.for_app(namespace=namespace, name=NAME, port=Port(name="http", number=8081))


class Notifications(Construct):
    def __init__(
        self,
        scope: Construct,
        id: str,
        env: Environment,
        *,
        database_url: EnvValue,
        actions: ServiceRef,
        dispatcher: ServiceRef,
        callers: list[Pods],
        placement: node_scheduling.Placement | None = node_scheduling.HIL_OVH,
        registry_secret_name: str | None = image_automation.GITLAB_PULL_SECRET,
        container_env: Mapping[str, EnvValue] | None = None,
        memory_request: Size = _DEFAULT_MEMORY_REQUEST,
        memory_limit: Size | None = _DEFAULT_MEMORY_LIMIT,
    ) -> None:
        """Service SVIDs and Sandbox workload SVIDs share one TLS gRPC listener."""
        super().__init__(scope, id)
        self.env = env
        self.callers = callers
        self.actions = actions
        self.dispatcher = dispatcher
        endpoint = service(env.namespace)
        http = webhook_service(env.namespace)
        variables = {
            "AGENTPLANE_NOTIFICATIONS_DATABASE_URL": database_url,
            "OTEL_METRICS_EXPORTER": EnvValue.from_value("otlp"),
            "OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE": EnvValue.from_value("cumulative"),
            **(container_env or {}),
        }
        github = env.notifications_github
        health = TlsGrpcHealth(
            port=endpoint.pod_port,
            ca_file=workload_tls.TRUST_BUNDLE_FILE,
            server_uri=NOTIFICATIONS_URI,
            liveness_service=_LIVENESS_HEALTH_SERVICE,
        )
        workload = add_service_workload(
            self,
            env,
            serves=[endpoint, http],
            container="notifications",
            image=f"{_IMAGE}:unset",
            env_variables=variables,
            readiness=health.readiness(),
            liveness=health.liveness(),
            startup=health.startup(),
            resources=ContainerResources(
                cpu=CpuResources(request=Cpu.millis(50)),
                memory=MemoryResources(request=memory_request, limit=memory_limit),
            ),
            placement=placement,
            telemetry_enabled=True,
            registry_secret_name=registry_secret_name,
            automount_service_account_token=False,
            go_memory_limit=True,
        )
        serving_tls = workload_tls.service_certificate(
            self, env, container=workload.container, name=NAME, uri=NOTIFICATIONS_URI
        )
        # Settings the service defaults are spelled out, so the file states every value the service runs with.
        settings_model = config_pb2.Settings(
            namespace=env.namespace,
            # False is the default and stays unrendered.
            dispatcher_subscriptions=(env.subscription_rollout == "dispatcher") or None,
            discover_dispatcher_watches=(env.subscription_rollout != "legacy") or None,
            source_workers=4,
            database_max_open=16,
            database_max_idle=8,
            operator_reader_services=[APP_URI],
            actions=config_pb2.Actions(
                url=str(AnyHttpUrl(f"https://{actions.authority}")),
                tls=workload_tls.service_client_tls(ACTIONS_URI, client_uri=NOTIFICATIONS_URI),
                request_timeout_s=5,
            ),
            session_dispatcher=config_pb2.SessionDispatcher(
                target=dispatcher.authority,
                tls=workload_tls.service_client_tls(SESSION_DISPATCHER_URI, client_uri=NOTIFICATIONS_URI),
                request_timeout_s=15,
            ),
            quotas=config_pb2.Quotas(sessions_per_account=64, active_subscriptions_per_session=64),
            request_timeout_s=15,
            host="0.0.0.0",
            policy_service=peertls_config_pb2.PolicyServicePeer(
                target=policy_controller.tls_service(env.namespace).authority,
                tls=workload_tls.service_client_tls(POLICY_CONTROLLER_URI, client_uri=NOTIFICATIONS_URI),
            ),
            github=config_pb2.GitHub(
                app=config_pb2.GitHubApp(
                    app_id=github.app_id,
                    async_receipts=True,
                    wake_policy=config_pb2.WAKE_MODE_TARGETED,
                    api_url=str(AnyHttpUrl("https://api.github.com")),
                    request_timeout=Duration(seconds=5),
                    api_version="2022-11-28",
                    freshness=Duration(seconds=600),
                    pr_repair_interval=Duration(seconds=600),
                    pr_api_requests_per_hour=3600,
                    pr_api_request_burst=32,
                    max_body_bytes=1024 * 1024,
                    webhook_concurrency=8,
                    webhook_queue_size=16,
                    webhook_queue_wait=Duration(nanos=500_000_000),
                    webhook_timeout=Duration(seconds=10),
                )
            )
            if github is not None
            else None,
            http_port=http.pod_port,
            rpc=serving_tls.spiffe_listener(endpoint.pod_port),
        )
        settings_file = SettingsFile(
            self,
            "settings",
            metadata=ApiObjectMetadata(name=f"{NAME}-settings", namespace=env.namespace),
            path="/etc/agentplane-notifications/settings.yaml",
            content=yaml_config(settings_model),
        )
        if github is not None:
            secret = SecretRef(namespace=env.namespace, name=github.secret_name)
            for name, key in [
                ("AGENTPLANE_NOTIFICATIONS_GITHUB__PRIVATE_KEY", "private-key"),
                ("AGENTPLANE_NOTIFICATIONS_GITHUB__WEBHOOK_SECRET", "webhook-secret"),
            ]:
                workload.container.env.add_variable(name, secret.key(key).env_value(self, f"github-{key}"))
        settings_file.mount_into(workload.container, env=CONFIG_FILE_ENV)

    def add_platform_resources(self) -> None:
        """Add fleet Cilium network admission."""
        env = self.env
        endpoint = service(env.namespace)
        NetworkPolicy(
            self,
            "network-policy",
            metadata=ApiObjectMetadata(name=NAME, namespace=env.namespace),
            endpoint_selector=endpoint.pods.selector,
            ingress=[
                *(pods.admit(endpoint.pod_port) for pods in self.callers),
                Pods.for_app(namespace=env.namespace, name="egress").admit(endpoint.pod_port),
            ],
            egress=[
                cilium.dns_egress(resolves=["*"]),
                EgressRule.to_fqdns("api.github.com"),
                self.actions.egress(),
                self.dispatcher.egress(),
                policy_controller.tls_service(env.namespace).egress(),
                database.egress(env),
            ],
        )
