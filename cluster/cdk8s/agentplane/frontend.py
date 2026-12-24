"""The static browser shell, routed beside the app API on the same public origin."""

from cdk8s import ApiObjectMetadata, Size
from cdk8s_plus_34 import ConfigMap, ContainerResources, Cpu, CpuResources, MemoryResources, Volume, k8s
from constructs import Construct

from cluster.cdk8s import cilium, node_scheduling
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.service_workload import add_service_workload
from cluster.cdk8s.gateway import https_route
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.probes import http_probe
from cluster.cdk8s.providers.cilium.network_policy import IngressRule, NetworkPolicy
from cluster.cdk8s.service_ref import Port, ServiceRef

NAME = "frontend"
_IMAGE = f"{image_automation.GITLAB_REGISTRY}/agentplane-frontend"
_PORT = Port(name="http", number=8080)


def service(namespace: str) -> ServiceRef:
    return ServiceRef.for_app(namespace=namespace, name=NAME, port=_PORT)


def peers(namespace: str) -> ServiceRef:
    """Every ready frontend Pod by its own address: a headless Service, re-resolved by nginx."""
    return ServiceRef(name=f"{NAME}-peers", port=_PORT, pods=service(namespace).pods)


class Frontend(Construct):
    """Static files without API credentials or Kubernetes access. Its only outbound connections go to
    its peer Pods, for a chunk it lacks while two builds roll (serving/default.conf)."""

    def __init__(self, scope: Construct, id: str, env: Environment) -> None:
        super().__init__(scope, id)
        self.env = env
        if env.app is None:
            raise ValueError("Frontend construction requires App configuration")
        self.props = env.app
        self.service = service(env.namespace)
        workload = add_service_workload(
            self,
            env,
            serves=[self.service],
            container=NAME,
            image=f"{_IMAGE}:unset",  # image-pins/ supplies the independently published frontend tag.
            readiness=http_probe("/healthz", port=self.service.pod_port, initial_delay_seconds=1),
            liveness=http_probe("/healthz", port=self.service.pod_port, initial_delay_seconds=5),
            resources=ContainerResources(
                cpu=CpuResources(request=Cpu.millis(10)),
                memory=MemoryResources(request=Size.mebibytes(32), limit=Size.mebibytes(128)),
            ),
            placement=node_scheduling.HIL_OVH,
            registry_secret_name=image_automation.GITLAB_PULL_SECRET,
            automount_service_account_token=False,
            read_only_root_filesystem=True,
        )
        workload.container.mount("/tmp", Volume.from_empty_dir(self, "tmp", "tmp"))
        self.peers = peers(env.namespace)
        k8s.KubeService(
            self,
            "peers-service",
            metadata=k8s.ObjectMeta(name=self.peers.name, namespace=env.namespace, labels=self.peers.labels),
            spec=k8s.ServiceSpec(
                cluster_ip="None",
                selector=workload.deployment.match_labels,
                ports=[self.peers.k8s_service_port()],
                # A new Pod is named before it is Ready, so the old Pods know it by the time the Gateway
                # sends it the first page. A peer that does not answer yet is skipped.
                publish_not_ready_addresses=True,
            ),
        )
        # Replaces the image's own peers.conf, which names only the Pod itself. nginx resolves the
        # kube-dns name once, at startup, then the peers every 5 seconds.
        peers_conf = (
            "upstream frontend_peers {\n"
            "    zone frontend_peers 64k;\n"
            "    resolver kube-dns.kube-system.svc.cluster.local valid=5s ipv6=off;\n"
            f"    server {self.peers.authority} resolve;\n"
            "}\n"
        )
        config = ConfigMap(
            self,
            "peers",
            metadata=ApiObjectMetadata(name=self.peers.name, namespace=env.namespace),
            data={"peers.conf": peers_conf},
        )
        workload.container.mount(
            "/etc/nginx/peers", Volume.from_config_map(self, "peers-volume", config), read_only=True
        )

    def add_platform_resources(self) -> None:
        # Exact root matches preserve existing root-level API URLs. The UI uses /#/ routes.
        # /chunks holds the bundle's hashed files (devinfra/js/vite_bundle.config.mjs names them).
        https_route(
            self,
            "httproute",
            metadata=ApiObjectMetadata(name=NAME, namespace=self.env.namespace),
            hostnames=[self.props.hostname],
            backend=self.service,
            paths=["/", "/index.html", "/main.js", "/main.css", "/sw.js", "/favicon.svg"],
            path_prefix="/chunks",
        )
        NetworkPolicy(
            self,
            "networkpolicy",
            metadata=ApiObjectMetadata(name=NAME, namespace=self.env.namespace),
            endpoint_selector=self.service.pods.selector,
            ingress=[IngressRule.from_gateway(self.service.pod_port), self.peers.pods.admit(self.peers.pod_port)],
            egress=[cilium.dns_egress(), self.peers.egress()],
        )
