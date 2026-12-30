"""The Zot OCI pull-through cache: its Namespace, persistent volume, Deployment
(Zot plus the nginx basic-auth sidecar), Service, HTTPRoute and ServiceMonitor.

Hand-written beside this module: `config.json`, `public-auth-proxy.conf` and
`puller-credential.sops.yaml`.
"""

from __future__ import annotations

from pathlib import Path

from cdk8s import ApiObjectMetadata, App, Chart
from cdk8s_plus_34 import k8s
from prometheus_operator_crds.com.coreos.monitoring import ServiceMonitor

from cluster.cdk8s import namespaces, node_scheduling, piraeus_storage
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.flux import ConfigMapArgs, GeneratorOptions, write_kustomization
from cluster.cdk8s.gateway import https_route
from cluster.cdk8s.generation import copy_source_file, write_charts
from cluster.cdk8s.manifest_roots import HAND_WRITTEN_ROOT
from cluster.cdk8s.namespaces import Vpa
from cluster.cdk8s.providers.prometheus_operator.service_monitor import Endpoint
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef
from cluster.cdk8s.volume_claim import volume_claim

OUTPUT_DIR = f"{HAND_WRITTEN_ROOT}/oci-cache"
_NAMESPACE = "oci-cache"
_NAME = "zot"
_ZOT_CONFIG_MAP = "oci-cache-zot-config"
_PROXY_CONFIG_MAP = "oci-cache-public-auth-proxy"
_PODS = Pods.for_app(namespace=_NAMESPACE, name=_NAME)
# Zot's plain-HTTP registry on the `oci-cache` Service, where in-cluster Docker mirrors point.
HTTP = ServiceRef(name=_NAMESPACE, port=Port(name="http", number=80), pods=_PODS, target_port=5000)
# The nginx sidecar's authenticated port on the same Service.
_PUBLIC_AUTH = ServiceRef(name=_NAMESPACE, port=Port(name="public-auth", number=8080), pods=_PODS)


def _tcp_probe(port: str, *, initial_delay_seconds: int, period_seconds: int) -> k8s.Probe:
    return k8s.Probe(
        tcp_socket=k8s.TcpSocketAction(port=k8s.IntOrString.from_string(port)),
        initial_delay_seconds=initial_delay_seconds,
        period_seconds=period_seconds,
    )


def _deployment(chart: Chart) -> None:
    # One writer: BoltDB and its corresponding blob files live on the same volume.
    volume_claim(
        chart,
        "cache-pvc",
        name="zot-cache",
        namespace=_NAMESPACE,
        storage_class=piraeus_storage.HDD_REPLICATED,
        size="100Gi",
        annotations={"kustomize.toolkit.fluxcd.io/prune": "disabled"},
    )
    k8s.KubeDeployment(
        chart,
        "deployment",
        metadata=k8s.ObjectMeta(
            name=_NAME,
            namespace=_NAMESPACE,
            labels=_PODS.selector,
            annotations={
                "description": (
                    "Zot OCI pull-through cache. On-demand mirror for docker.io, ghcr.io, quay.io,"
                    " registry.k8s.io and gcr.io addressed by path prefix (/docker-hub, /ghcr, /quay, /k8s,"
                    " /gcr). Content and local BoltDB indexes share a replicated Piraeus filesystem. The"
                    " in-cluster Service is"
                    " intentionally unauthenticated for Docker registry-mirror compatibility; the public"
                    " endpoint is authenticated by the nginx sidecar."
                )
            },
        ),
        spec=k8s.DeploymentSpec(
            replicas=1,
            strategy=k8s.DeploymentStrategy(type="Recreate"),
            selector=k8s.LabelSelector(match_labels=_PODS.selector),
            template=k8s.PodTemplateSpec(
                metadata=k8s.ObjectMeta(labels=_PODS.selector),
                spec=k8s.PodSpec(
                    automount_service_account_token=False,
                    # The replicated HDD class permits remote access only within hil-ovh.
                    node_selector=node_scheduling.HIL_OVH_NODE_SELECTOR,
                    security_context=k8s.PodSecurityContext(
                        fs_group=65532, seccomp_profile=k8s.SeccompProfile(type="RuntimeDefault")
                    ),
                    containers=[
                        k8s.Container(
                            name=_NAME,
                            image="ghcr.io/project-zot/zot-linux-amd64:v2.1.23",
                            image_pull_policy="IfNotPresent",
                            args=["serve", "/etc/zot/config.json"],
                            ports=[HTTP.k8s_container_port()],
                            volume_mounts=[
                                k8s.VolumeMount(name="config", mount_path="/etc/zot", read_only=True),
                                k8s.VolumeMount(name="cache", mount_path="/var/lib/zot"),
                            ],
                            resources=container_resources(
                                cpu="50m", memory="128Mi", cpu_limit="1", memory_limit="512Mi"
                            ),
                            # TCP probe only confirms Zot is listening. Pull-through behavior is
                            # covered by the README smoke tests.
                            readiness_probe=_tcp_probe(HTTP.port.name, initial_delay_seconds=5, period_seconds=10),
                            liveness_probe=_tcp_probe(HTTP.port.name, initial_delay_seconds=20, period_seconds=20),
                            security_context=k8s.SecurityContext(
                                allow_privilege_escalation=False,
                                run_as_non_root=True,
                                run_as_user=65532,
                                run_as_group=65532,
                                read_only_root_filesystem=True,
                                capabilities=k8s.Capabilities(drop=["ALL"]),
                            ),
                        ),
                        # Public basic-auth wrapper. Zot itself must stay unauthenticated on the
                        # in-cluster Service because dockerd's Docker Hub registry-mirror probe
                        # does not send client Docker-config credentials for the mirror host.
                        k8s.Container(
                            name="public-auth-proxy",
                            image="nginxinc/nginx-unprivileged:1.31-alpine",
                            ports=[_PUBLIC_AUTH.k8s_container_port()],
                            volume_mounts=[
                                k8s.VolumeMount(
                                    name="public-auth-config", mount_path="/etc/nginx/conf.d", read_only=True
                                ),
                                k8s.VolumeMount(name="public-auth", mount_path="/etc/nginx/auth", read_only=True),
                            ],
                            resources=container_resources(cpu="10m", memory="32Mi", memory_limit="64Mi"),
                            readiness_probe=_tcp_probe(
                                _PUBLIC_AUTH.port.name, initial_delay_seconds=5, period_seconds=10
                            ),
                            liveness_probe=_tcp_probe(
                                _PUBLIC_AUTH.port.name, initial_delay_seconds=20, period_seconds=20
                            ),
                            security_context=k8s.SecurityContext(
                                allow_privilege_escalation=False,
                                run_as_non_root=True,
                                run_as_user=101,
                                run_as_group=101,
                                capabilities=k8s.Capabilities(drop=["ALL"]),
                            ),
                        ),
                    ],
                    volumes=[
                        k8s.Volume(name="config", config_map=k8s.ConfigMapVolumeSource(name=_ZOT_CONFIG_MAP)),
                        k8s.Volume(
                            name="public-auth-config", config_map=k8s.ConfigMapVolumeSource(name=_PROXY_CONFIG_MAP)
                        ),
                        k8s.Volume(
                            name="public-auth",
                            secret=k8s.SecretVolumeSource(
                                secret_name="puller-credential", items=[k8s.KeyToPath(key="htpasswd", path="htpasswd")]
                            ),
                        ),
                        k8s.Volume(
                            name="cache",
                            persistent_volume_claim=k8s.PersistentVolumeClaimVolumeSource(claim_name="zot-cache"),
                        ),
                    ],
                ),
            ),
        ),
    )


def chart(app: App) -> Chart:
    chart = Chart(app, _NAMESPACE, disable_resource_name_hashes=True)
    namespaces.namespace(chart, "namespace", name=_NAMESPACE, vpa=Vpa.AUTO)
    _deployment(chart)
    k8s.KubeService(
        chart,
        "service",
        metadata=k8s.ObjectMeta(name=HTTP.name, namespace=_NAMESPACE, labels=HTTP.labels),
        spec=k8s.ServiceSpec(
            selector=HTTP.pods.selector,
            ports=[
                # Exposed on 80 (→ container 5000) for conventional registry addressing by
                # unrestricted consumers. NOTE: this does NOT let a port-restricted egress
                # policy reach the mirror on :80 — Cilium's socket-LB enforces egress on the
                # backend targetPort (5000), not this Service port. So haku-gitlab-ci's
                # force-proxy egress allows 5000 explicitly (see haku_gitlab_ci/runner.py).
                # Plain HTTP.
                HTTP.k8s_service_port(),
                # Authenticated public entrypoint. The HTTPRoute for oci-cache.allegedly.works
                # targets this port; in-cluster Docker mirrors must use the unauthenticated
                # `http` port above.
                _PUBLIC_AUTH.k8s_service_port(),
            ],
        ),
    )
    https_route(
        chart,
        "httproute",
        metadata=ApiObjectMetadata(
            name=_NAMESPACE,
            namespace=_NAMESPACE,
            annotations={
                "description": (
                    "Authenticated public endpoint for the Zot pull-through cache. The cluster-gateway"
                    " terminates TLS for *.allegedly.works; this route targets the nginx sidecar on Service"
                    " port 8080, which enforces the puller-credential htpasswd before proxying to Zot."
                )
            },
        ),
        hostnames=["oci-cache.allegedly.works"],
        backend=_PUBLIC_AUTH,
        hsts=False,
        listener=None,
    )
    ServiceMonitor(
        chart,
        "servicemonitor",
        metadata=ApiObjectMetadata(
            name=_NAME,
            namespace=_NAMESPACE,
            annotations={"description": "Zot OCI-cache application metrics scraped into Mimir by Alloy."},
        ),
        spec=HTTP.service_monitor_spec(Endpoint.plain(port=HTTP.port.name, scrape_timeout="10s")),
    )
    return chart


def write_manifests(root: Path) -> None:
    zot_config = copy_source_file(root, OUTPUT_DIR, "cluster/cdk8s/oci_cache/config.json")
    proxy_config = copy_source_file(root, OUTPUT_DIR, "cluster/cdk8s/oci_cache/public-auth-proxy.conf")
    write_kustomization(
        root / OUTPUT_DIR,
        namespace=_NAMESPACE,
        resources=[
            write_charts(root, OUTPUT_DIR, chart),
            copy_source_file(root, OUTPUT_DIR, "cluster/cdk8s/oci_cache/puller-credential.sops.yaml"),
        ],
        # Stable names; Reloader (`autoReloadAll`, cluster/cdk8s/reloader.py) restarts Zot on config change.
        generator_options=GeneratorOptions(disable_name_suffix_hash=True),
        config_map_generator=[
            ConfigMapArgs(name=_ZOT_CONFIG_MAP, namespace=None, files=[zot_config]),
            ConfigMapArgs(name=_PROXY_CONFIG_MAP, namespace=None, files=[proxy_config]),
        ],
    )
