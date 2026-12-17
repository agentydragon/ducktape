"""The optional Central Sampler Deployment and its cross-service policy."""

from __future__ import annotations

from dataclasses import replace
from pathlib import PurePosixPath
from urllib.parse import urlsplit

from cdk8s import ApiObjectMetadata, Duration, Size
from cdk8s_plus_34 import (
    ContainerResources,
    Cpu,
    CpuResources,
    DeploymentStrategy,
    EnvValue,
    MemoryResources,
    PathMapping,
    PercentOrAbsolute,
    Secret,
    Volume,
)
from constructs import Construct

from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this service's config_pb2
from agentplane.net.peertls.config import (
    CENTRAL_SAMPLER_URI,
    GATEWAY_SESSIONS_URI,
    HISTORY_SERVICE_URI,
    SANDBOX_CONTROLLER_URI,
)
from agentplane.sampler import config_pb2
from agentplane.session_instructions.platform_instructions import SessionRuntime
from cluster.cdk8s import cilium, node_scheduling, public_web_pki
from cluster.cdk8s.agentplane import (
    actions,
    central_sampler,
    database,
    environment_service,
    history_service,
    llm_ingress,
    workload_tls,
)
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.platform_instructions import platform_instructions
from cluster.cdk8s.agentplane.service_workload import add_service_workload
from cluster.cdk8s.config_format import json_config
from cluster.cdk8s.forgejo_registry import image_automation
from cluster.cdk8s.probes import grpc_probe
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, Entity, NetworkPolicy
from cluster.cdk8s.service_ref import Port
from cluster.cdk8s.settings_file import SettingsFile

_IMAGE = f"{image_automation.GITLAB_REGISTRY}/agentplane-central-sampler:unset"
_LOGS_PATH = "/var/log/central-sampler"
# The shutdown budget must fit inside the Pod's 60-second termination grace.
_SHUTDOWN_DRAIN_SECONDS = 40
_SHUTDOWN_BUDGET_SECONDS = 55


def _http_body_capture(keep: bool | None, history_retention: str) -> config_pb2.HttpBodyCapture.ValueType | None:
    """Unset keep renders no key, which the sampler reads as keeping bodies."""
    if keep is None:
        return None
    if keep:
        return config_pb2.HTTP_BODY_CAPTURE_KEEP
    # Skip capture only when History discards bodies too.
    if history_retention == "none":
        return config_pb2.HTTP_BODY_CAPTURE_OMIT
    return config_pb2.HTTP_BODY_CAPTURE_RELEASE_AFTER_EXPORT


class CentralSampler(Construct):
    """Sampler replicas each host Sessions selected through the database lease."""

    def __init__(
        self,
        scope: Construct,
        id: str,
        env: Environment,
        *,
        database_url: EnvValue,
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
            environment_namespace=namespace,
            health_listen=f"0.0.0.0:{central_sampler.HEALTH_PORT}",
            listen_tls=peertls_config_pb2.ServerTLSListener(
                listen=f"0.0.0.0:{self.service.pod_port}",
                cert_file=workload_tls.CERT_FILE,
                key_file=workload_tls.KEY_FILE,
                client_ca_file=workload_tls.TRUST_BUNDLE_FILE,
            ),
            connections=dict(props.connections),
            actions=props.actions,
            models=dict(props.models),
            platform_instructions=platform_instructions(env, session_runtime=SessionRuntime.CENTRAL_SAMPLER).strip(),
            service_callers=[GATEWAY_SESSIONS_URI],
            admin_service_callers=props.admin_service_callers,
            code_mode_host="/usr/local/bin/codex-code-mode-host",
            # The sandbox exec-server resolves this binary through its normal PATH.
            executor_codex="codex",
            logs=_LOGS_PATH,
            history_target=self.history_ingress.authority,
            http_body_gc_batch_size=props.http_body_gc_batch_size,
            http_body_gc_interval_s=props.http_body_gc_interval_s,
            http_body_capture=_http_body_capture(props.keep_http_bodies_after_export, env.history_http_body_retention),
            history_tls=workload_tls.service_client_tls(HISTORY_SERVICE_URI, client_uri=CENTRAL_SAMPLER_URI),
            gateway_target=environment_service.environments_service(namespace).authority,
            gateway_tls=workload_tls.service_client_tls(SANDBOX_CONTROLLER_URI, client_uri=CENTRAL_SAMPLER_URI),
            # The sampler reads an unset flag as false; the file states it.
            direct_executor_insecure_localtest=False,
            max_live_sessions=props.max_live_sessions,
            context_source_writes=props.context_source_writes or None,
            event_block_v2_writes=props.event_block_v2_writes or None,
            history_export_page_entries=props.history_export_page_entries,
            history_export_pages_per_turn=props.history_export_pages_per_turn,
            history_export_coalesce_window_ms=props.history_export_coalesce_window_ms,
            history_export_coalesce_entries=props.history_export_coalesce_entries,
            event_block_profile=props.event_block_profile,
            rpc_timeout_seconds=props.rpc_timeout_seconds,
            database_operation_timeout_seconds=props.database_operation_timeout_seconds,
            executor_cleanup_timeout_seconds=props.executor_cleanup_timeout_seconds,
            interrupt_cleanup_timeout_seconds=props.interrupt_cleanup_timeout_seconds,
            history_export_timeout_seconds=props.history_export_timeout_seconds,
            effect_journal_timeout_seconds=props.effect_journal_timeout_seconds,
            executor_initialize_timeout_seconds=props.executor_initialize_timeout_seconds,
            executor_reconnect_timeout_seconds=props.executor_reconnect_timeout_seconds,
            provider_response_header_timeout_seconds=props.provider_response_header_timeout_seconds,
            provider_idle_timeout_seconds=props.provider_idle_timeout_seconds,
            provider_batch_events=props.provider_batch_events,
            provider_read_buffer_bytes=props.provider_read_buffer_bytes,
            provider_retry_initial_backoff_seconds=props.provider_retry_initial_backoff_seconds,
            provider_retry_max_backoff_seconds=props.provider_retry_max_backoff_seconds,
            provider_capacity_retry_window_seconds=props.provider_capacity_retry_window_seconds,
            provider_retry_window_seconds=props.provider_retry_window_seconds,
            provider_attempt_budget=props.provider_attempt_budget,
            lease_seconds=props.lease_seconds,
            turn_timeout_seconds=props.turn_timeout_seconds,
            shutdown_drain_seconds=_SHUTDOWN_DRAIN_SECONDS,
            shutdown_budget_seconds=_SHUTDOWN_BUDGET_SECONDS,
        )
        for group, routes in props.context_compatibility_groups.items():
            settings.context_compatibility_groups[group].extend(routes)
        settings_file = SettingsFile(
            self,
            "settings",
            metadata=ApiObjectMetadata(name=f"{central_sampler.NAME}-settings", namespace=namespace),
            content=json_config(settings, waive_required={"database_url"}),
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
            termination_grace=Duration.seconds(60),
            placement=placement,
            registry_secret_name=registry_secret_name,
            telemetry_enabled=True,
            go_memory_limit=True,
        )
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
            if not connection.auth.HasField("credential_file"):
                raise ValueError(f"connection {connection_name!r} has a Secret but no credential_file")
            credential_file = PurePosixPath(connection.auth.credential_file)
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
            environment_service.environments_service(namespace).egress(),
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
