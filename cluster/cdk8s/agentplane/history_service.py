"""The History Service takes the Session journals runners push and serves retained history from the
`sandbox_service` database. Its read API and JournalIngress share the TLS RPC listener;
workload Identity and exact service SVID grants are authorized per method.
"""

from collections.abc import Mapping

from cdk8s import ApiObjectMetadata, Size
from cdk8s_plus_34 import ContainerResources, Cpu, CpuResources, EnvValue, MemoryResources
from constructs import Construct
from google.protobuf.duration_pb2 import Duration

from agentplane.history_service import config_pb2
from agentplane.identity.auth import delegation_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this service's config_pb2
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    APP_URI,
    CENTRAL_SAMPLER_URI,
    HISTORY_SERVICE_URI,
    POLICY_CONTROLLER_URI,
    SESSION_DISPATCHER_URI,
)
from agentplane.postgres.background import runner_pb2
from agentplane.subjects import ServiceAccountRef
from cluster.cdk8s import cilium, node_scheduling
from cluster.cdk8s.agentplane import (
    actions,
    central_sampler,
    database,
    egress,
    policy_controller,
    runner_gateway,
    workload_tls,
)
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.service_workload import add_service_workload
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.probes import TlsGrpcHealth
from cluster.cdk8s.providers.cilium.network_policy import NetworkPolicy
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef
from cluster.cdk8s.settings_file import SettingsFile

NAME = "history-service"
CONFIG_FILE_ENV = "AGENTPLANE_HISTORY_SERVICE_CONFIG_FILE"
_IMAGE = f"{image_automation.GITLAB_REGISTRY}/agentplane-history-service"
# Exact network destination for opaque workload TLS through the central proxy.
EGRESS_POLICY = "runner-ingress"
_HISTORY_READ_METHODS = (
    "/agentplane.history_service.HistoryService/ReadSessionEvents",
    "/agentplane.history_service.HistoryService/FollowSession",
    "/agentplane.history_service.HistoryService/ReadSessionObservations",
    "/agentplane.history_service.HistoryService/GetSessionSummary",
    "/agentplane.history_service.HistoryService/BatchGetSessionSummaries",
    "/agentplane.history_service.HistoryService/ReadThreadEntities",
    "/agentplane.history_service.HistoryService/ReadEntityEvidence",
    "/agentplane.history_service.HistoryService/ReadNativeFrames",
    "/agentplane.history_service.HistoryService/FindSessions",
    "/agentplane.history_service.HistoryService/WatchSessionSummaries",
)


_DEFAULT_MEMORY_REQUEST = Size.mebibytes(128)
_DEFAULT_MEMORY_LIMIT = Size.mebibytes(512)


def service(namespace: str) -> ServiceRef:
    return ServiceRef.for_app(namespace=namespace, name=NAME, port=Port(name="grpc", number=8080))


class HistoryService(Construct):
    def __init__(
        self,
        scope: Construct,
        id: str,
        env: Environment,
        *,
        database_url: EnvValue,
        callers: dict[ServiceAccountRef, Pods],
        delegation_actor: ServiceAccountRef | None,
        placement: node_scheduling.Placement | None = node_scheduling.HIL_OVH,
        registry_secret_name: str | None = image_automation.GITLAB_PULL_SECRET,
        container_env: Mapping[str, EnvValue] | None = None,
        memory_request: Size = _DEFAULT_MEMORY_REQUEST,
        memory_limit: Size | None = _DEFAULT_MEMORY_LIMIT,
    ) -> None:
        super().__init__(scope, id)
        self.env = env
        self.callers = callers
        endpoint = service(env.namespace)
        ingress_settings = config_pb2.Ingress(
            commit_entry_limit=env.history_commit_entry_limit,
            commit_byte_limit=env.history_commit_byte_limit,
            frame_queue_limit=env.history_frame_queue_limit,
            # Absent and false are the same setting.
            event_block_writes=env.history_event_block_writes or None,
            # Sandboxes run in the environment's own namespace.
            writer_namespaces=[env.namespace],
            sampler_service_actor=CENTRAL_SAMPLER_URI,
            settle_deltas=env.settle_deltas,
        )
        service_delegation = (
            delegation_pb2.ServiceDelegation(
                actors=(delegation_pb2.ServiceDelegator(spiffe_id=ACTIONS_URI),), methods=_HISTORY_READ_METHODS
            )
            if delegation_actor is not None
            else None
        )
        # The History Service writes the `sandbox_service` database, so it connects as that
        # database's owner; its read API's sessions are read-only (main.go).
        health = TlsGrpcHealth(
            port=endpoint.pod_port, ca_file=workload_tls.TRUST_BUNDLE_FILE, server_uri=HISTORY_SERVICE_URI
        )
        workload = add_service_workload(
            self,
            env,
            serves=[endpoint],
            container="history-service",
            image=f"{_IMAGE}:unset",
            env_variables={
                "AGENTPLANE_HISTORY_SERVICE_DATABASE_URL": database_url,
                "OTEL_METRICS_EXPORTER": EnvValue.from_value("otlp"),
                "OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE": EnvValue.from_value("cumulative"),
                **(container_env or {}),
            },
            readiness=health.readiness(),
            liveness=health.liveness(),
            startup=health.startup(failure_threshold=180),
            resources=ContainerResources(
                cpu=CpuResources(request=Cpu.millis(20)),
                memory=MemoryResources(request=memory_request, limit=memory_limit),
            ),
            automount_service_account_token=False,
            placement=placement,
            telemetry_enabled=True,
            registry_secret_name=registry_secret_name,
            go_memory_limit=True,
        )
        serving_tls = workload_tls.service_certificate(
            self, env, container=workload.container, name=NAME, uri=HISTORY_SERVICE_URI
        )
        policy_service = peertls_config_pb2.PolicyServicePeer(
            target=policy_controller.tls_service(env.namespace).authority,
            tls=serving_tls.client_tls(POLICY_CONTROLLER_URI, client_uri=HISTORY_SERVICE_URI),
        )
        reader_service_callers = {APP_URI} | (
            {ACTIONS_URI}
            if env.actions.orchestration_v1 is not None
            or "session_service_history" in actions.service_profile_peers(env)
            else set()
        )
        # The defaults are written out so the ConfigMap states every value the service runs with.
        settings = config_pb2.Settings(
            reader_service_callers=sorted(reader_service_callers),
            service_delegation=service_delegation,
            request_timeout=Duration(seconds=15),
            migration_timeout=Duration(seconds=600),
            rpc=serving_tls.spiffe_listener(endpoint.pod_port),
            policy_namespace=env.namespace,
            policy_service=policy_service,
            journal_placement=config_pb2.Settings.JournalPlacement(
                target=runner_gateway.sessions_service(env.namespace).authority,
                tls=serving_tls.client_tls(SESSION_DISPATCHER_URI, client_uri=HISTORY_SERVICE_URI),
            )
            if env.native_session_handoff
            else None,
            ingress=ingress_settings,
            fold_concurrency=4,
            fold_page_size=1000,
            fold_interval=Duration(seconds=2),
            native_frame_read_batch_size=200,
            watch_lease=Duration(seconds=300),
            background_migrations=runner_pb2.Runner(
                lease=Duration(seconds=60),
                lock_timeout=Duration(seconds=1),
                batch_delay=Duration(nanos=500_000_000),
                pass_delay=Duration(seconds=60),
                poll=Duration(seconds=30),
                # Well under the slot limit, so a lagging slot keeps room to catch up after a pause, and at most
                # 1 GiB, above Electric's usual lag of up to a few hundred MB.
                max_retained_wal_bytes=min(database.MAX_SLOT_WAL_KEEP_BYTES // 2, 1 << 30),
                status_interval=Duration(seconds=5),
            ),
        )
        config = SettingsFile(
            self,
            "config",
            metadata=ApiObjectMetadata(name=f"{NAME}-config", namespace=env.namespace),
            content=yaml_config(settings),
            path="/etc/agentplane-history-service/config.yaml",
        )
        config.mount_into(workload.container, env=CONFIG_FILE_ENV)

    def add_platform_resources(self) -> None:
        """Add fleet network admission."""
        env = self.env
        endpoint = service(env.namespace)
        proxy = egress.proxy(env.namespace)
        NetworkPolicy(
            self,
            "network-policy",
            metadata=ApiObjectMetadata(name=NAME, namespace=env.namespace),
            endpoint_selector=endpoint.pods.selector,
            ingress=[
                *(pods.admit(endpoint.pod_port) for pods in self.callers.values()),
                proxy.pods.admit(endpoint.pod_port),
                *(
                    [runner_gateway.sessions_service(env.namespace).pods.admit(endpoint.pod_port)]
                    if env.native_session_handoff
                    else []
                ),
                *(
                    [central_sampler.pods(env.namespace).admit(endpoint.pod_port)]
                    if env.central_sampler is not None
                    else []
                ),
            ],
            egress=[
                cilium.dns_egress(),
                database.egress(env),
                policy_controller.tls_service(env.namespace).egress(),
                *([runner_gateway.sessions_service(env.namespace).egress()] if env.native_session_handoff else []),
            ],
        )
        egress.add_runner_egress_network_policy(self, policy=EGRESS_POLICY, endpoint=endpoint)
