"""Static, public Agentplane workflow guides."""

from cdk8s import ApiObjectMetadata, Size
from cdk8s_plus_34 import ConfigMap, ContainerResources, Cpu, CpuResources, MemoryResources, PathMapping, Volume
from constructs import Construct
from python.runfiles import Runfiles

from agentplane.net.peertls.config import DOCS_URI
from cluster.cdk8s import node_scheduling
from cluster.cdk8s.agentplane import egress, workload_tls
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.service_workload import add_service_workload
from cluster.cdk8s.probes import http_probe
from cluster.cdk8s.providers.cilium.network_policy import NetworkPolicy, deny_all_egress
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef

NAME = "docs"
URI = DOCS_URI
_IMAGE = "mirror.gcr.io/nginxinc/nginx-unprivileged:1.31-alpine@sha256:c3bcf3d1a53a027bfa515b9fe4fbbe7bf6b791476a5af853de439ad494b145bd"
_LABELS = (("app.kubernetes.io/name", NAME),)


def http_service(namespace: str) -> ServiceRef:
    return ServiceRef(name=NAME, port=Port(name="http", number=8080), pods=Pods(namespace, _LABELS))


def tls_service(namespace: str) -> ServiceRef:
    return ServiceRef(name=NAME, port=Port(name="https", number=8443), pods=Pods(namespace, _LABELS))


# The public files are a ConfigMap, so a guide update rolls out with the manifests and doesn't
# require a custom image. nginx accepts TLS on the first-party route and plaintext from MCP Edge.
_NGINX = """server {
    listen 8080;
    listen 8443 ssl;
    ssl_certificate /run/agentplane/workload-tls/tls.crt;
    ssl_certificate_key /run/agentplane/workload-tls/tls.key;
    root /usr/share/nginx/html;
    default_type text/plain;
    add_header Cache-Control "no-store" always;
    location = /healthz { return 200 "ok\\n"; }
    location / { try_files $uri =404; }
}
"""


class Docs(Construct):
    def __init__(
        self,
        scope: Construct,
        id: str,
        env: Environment,
        *,
        image: str = _IMAGE,
        placement: node_scheduling.Placement | None = node_scheduling.HIL_OVH,
    ) -> None:
        super().__init__(scope, id)
        http = http_service(env.namespace)
        tls = tls_service(env.namespace)
        workload = add_service_workload(
            self,
            env,
            serves=[http, tls],
            container=NAME,
            image=image,
            readiness=http_probe("/healthz", port=http.pod_port, initial_delay_seconds=1),
            liveness=http_probe("/healthz", port=http.pod_port, initial_delay_seconds=5),
            resources=ContainerResources(
                cpu=CpuResources(request=Cpu.millis(10)),
                memory=MemoryResources(request=Size.mebibytes(32), limit=Size.mebibytes(128)),
            ),
            placement=placement,
            automount_service_account_token=False,
            read_only_root_filesystem=True,
        )
        workload.container.mount("/tmp", Volume.from_empty_dir(self, "tmp", "tmp"))
        workload_tls.service_certificate(self, env, container=workload.container, name=NAME, uri=URI)
        root = Runfiles.CreateOrRaise().root() / "ducktape/agentplane"
        pages = {name: (root / "guides" / name).read_text(encoding="utf-8") for name in ("index.md", "platform.md")}
        paths = {name: PathMapping(path=name) for name in pages}
        for family, directory in (
            ("actions", "action_service/docs/agents"),
            ("egress", "egress/docs/agents"),
            ("notifications", "notification_service/docs/agents"),
        ):
            for file in (root / directory).iterdir():
                if file.is_file():
                    key = f"{family}-{file.name}"
                    pages[key] = file.read_text(encoding="utf-8")
                    paths[key] = PathMapping(path=f"{family}/{file.name}")
            # Already-running clients still fetch llms.txt. Serve the same bytes at both paths.
            pages[f"{family}-llms.txt"] = pages[f"{family}-index.md"]
            paths[f"{family}-llms.txt"] = PathMapping(path=f"{family}/llms.txt")
        index = ConfigMap(
            self, "pages", metadata=ApiObjectMetadata(name="docs-pages", namespace=env.namespace), data=pages
        )
        workload.container.mount(
            "/usr/share/nginx/html", Volume.from_config_map(self, "pages-volume", index, items=paths), read_only=True
        )
        config = ConfigMap(
            self,
            "nginx",
            metadata=ApiObjectMetadata(name="docs-nginx", namespace=env.namespace),
            data={"default.conf": _NGINX},
        )
        workload.container.mount(
            "/etc/nginx/conf.d", Volume.from_config_map(self, "nginx-volume", config), read_only=True
        )
        NetworkPolicy(
            self,
            "networkpolicy",
            metadata=ApiObjectMetadata(name=NAME, namespace=env.namespace),
            endpoint_selector=http.pods.selector,
            ingress=[egress.proxy(env.namespace).pods.admit(tls.pod_port)],
            egress_deny=deny_all_egress(),
        )
        NetworkPolicy(
            self,
            "proxy-egress",
            metadata=ApiObjectMetadata(name="docs-from-egress", namespace=env.namespace),
            endpoint_selector=egress.proxy(env.namespace).pods.selector,
            egress=[tls.egress()],
        )
