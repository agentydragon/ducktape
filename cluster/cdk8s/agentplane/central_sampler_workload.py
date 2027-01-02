"""The optional Central Sampler Deployment and its cross-service policy."""

from __future__ import annotations

from dataclasses import replace
from pathlib import PurePosixPath
from urllib.parse import urlsplit

from cdk8s import ApiObjectMetadata, Duration, Size
from cdk8s_plus_34 import (
    Capability,
    ContainerResources,
    ContainerSecurityContextProps,
    ContainerSecutiryContextCapabilities,
    Cpu,
    CpuResources,
    DeploymentStrategy,
    EnvValue,
    ImagePullPolicy,
    MemoryResources,
    PathMapping,
    PercentOrAbsolute,
    Secret,
    Volume,
)
from constructs import Construct
from google.protobuf import duration_pb2

from agentplane.net.peertls import config_pb2 as peertls_config_pb2
from agentplane.net.peertls.config import CENTRAL_SAMPLER_URI, HISTORY_SERVICE_URI
from agentplane.proto import database_pool_pb2
from agentplane.sampler import config_pb2
from agentplane.sampler.service_callers import service_caller_methods
from agentplane.session_instructions.platform_instructions import SessionRuntime
from cluster.cdk8s import cilium, node_scheduling, public_web_pki
from cluster.cdk8s.agentplane import (
    actions,
    central_sampler,
    database,
    environment_service,
    history_service,
    llm_ingress,
    telemetry,
    workload_tls,
)
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.platform_instructions import platform_instructions
from cluster.cdk8s.agentplane.service_database import role_secret_name
from cluster.cdk8s.agentplane.service_workload import add_service_workload
from cluster.cdk8s.config_format import json_config
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.probes import grpc_probe
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, Entity, NetworkPolicy
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.service_ref import Port
from cluster.cdk8s.settings_file import SettingsFile

_IMAGE = f"{image_automation.GITLAB_REGISTRY}/agentplane-central-sampler:unset"
_SUPERVISOR_IMAGE = f"{image_automation.GITLAB_REGISTRY}/agentplane-code-mode-supervisor:unset"
_SUPERVISOR_CONFIG_ENV = "AGENTPLANE_CODE_MODE_SUPERVISOR_CONFIG"
_SUPERVISOR_DATABASE_URL_ENV = "AGENTPLANE_CODE_MODE_SUPERVISOR_DATABASE_URL"
_LOGS_PATH = "/var/log/central-sampler"
# The shutdown budget must fit inside the Pod's 60-second termination grace.
_TERMINATION_GRACE = Duration.seconds(60)
_SHUTDOWN_DRAIN_TIMEOUT = duration_pb2.Duration(seconds=40)
_SHUTDOWN_BUDGET = duration_pb2.Duration(seconds=55)


class CentralSampler(Construct):
    """Sampler replicas each host Sessions selected through the database lease."""

    def __init__(
        self,
        scope: Construct,
        id: str,
        env: Environment,
        *,
        database_url: EnvValue,
        code_mode_supervisor_login: bool = False,
        supervisor_image_pull_policy: ImagePullPolicy = ImagePullPolicy.ALWAYS,
        tool_peers: tuple[peertls_config_pb2.ToolPeer, ...] = (),
        placement: node_scheduling.Placement | None = node_scheduling.HIL_OVH,
        registry_secret_name: str | None = image_automation.GITLAB_PULL_SECRET,
    ) -> None:
        super().__init__(scope, id)
        props = env.central_sampler
        if props is None:
            raise ValueError("CentralSampler requires Environment.central_sampler")

        namespace = env.namespace
        self.env = env
        self.service = central_sampler.service(namespace)
        self.history_ingress = history_service.service(namespace)

        settings = config_pb2.Settings(
            # Session state writes and renewals, eight exporters and sixteen RPCs.
            database_pool=database_pool_pb2.DatabasePool(max_open=2 * props.max_live_sessions + 8 + 16, max_idle=16),
            health_listen=f"0.0.0.0:{central_sampler.HEALTH_PORT}",
            rpc=workload_tls.service_listener(self.service.pod_port),
            connections=dict(props.connections),
            actions=props.actions,
            models=dict(props.models),
            platform_instructions=platform_instructions(env, session_runtime=SessionRuntime.CENTRAL_SAMPLER).strip(),
            service_caller_methods=service_caller_methods(props.admin_service_callers),
            code_mode_host="/usr/local/bin/codex-code-mode-host",
            # The Environment exec-server resolves this binary through its normal PATH.
            executor_inherit="all",
            executor_codex="codex",
            logs=_LOGS_PATH,
            history_target=self.history_ingress.authority,
            history_tls=workload_tls.service_client_tls(HISTORY_SERVICE_URI, client_uri=CENTRAL_SAMPLER_URI),
            identity_executor=config_pb2.IdentityExecutor(
                target=environment_service.peer(namespace).authority,
                tls=workload_tls.service_client_tls(environment_service.server_uri(), client_uri=CENTRAL_SAMPLER_URI),
            ),
            max_live_sessions=props.max_live_sessions,
            tool_budgets=props.tool_budgets,
            buffer_limits=config_pb2.BufferLimits(
                code_mode_journal_queue_events=256, content_working_set_bytes=1 << 20, content_working_set_entries=1024
            ),
            journal_code_mode_frames=props.journal_code_mode_frames,
            background_migrations=database.background_migrations(),
            history_export_page_entries=props.history_export_page_entries,
            history_export_pages_per_turn=props.history_export_pages_per_turn,
            history_export_coalesce_window=props.history_export_coalesce_window,
            history_export_coalesce_entries=props.history_export_coalesce_entries,
            event_block_profile=props.event_block_profile,
            rpc_timeout=props.rpc_timeout,
            database_operation_timeout=props.database_operation_timeout,
            setup_script_timeout=props.setup_script_timeout,
            code_mode_max_yield_time=props.code_mode_max_yield_time,
            code_mode_backend=props.code_mode_backend,
            code_mode_cell_limits=props.code_mode_cell_limits,
            code_mode_pool_calls=props.code_mode_pool_calls,
            code_mode_pool_reader=props.code_mode_pool_reader,
            executor_cleanup_timeout=props.executor_cleanup_timeout,
            interrupt_cleanup_timeout=props.interrupt_cleanup_timeout,
            history_export_timeout=props.history_export_timeout,
            effect_journal_timeout=props.effect_journal_timeout,
            executor_initialize_timeout=props.executor_initialize_timeout,
            executor_reconnect_timeout=props.executor_reconnect_timeout,
            provider_response_header_timeout=props.provider_response_header_timeout,
            provider_idle_timeout=props.provider_idle_timeout,
            provider_progress_lease_coalescing=props.provider_progress_lease_coalescing,
            provider_retry=props.provider_retry,
            provider_batch_events=props.provider_batch_events,
            provider_read_buffer_bytes=props.provider_read_buffer_bytes,
            provider_retry_window=props.provider_retry_window,
            provider_attempt_budget=props.provider_attempt_budget,
            lease=props.lease,
            turn_timeout=props.turn_timeout,
            shutdown_drain_timeout=_SHUTDOWN_DRAIN_TIMEOUT,
            shutdown_budget=_SHUTDOWN_BUDGET,
        )
        if code_mode_supervisor_login:
            settings.code_mode_supervisor_database_role = database.CODE_MODE_SUPERVISOR_ROLE
        for group, routes in props.context_compatibility_route_groups.items():
            settings.context_compatibility_route_groups[group].routes.extend(routes)
        if props.actions is not None:
            settings.actions.tool_peers.extend(tool_peers)
        settings_file = SettingsFile(
            self,
            "settings",
            metadata=ApiObjectMetadata(name=f"{central_sampler.NAME}-settings", namespace=namespace),
            content=json_config(settings),
            path="/etc/agentplane-central-sampler/settings.json",
        )
        workload = add_service_workload(
            self,
            env,
            serves=[self.service],
            container=central_sampler.NAME,
            image=_IMAGE,
            extra_ports=[Port(name="health", number=central_sampler.HEALTH_PORT).container_port()],
            env_variables={
                central_sampler.DATABASE_URL_ENV: database_url,
                "SSL_CERT_FILE": EnvValue.from_value(public_web_pki.CA_FILE),
                "OTEL_METRICS_EXPORTER": EnvValue.from_value("otlp"),
                "OTEL_METRIC_EXPORT_INTERVAL": EnvValue.from_value("10000"),
                "OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE": EnvValue.from_value("cumulative"),
            },
            readiness=grpc_probe(port=central_sampler.HEALTH_PORT, initial_delay_seconds=3, period_seconds=10),
            liveness=grpc_probe(port=central_sampler.HEALTH_PORT, initial_delay_seconds=20, period_seconds=30),
            startup=grpc_probe(
                port=central_sampler.HEALTH_PORT, initial_delay_seconds=0, period_seconds=5, failure_threshold=60
            ),
            resources=ContainerResources(
                cpu=CpuResources(request=Cpu.millis(100), limit=Cpu.millis(2000)),
                memory=MemoryResources(request=Size.mebibytes(512), limit=Size.gibibytes(4)),
            ),
            # The sampler has two replicas in steady state, but it can temporarily
            # run with one during a rollout when the placement pool has no surge
            # capacity.
            replica_profile=replace(
                env.replicas,
                strategy=DeploymentStrategy.rolling_update(
                    max_surge=PercentOrAbsolute.absolute(0), max_unavailable=PercentOrAbsolute.absolute(1)
                ),
            ),
            termination_grace=_TERMINATION_GRACE,
            placement=placement,
            registry_secret_name=registry_secret_name,
            telemetry_enabled=True,
            go_memory_limit=True,
        )
        if props.code_mode_supervisor is not None:
            if props.code_mode_pool_reader is None:
                raise ValueError("Code Mode supervisor requires the Sampler pool reader and database grants")
            supervisor_settings = props.code_mode_supervisor
            limits = supervisor_settings.limits
            shutdown = (
                limits.drain_grace.ToTimedelta()
                + limits.cancel_budget.ToTimedelta()
                + limits.worker_reap_timeout.ToTimedelta()
            )
            if shutdown.total_seconds() >= _TERMINATION_GRACE.to_seconds():
                raise ValueError("Code Mode supervisor shutdown must fit inside the Sampler Pod's termination grace")
            supervisor_settings_file = SettingsFile(
                self,
                "supervisor-settings",
                metadata=ApiObjectMetadata(name=f"{central_sampler.SUPERVISOR_NAME}-settings", namespace=namespace),
                content=json_config(supervisor_settings),
                path="/etc/agentplane-code-mode-supervisor/settings.json",
            )
            supervisor_database = SecretRef(
                namespace=namespace, name=role_secret_name(database.CODE_MODE_SUPERVISOR_ROLE)
            ).key("uri")
            supervisor = workload.deployment.add_container(
                name=central_sampler.SUPERVISOR_NAME,
                image=_SUPERVISOR_IMAGE,
                image_pull_policy=supervisor_image_pull_policy,
                env_variables={
                    _SUPERVISOR_DATABASE_URL_ENV: supervisor_database.env_value(self, "supervisor-database-url"),
                    **{
                        name: EnvValue.from_value(value)
                        for name, value in {
                            **telemetry.service_environment(namespace, central_sampler.SUPERVISOR_NAME),
                            **telemetry.metrics_environment(),
                            "OTEL_TRACES_EXPORTER": "none",
                            "OTEL_METRIC_EXPORT_INTERVAL": "10000",
                        }.items()
                    },
                },
                # NOT_SERVING during drain removes readiness without restarting the supervisor.
                readiness=grpc_probe(
                    port=central_sampler.SUPERVISOR_HEALTH_PORT, initial_delay_seconds=0, period_seconds=5
                ),
                resources=ContainerResources(
                    cpu=CpuResources(request=Cpu.millis(250), limit=Cpu.millis(2000)),
                    memory=MemoryResources(request=Size.mebibytes(512), limit=Size.gibibytes(1)),
                ),
                security_context=ContainerSecurityContextProps(
                    ensure_non_root=True,
                    user=1000,
                    group=1000,
                    allow_privilege_escalation=False,
                    capabilities=ContainerSecutiryContextCapabilities(drop=[Capability.ALL]),
                ),
            )
            supervisor_settings_file.mount_into(supervisor, env=_SUPERVISOR_CONFIG_ENV)
        settings_file.mount_into(workload.container, env=central_sampler.CONFIG_FILE_ENV)
        workload.container.mount(_LOGS_PATH, Volume.from_empty_dir(self, "logs-volume", "logs"))
        workload_tls.service_certificate(
            self, env, container=workload.container, name=central_sampler.NAME, uri=CENTRAL_SAMPLER_URI
        )
        public_web_pki.mount(self, workload.container)
        for connection_name, secret_key in props.connection_credentials.items():
            connection = props.connections.get(connection_name)
            if connection is None:
                raise ValueError(f"credential configured for unknown connection {connection_name!r}")
            auth = connection.auth
            source = auth.anthropic_api_key if auth.HasField("anthropic_api_key") else auth.bearer
            if not source.HasField("credential_file"):
                raise ValueError(f"connection {connection_name!r} has a Secret but no credential_file")
            credential_file = PurePosixPath(source.credential_file)
            if secret_key.secret.namespace != namespace:
                raise ValueError(f"connection {connection_name!r} credential Secret must be in {namespace!r}")
            credential_volume = Volume.from_secret(
                self,
                f"{connection_name}-credential-volume",
                Secret.from_secret_name(self, f"{connection_name}-credential-secret", secret_key.secret.name),
                default_mode=0o440,
                items={secret_key.key: PathMapping(path=credential_file.name)},
            )
            workload.container.mount(str(credential_file.parent), credential_volume, read_only=True)

        # The sampler rereads provider keys on every request. Roll it for startup-only
        # settings and credentials, but let kubelet project rotated provider keys in place.
        if props.connection_credentials:
            workload.deployment.metadata.add_annotation(
                "secrets.exclude.reloader.stakater.com/reload",
                ",".join(sorted({key.secret.name for key in props.connection_credentials.values()})),
            )

    def add_platform_resources(self) -> None:
        """Add the API admission and egress rules used by the sampler runtime."""
        namespace = self.env.namespace
        props = self.env.central_sampler
        assert props is not None
        egress = [
            cilium.dns_egress(),
            EgressRule.to_entities(Entity.KUBE_APISERVER),
            database.egress(self.env),
            history_service.service(namespace).egress(),
            llm_ingress.service(namespace).egress(),
        ]
        if props.actions is not None:
            egress.append(actions.service(namespace).egress())
        anthropic_connection = props.connections.get("anthropic-api")
        if (
            anthropic_connection is not None
            and urlsplit(str(anthropic_connection.base_url)).hostname == "api.anthropic.com"
        ):
            # The DNS proxy must observe a matching query before a Cilium toFQDNs
            # peer can authorize the resolved destination.
            egress.append(cilium.dns_egress(resolves=["api.anthropic.com"]))
            egress.append(EgressRule.to_fqdns("api.anthropic.com"))
        NetworkPolicy(
            self,
            "network-policy",
            metadata=ApiObjectMetadata(name=central_sampler.NAME, namespace=namespace),
            endpoint_selector=self.service.pods.selector,
            egress=egress,
        )
