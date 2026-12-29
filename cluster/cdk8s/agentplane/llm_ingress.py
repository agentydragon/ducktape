"""The authenticated byte-streaming ingress between Agentplane central egress and the
shared LiteLLM deployment.
"""

from __future__ import annotations

from pathlib import PurePosixPath

from cdk8s import ApiObjectMetadata, Duration, Size
from cdk8s_plus_34 import ConfigMap, ContainerResources, Cpu, CpuResources, EnvValue, MemoryResources, Probe, Volume
from constructs import Construct
from pydantic import AnyHttpUrl

from agentplane.llm_ingress import config_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this service's config_pb2
from agentplane.net.peertls.config import CENTRAL_SAMPLER_URI, LLM_INGRESS_URI, POLICY_CONTROLLER_URI
from cluster.cdk8s import cilium, node_scheduling, public_web_pki
from cluster.cdk8s.agentplane import central_sampler, policy_controller, workload_tls
from cluster.cdk8s.agentplane.codex_models import codex_catalog
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.service_workload import add_service_workload
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.litellm import endpoint as litellm
from cluster.cdk8s.probes import TlsGrpcHealth
from cluster.cdk8s.providers.cilium.network_policy import NetworkPolicy
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef
from cluster.cdk8s.settings_file import SettingsFile

_PLACEHOLDER_TAG = "unset"  # always overridden by image-pins/kustomization.yaml
_NAME = "llm-ingress"
_IMAGE_NAME = f"{image_automation.GITLAB_REGISTRY}/agentplane-llm-ingress"
# The Codex catalog is its own ConfigMap, so a catalog edit does not change the settings file.
CONFIG_FILE_ENV = "AGENTPLANE_LLM_INGRESS_CONFIG_FILE"
LITELLM_KEY_ENV = "AGENTPLANE_LLM_INGRESS_LITELLM_KEY"
_CODEX_CATALOG_PATH = PurePosixPath("/etc/agentplane-llm-ingress-codex/codex_models.json")
# One per resident sampler Session on a WebSocket route, and one per native Codex thread whose
# provider has `supports_websockets`; HTTP forwarding keeps its own slots.
# A socket costs the ingress a goroutine pair and two connections, so the cap is sized for every open
# Codex thread at once; a handshake over it waits for slot_wait_timeout, gets 502 and its Session falls back to HTTP.
_MAX_WEBSOCKETS = 200


# The ingress reads a call's body to find its LLM route, so it holds up to this much per call until the call is
# sent. Anthropic's Messages API takes requests up to 32 MB.
_MAX_ROUTE_BODY_BYTES = 32 << 20

_DEFAULT_MEMORY_REQUEST = Size.mebibytes(128)
_DEFAULT_MEMORY_LIMIT = Size.mebibytes(512)


def service(namespace: str) -> ServiceRef:
    """The LLM ingress in one environment's namespace."""
    return ServiceRef.for_app(namespace=namespace, name=_NAME, port=Port(name="rpc", number=8080))


def proxied_url(namespace: str) -> str:
    """The LLM ingress as a workload dials it through the egress proxy, which matches the host on the
    exact string its policy names."""
    llm = service(namespace)
    return f"http://{llm.authority}"


class LlmIngress(Construct):
    """The LLM ingress's service workload and settings ConfigMap.
    Fleet Cilium policy is added separately.
    """

    def __init__(
        self,
        scope: Construct,
        id: str,
        env: Environment,
        *,
        litellm_url: str = litellm.API_BASE,
        placement: node_scheduling.Placement | None = node_scheduling.HIL_OVH,
        registry_secret_name: str | None = image_automation.GITLAB_PULL_SECRET,
        memory_request: Size = _DEFAULT_MEMORY_REQUEST,
        memory_limit: Size | None = _DEFAULT_MEMORY_LIMIT,
    ) -> None:
        super().__init__(scope, id)
        self.env = env
        self.service = service(env.namespace)
        catalog = codex_catalog(env.llm_ingress.codex_routes)
        catalog_map = (
            None
            if catalog is None
            else ConfigMap(
                self,
                "codex-models",
                metadata=ApiObjectMetadata(name=f"{_NAME}-codex-models", namespace=env.namespace),
                data={_CODEX_CATALOG_PATH.name: catalog},
            )
        )
        health = TlsGrpcHealth(
            port=self.service.pod_port, ca_file=workload_tls.TRUST_BUNDLE_FILE, server_uri=LLM_INGRESS_URI
        )
        workload = add_service_workload(
            self,
            env,
            serves=[self.service],
            container="ingress",
            image=f"{_IMAGE_NAME}:{_PLACEHOLDER_TAG}",
            env_variables={
                "SSL_CERT_FILE": EnvValue.from_value(public_web_pki.CA_FILE),
                # The only real model credential in this service; runners never mount it.
                LITELLM_KEY_ENV: SecretRef(namespace=env.namespace, name=env.llm_ingress.litellm_key_secret_name)
                .key("api-key")
                .env_value(self, "litellm-key-secret"),
            },
            readiness=health.readiness(),
            # The independently pinned previous image does not know a named gRPC health service.
            # TCP liveness keeps both versions alive while the new readiness gate waits for Identity.
            liveness=Probe.from_tcp_socket(
                port=self.service.pod_port,
                initial_delay_seconds=Duration.seconds(20),
                period_seconds=Duration.seconds(30),
                timeout_seconds=Duration.seconds(5),
            ),
            resources=ContainerResources(
                cpu=CpuResources(request=Cpu.millis(50)),
                memory=MemoryResources(request=memory_request, limit=memory_limit),
            ),
            automount_service_account_token=False,
            tolerate_control_plane=True,
            placement=placement,
            telemetry_enabled=True,
            metrics_enabled=True,
            registry_secret_name=registry_secret_name,
            go_memory_limit=True,
        )
        public_web_pki.mount(self, workload.container)
        if catalog_map is not None:
            workload.container.mount(
                str(_CODEX_CATALOG_PATH.parent),
                Volume.from_config_map(self, "codex-models-volume", catalog_map),
                read_only=True,
            )
        serving_tls = workload_tls.service_certificate(
            self, env, container=workload.container, name=_NAME, uri=LLM_INGRESS_URI
        )
        static_settings = config_pb2.Settings(
            allowed_service_account_namespaces=[env.namespace],
            policy_service=peertls_config_pb2.PolicyServicePeer(
                target=policy_controller.tls_service(env.namespace).authority,
                tls=serving_tls.client_tls(POLICY_CONTROLLER_URI, client_uri=LLM_INGRESS_URI),
            ),
            central_sampler_services=([CENTRAL_SAMPLER_URI] if env.central_sampler is not None else []),
            log_llm_requests=env.llm_ingress.log_llm_requests,
            models=list(env.llm_ingress.models),
            attribution=env.llm_ingress.attribution,
            codex_model_catalog_file=None if catalog_map is None else str(_CODEX_CATALOG_PATH),
            litellm_url=str(AnyHttpUrl(litellm_url)),
            rpc=serving_tls.spiffe_listener(self.service.pod_port),
            forwarding=env.llm_ingress.forwarding,
            websockets=config_pb2.WebSockets(max_connections=_MAX_WEBSOCKETS),
            route_grants=config_pb2.RouteGrants(
                policy_namespace=env.namespace,
                mode=env.llm_ingress.route_grant_mode,
                max_body_bytes=_MAX_ROUTE_BODY_BYTES,
            ),
        )
        settings = SettingsFile(
            self,
            "settings",
            metadata=ApiObjectMetadata(name=f"{_NAME}-settings", namespace=env.namespace),
            content=yaml_config(static_settings),
            path="/etc/agentplane-llm-ingress/settings.yaml",
        )
        settings.mount_into(workload.container, env=CONFIG_FILE_ENV)

    def add_platform_resources(self) -> None:
        """Add fleet Cilium network admission."""
        self._add_network_policy()

    def _add_network_policy(self) -> None:
        # Existing proxy and sampler callers share the verified TLS listener.
        NetworkPolicy(
            self,
            "networkpolicy",
            metadata=ApiObjectMetadata(name=_NAME, namespace=self.env.namespace),
            endpoint_selector=self.service.pods.selector,
            ingress=[
                # egress.py imports this module, so the proxy's Pods are named here.
                Pods.for_app(namespace=self.env.namespace, name="egress").admit(self.service.pod_port),
                *(
                    [central_sampler.pods(self.env.namespace).admit(self.service.pod_port)]
                    if self.env.central_sampler is not None
                    else []
                ),
            ],
            egress=[
                cilium.dns_egress(),
                policy_controller.tls_service(self.env.namespace).egress(),
                litellm.SERVICE.k8s_egress(),
            ],
        )
