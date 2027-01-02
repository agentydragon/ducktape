"""Serve the rendered Agentplane workflow guides."""

from cdk8s import ApiObjectMetadata, Size
from cdk8s_plus_34 import ConfigMap, ContainerResources, Cpu, CpuResources, MemoryResources, PathMapping, Volume
from constructs import Construct
from google.protobuf.duration_pb2 import Duration
from python.runfiles import Runfiles

from agentplane.docs import config_pb2
from agentplane.identity.auth import delegation_pb2
from agentplane.net.peertls import config_pb2 as peertls_config
from agentplane.net.peertls.config import ACTIONS_URI, DOCS_URI, POLICY_CONTROLLER_URI
from cluster.cdk8s import cilium, node_scheduling
from cluster.cdk8s.agentplane import actions, egress, policy_controller, workload_tls
from cluster.cdk8s.agentplane.environment import Environment, ExposedServiceKey
from cluster.cdk8s.agentplane.service_workload import add_service_workload
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.probes import TlsGrpcHealth
from cluster.cdk8s.providers.cilium.network_policy import NetworkPolicy
from cluster.cdk8s.service_ref import Port, ServiceRef
from cluster.cdk8s.settings_file import SettingsFile

NAME = "docs"
URI = DOCS_URI
IMAGE = f"{image_automation.GITLAB_REGISTRY}/agentplane-docs:unset"
_GUIDE_DIRECTORY = "/var/lib/agentplane-docs"
_CONFIG_FILE_ENV = "AGENTPLANE_DOCS_CONFIG_FILE"


def grpc_service(namespace: str) -> ServiceRef:
    return ServiceRef.for_app(namespace=namespace, name=NAME, port=Port(name="grpc", number=8083))


# CLEANUP(added 2027-01-02): remove the legacy listeners and routes once no running
# Environment has a CLI that reads AGENTPLANE_DOCS_URL and every MCP Edge uses GetGuide.
def http_service(namespace: str) -> ServiceRef:
    return ServiceRef.for_app(namespace=namespace, name=NAME, port=Port(name="http", number=8080))


def tls_service(namespace: str) -> ServiceRef:
    return ServiceRef.for_app(namespace=namespace, name=NAME, port=Port(name="https", number=8443))


class Docs(Construct):
    def __init__(
        self,
        scope: Construct,
        id: str,
        env: Environment,
        *,
        placement: node_scheduling.Placement | None = node_scheduling.HIL_OVH,
        registry_secret_name: str | None = image_automation.GITLAB_PULL_SECRET,
    ) -> None:
        super().__init__(scope, id)
        http = http_service(env.namespace)
        tls = tls_service(env.namespace)
        rpc = grpc_service(env.namespace)
        policy = policy_controller.tls_service(env.namespace)
        offered = ExposedServiceKey.DOCS in env.actions.exposed_services
        action_caller = (
            actions.service(env.namespace).pods if offered and env.actions.exposed_caller_profile_id else None
        )
        health = TlsGrpcHealth(port=rpc.pod_port, ca_file=workload_tls.TRUST_BUNDLE_FILE, server_uri=URI)
        workload = add_service_workload(
            self,
            env,
            serves=[http, tls, rpc],
            container=NAME,
            image=IMAGE,
            readiness=health.readiness(),
            liveness=health.liveness(),
            startup=health.startup(),
            resources=ContainerResources(
                cpu=CpuResources(request=Cpu.millis(10)),
                memory=MemoryResources(request=Size.mebibytes(32), limit=Size.mebibytes(128)),
            ),
            placement=placement,
            registry_secret_name=registry_secret_name,
            automount_service_account_token=False,
            read_only_root_filesystem=True,
            go_memory_limit=True,
        )
        svid = workload_tls.service_certificate(self, env, container=workload.container, name=NAME, uri=URI)
        settings = config_pb2.Settings(
            rpc=svid.spiffe_listener(rpc.pod_port),
            policy_service=peertls_config.PolicyServicePeer(
                target=policy.authority, tls=svid.client_tls(POLICY_CONTROLLER_URI, client_uri=URI)
            ),
            namespaces=[env.namespace],
            service_delegation=delegation_pb2.ServiceDelegation(
                tool_hosts=True,
                actors=[delegation_pb2.ServiceDelegator(spiffe_id=ACTIONS_URI)] if action_caller is not None else [],
            )
            if offered
            else None,
            guide_directory=_GUIDE_DIRECTORY,
            max_guide_bytes=1 << 20,
            request_timeout=Duration(seconds=15),
            legacy_http=config_pb2.LegacyHTTP(
                listen_address=f":{http.pod_port}", tls_listen_address=f":{tls.pod_port}"
            ),
        )
        SettingsFile(
            self,
            "config",
            metadata=ApiObjectMetadata(name="docs-config", namespace=env.namespace),
            content=yaml_config(settings),
            path="/etc/agentplane-docs/config.yaml",
        ).mount_into(workload.container, env=_CONFIG_FILE_ENV)
        # The files are published independently of the binary.
        root = Runfiles.CreateOrRaise().root() / "ducktape/agentplane"
        pages = {name: (root / "guides" / name).read_text(encoding="utf-8") for name in ("index.md", "platform.md")}
        paths = {name: PathMapping(path=name) for name in pages}
        for family, directory in (
            ("actions", "action_service/docs/agents"),
            ("code_mode", "guides/code_mode"),
            ("egress", "egress/docs/agents"),
            ("notifications", "subscriptions/docs/agents"),
            ("platform", "guides/platform"),
        ):
            for file in (root / directory).glob("*.md"):
                if file.is_file():
                    key = f"{family}-{file.name}"
                    pages[key] = file.read_text(encoding="utf-8")
                    paths[key] = PathMapping(path=f"{family}/{file.name}")
        index = ConfigMap(
            self, "pages", metadata=ApiObjectMetadata(name="docs-pages", namespace=env.namespace), data=pages
        )
        workload.container.mount(
            _GUIDE_DIRECTORY, Volume.from_config_map(self, "pages-volume", index, items=paths), read_only=True
        )
        NetworkPolicy(
            self,
            "networkpolicy",
            metadata=ApiObjectMetadata(name=NAME, namespace=env.namespace),
            endpoint_selector=http.pods.selector,
            ingress=[
                egress.proxy(env.namespace).pods.admit(tls.pod_port, rpc.pod_port),
                *([action_caller.admit(rpc.pod_port)] if action_caller is not None else []),
            ],
            egress=[cilium.dns_egress(), policy.egress()],
        )
        NetworkPolicy(
            self,
            "proxy-egress",
            metadata=ApiObjectMetadata(name="docs-from-egress", namespace=env.namespace),
            endpoint_selector=egress.proxy(env.namespace).pods.selector,
            egress=[tls.egress(), rpc.egress()],
        )
        if action_caller is not None:
            NetworkPolicy(
                self,
                "actions-egress",
                metadata=ApiObjectMetadata(name="docs-from-actions", namespace=env.namespace),
                endpoint_selector=action_caller.selector,
                egress=[rpc.egress()],
            )
