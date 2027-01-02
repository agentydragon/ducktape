"""The MCP edge serving workload and permissions."""

from __future__ import annotations

from cdk8s import ApiObjectMetadata, Size
from cdk8s_plus_34 import (
    ContainerResources,
    Cpu,
    CpuResources,
    EnvValue,
    ImagePullPolicy,
    MemoryResources,
    PathMapping,
    Secret,
    Volume,
)
from constructs import Construct
from google.protobuf.duration_pb2 import Duration
from prometheus_operator_crds.com.coreos.monitoring import ServiceMonitor
from pydantic import AnyHttpUrl

from agentplane.mcp_edge import config_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this service's config_pb2
from agentplane.net.peertls.config import ACTIONS_URI, APP_URI, MCP_EDGE_URI, POLICY_CONTROLLER_URI
from agentplane.proto import database_pool_pb2
from cluster.cdk8s import cilium, node_scheduling
from cluster.cdk8s.agentplane import actions, app as app_component, database, docs, policy_controller, workload_tls
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.mcp_routes import add_public_route
from cluster.cdk8s.agentplane.service_workload import add_service_workload
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.gateway import https_route
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.probes import http_probe
from cluster.cdk8s.providers.cilium.network_policy import IngressRule, NetworkPolicy
from cluster.cdk8s.service_ref import Port, ServiceRef
from cluster.cdk8s.settings_file import SettingsFile

NAME = "mcp-edge"
CONFIG_FILE_ENV = "AGENTPLANE_MCP_EDGE_CONFIG_FILE"
DATABASE_URL_ENV = "AGENTPLANE_MCP_EDGE_DATABASE_URL"
_IMAGE = f"{image_automation.GITLAB_REGISTRY}/agentplane-mcp-edge:unset"
_SECRET_DIR = "/etc/agentplane-mcp"
_DEFAULT_MEMORY_REQUEST = Size.mebibytes(128)


def http_service(namespace: str) -> ServiceRef:
    """The HTTP listener: /mcp, OAuth, health and metrics."""
    return ServiceRef.for_app(namespace=namespace, name=NAME, port=Port(name="http", number=8081))


def tls_service(namespace: str) -> ServiceRef:
    """ConnectionService with an App service certificate and operator OIDC."""
    return ServiceRef.for_app(namespace=namespace, name=NAME, port=Port(name="grpc-tls", number=8443))


class McpEdge(Construct):
    """The workload and its scoped Kubernetes and network permissions."""

    def __init__(
        self,
        scope: Construct,
        id: str,
        env: Environment,
        *,
        database_url: EnvValue,
        tool_peers: tuple[peertls_config_pb2.ToolPeer, ...] = (),
        placement: node_scheduling.Placement | None = node_scheduling.HIL_OVH,
        registry_secret_name: str | None = image_automation.GITLAB_PULL_SECRET,
        image_pull_policy: ImagePullPolicy = ImagePullPolicy.ALWAYS,
        memory_request: Size = _DEFAULT_MEMORY_REQUEST,
    ) -> None:
        super().__init__(scope, id)
        self.env = env
        self.http = http_service(env.namespace)
        self.tls = tls_service(env.namespace)
        props = env.mcp_edge

        variables = {DATABASE_URL_ENV: database_url}
        workload = add_service_workload(
            self,
            env,
            serves=[self.http, self.tls],
            container=NAME,
            image=_IMAGE,
            image_pull_policy=image_pull_policy,
            env_variables=variables,
            readiness=http_probe("/readyz", port=self.http.pod_port, initial_delay_seconds=3),
            liveness=http_probe("/healthz", port=self.http.pod_port, initial_delay_seconds=20),
            startup=http_probe(
                "/healthz", port=self.http.pod_port, initial_delay_seconds=0, period_seconds=5, failure_threshold=60
            ),
            resources=ContainerResources(
                cpu=CpuResources(request=Cpu.millis(50)),
                memory=MemoryResources(request=memory_request, limit=Size.mebibytes(512)),
            ),
            placement=placement,
            telemetry_enabled=True,
            registry_secret_name=registry_secret_name,
            go_memory_limit=True,
        )
        if props.oauth_secret_name is not None:
            oauth_secret = Secret.from_secret_name(self, "oauth-secret", props.oauth_secret_name)
            oauth_volume = Volume.from_secret(
                self,
                "oauth-volume",
                oauth_secret,
                default_mode=0o440,
                items={"client-secret": PathMapping(path="client-secret"), "oauth": PathMapping(path="oauth")},
            )
            workload.container.mount(_SECRET_DIR, oauth_volume, read_only=True)
        serving_tls = workload_tls.service_certificate(
            self, env, container=workload.container, name=NAME, uri=MCP_EDGE_URI
        )
        settings_contract = config_pb2.Settings(
            database_pool=database_pool_pb2.DatabasePool(max_open=6, max_idle=4),
            rpc=serving_tls.spiffe_listener(self.tls.pod_port),
            operator_services=[APP_URI],
            actions_tls=serving_tls.client_tls(ACTIONS_URI, client_uri=MCP_EDGE_URI),
            tool_peers=tool_peers,
            actions_target=actions.service(env.namespace).authority,
            docs_url=f"http://{docs.http_service(env.namespace).authority}",
            docs_timeout=Duration(seconds=10),
            tool_list_timeout=Duration(seconds=3),
            watch_write_timeout=Duration(seconds=5),
            client_metadata_timeout=Duration(seconds=10),
            upstream_timeout=Duration(seconds=10),
            policy_service=peertls_config_pb2.PolicyServicePeer(
                target=policy_controller.tls_service(env.namespace).authority,
                tls=serving_tls.client_tls(POLICY_CONTROLLER_URI, client_uri=MCP_EDGE_URI),
            ),
            oauth_file=f"{_SECRET_DIR}/oauth" if props.oauth_secret_name is not None else None,
            host="0.0.0.0",
            http_port=self.http.pod_port,
            operator_oidc=props.operator_oidc,
            # The SVID above maps to the `connection` claim kind in claim_owner_kinds (policy_controller.py).
            identity_claims=config_pb2.IdentityClaims(
                mode="on", call_timeout=Duration(seconds=5), sync_period=Duration(seconds=60)
            ),
            max_wait=Duration(seconds=30),
            direct_wait=Duration(seconds=30),
        )
        settings = SettingsFile(
            self,
            "settings",
            metadata=ApiObjectMetadata(name=f"{NAME}-settings", namespace=env.namespace),
            content=yaml_config(settings_contract),
            path="/etc/agentplane-mcp-edge/settings.yaml",
        )
        settings.mount_into(workload.container, env=CONFIG_FILE_ENV)

    def add_platform_resources(self) -> None:
        namespace = self.env.namespace
        hostname = self.env.mcp_edge.hostname
        if hostname is not None:
            add_public_route(self, endpoint=self.http, hostname=hostname)
        action_hostname = self.env.actions.hostname
        client_metadata = self.env.actions.mcp_client_metadata
        if action_hostname is not None:
            if client_metadata is None:
                raise ValueError("Action Service hostname needs client metadata")
            metadata_url = AnyHttpUrl(client_metadata.url)
            if metadata_url.host != action_hostname or metadata_url.port != 443:
                raise ValueError("mcp_client_metadata.url must use this Action Service's HTTPS hostname")
            assert metadata_url.path is not None
            https_route(
                self,
                "action-client-metadata-route",
                metadata=ApiObjectMetadata(name=f"{actions.NAME}-mcp", namespace=namespace),
                hostnames=[action_hostname],
                backend=self.http,
                paths=(metadata_url.path,),
                timeout="3600s",
            )
        elif client_metadata is not None:
            raise ValueError("mcp_client_metadata needs an Action Service hostname to publish it")
        NetworkPolicy(
            self,
            "networkpolicy",
            metadata=ApiObjectMetadata(name=NAME, namespace=namespace),
            endpoint_selector=self.tls.pods.selector,
            ingress=[
                *(
                    [IngressRule.from_gateway(self.http.pod_port)]
                    if hostname is not None or action_hostname is not None
                    else []
                ),
                app_component.service(namespace).pods.admit(self.tls.pod_port),
                cilium.SCRAPERS.admit(self.http.pod_port),
            ],
            egress=[
                cilium.dns_egress(resolves=["*"]),
                database.egress(self.env),
                actions.service(namespace).egress(),
                docs.http_service(namespace).egress(),
                policy_controller.tls_service(namespace).egress(),
                *self.env.mcp_edge.extra_egress,
            ],
        )
        NetworkPolicy(
            self,
            "docs-ingress",
            metadata=ApiObjectMetadata(name="docs-from-mcp-edge", namespace=namespace),
            endpoint_selector=docs.http_service(namespace).pods.selector,
            ingress=[self.http.pods.admit(docs.http_service(namespace).pod_port)],
        )
        ServiceMonitor(
            self,
            "service-monitor",
            metadata=ApiObjectMetadata(name=NAME, namespace=namespace),
            spec=self.http.service_monitor_spec(),
        )
