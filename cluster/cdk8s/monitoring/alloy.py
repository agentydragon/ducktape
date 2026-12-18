"""Central and syslog Alloy releases, and the node-local Alloy DaemonSets.

Each node runs one node-local Alloy, configured for its OS: `alloy-talos` also receives Talos
host logs, `alloy-nixos` also reads the systemd journal. Design, state preservation and
verification are documented in docs/alloy.md.
"""

from __future__ import annotations

from collections.abc import Mapping

from cdk8s import ApiObjectMetadata, App, Chart
from cdk8s_plus_34 import ConfigMap, k8s
from flux_kustomize.io.fluxcd.toolkit.kustomize import KustomizationSpecHealthChecks
from prometheus_operator_crds.com.coreos.monitoring import (
    ServiceMonitor,
    ServiceMonitorSpec,
    ServiceMonitorSpecSelector,
)
from prometheus_operator_prometheusrule_crds.com.coreos.monitoring import PrometheusRule, PrometheusRuleSpec
from python.runfiles import Runfiles

from cluster.cdk8s import namespaces, node_scheduling, pod_policy
from cluster.cdk8s.agentplane import telemetry
from cluster.cdk8s.agentplane.namespaces import STAGING_NAMESPACE
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.flux import Kustomization, RenderedDirectory, flux_kustomization, flux_kustomization_depends_on_many
from cluster.cdk8s.helm import helm_release
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.monitoring import (
    alloy_endpoints as endpoints,
    alloy_node_collectors,
    grafana_helmrepository,
    loki_endpoints,
    mimir,
    ovh_dns_probes,
    tempo,
)
from cluster.cdk8s.monitoring.namespace import NAMESPACE
from cluster.cdk8s.providers.prometheus_operator.prometheus_rule import Rule, group
from cluster.cdk8s.providers.prometheus_operator.service_monitor import Endpoint
from cluster.cdk8s.service_ref import Pods
from cluster.cdk8s.vpa_policy import ContainerPolicy, ControlledValues

OUTPUT_DIR = f"{GENERATED_ROOT}/monitoring/alloy"
# One Alloy for every release. Chart 1.17.0's appVersion; keep `alloy_config` in
# devinfra/bazel/oci.MODULE.bazel on the same digest so the config tests run the deployed image.
_CHART_VERSION = "1.17.0"
_IMAGE_DIGEST = "sha256:b209f37fad4426ba7ce4bc9911a5b4db3d369502543558845c7d3699fd48fb74"  # v1.23.0
_IMAGE = f"docker.io/grafana/alloy:v1.23.0@{_IMAGE_DIGEST}"
# Alloy's own HTTP server: /metrics, /-/ready and the UI.
_HTTP_PORT = 12345
_CONFIG_KEY = "config.alloy"
_NODE_CONFIG_KEY = "node.alloy"
# Node-local disk for the per-node WAL and log positions, so a buffered outage survives a pod
# restart. Both OS collectors keep the path their predecessor `alloy-node` used.
_NODE_STORAGE_PATH = "/var/lib/alloy-node"
_SYSLOG_CONFIG_KEY = "syslog.alloy"
# Talos's `machine.logging.destinations` (cluster/terraform/main/logging.tf) streams service and
# kernel logs here. Host loopback keeps the receiver off the node's Nebula, LAN and public addresses.
_TALOS_LOG_LISTEN_ADDRESS = "127.0.0.1:13333"
# The sum of the two collectors each node-local Alloy replaced. Keep the metrics working set and
# Promtail's measured page-cache headroom; never reinstate its etcd-starving 128Mi cap
# (2026_06_19 incident).
_NODE_RESOURCES = container_resources(cpu="120m", memory="768Mi", memory_limit="2304Mi")
# CLEANUP(added 2026-12-17): Remove `_REPLACED`, `_after_replaced` and their uses once no Pod of
#   alloy-node, alloy-journal or vector-talos-logs remains (`kubectl get pods -A -l
#   'app.kubernetes.io/name in (alloy-node,alloy-journal)'` and `-n vector-talos-logs` are empty).
# The collectors the node-local DaemonSets replaced. A new node-local Pod waits for them to leave its node:
# they share its WAL, log positions and (on Talos) the log receiver's port.
_REPLACED = (
    ("monitoring", {"app.kubernetes.io/name": "alloy-node"}),
    ("monitoring", {"app.kubernetes.io/name": "alloy-journal"}),
    ("vector-talos-logs", {"app": "vector-talos-logs"}),
)
# Bound on all of optiplex's addresses, its fixed LAN address (`HOME_LAN.optiplex`) among them.
# The home switch sends here (`home_switch.py`).
SYSLOG_HOST_PORT = 514
_SYSLOG_LISTEN_PORT = 5514
# The AT&T gateway sends its firewall log here (`cluster/cdk8s/att_gateway_exporter`); its own
# port, so its lines get their own job.
GATEWAY_SYSLOG_HOST_PORT = 1514
_GATEWAY_SYSLOG_LISTEN_PORT = 5515
# What config.alloy's `sys.env` calls read.
_CONFIG_ENV = {
    "MIMIR_PUSH_URL": mimir.PUSH_URL,
    "MIMIR_GATEWAY_URL": mimir.GATEWAY_URL,
    "LOKI_PUSH_URL": loki_endpoints.PUSH_URL,
    "TEMPO_OTLP_GRPC_ENDPOINT": tempo.OTLP_GRPC_ENDPOINT,
    "OTLP_GRPC_LISTEN_ADDRESS": f"0.0.0.0:{endpoints.OTLP_GRPC.pod_port}",
    "OTLP_HTTP_LISTEN_ADDRESS": f"0.0.0.0:{endpoints.OTLP_HTTP.pod_port}",
}


def _after_replaced() -> k8s.Affinity:
    """Keep a node-local Pod Pending until no replaced collector runs on its node."""
    return k8s.Affinity(
        pod_anti_affinity=k8s.PodAntiAffinity(
            required_during_scheduling_ignored_during_execution=[
                k8s.PodAffinityTerm(
                    label_selector=k8s.LabelSelector(match_labels=labels),
                    namespaces=[namespace],
                    topology_key="kubernetes.io/hostname",
                )
                for namespace, labels in _REPLACED
            ]
        )
    )


# What node.alloy, pod-logs.alloy and the monitors they discover read from the API: pods and nodes,
# the kubelet's metrics, ServiceMonitor/PodMonitor targets, and the Secrets and ConfigMaps a monitor
# names for its credentials.
_NODE_COLLECTOR_ROLE = "alloy-node-collector"
_NODE_COLLECTOR_RULES = [
    k8s.PolicyRule(
        api_groups=[""],
        resources=["nodes", "pods", "services", "namespaces", "configmaps", "secrets"],
        verbs=["get", "list", "watch"],
    ),
    k8s.PolicyRule(api_groups=[""], resources=["nodes/metrics"], verbs=["get"]),
    k8s.PolicyRule(api_groups=["discovery.k8s.io"], resources=["endpointslices"], verbs=["get", "list", "watch"]),
    k8s.PolicyRule(
        api_groups=["monitoring.coreos.com"],
        resources=["servicemonitors", "podmonitors"],
        verbs=["get", "list", "watch"],
    ),
]


def _host_volume(name: str, path: str, kind: str) -> k8s.Volume:
    return k8s.Volume(name=name, host_path=k8s.HostPathVolumeSource(path=path, type=kind))


def _node_collector(
    chart: Chart,
    pods: Pods,
    config_map: ConfigMap,
    *,
    host_network: bool,
    listen_host: str,
    stability_level: str,
    env: list[k8s.EnvVar],
    host_mounts: tuple[tuple[str, str, str], ...],
    sidecar_volumes: list[k8s.Volume],
    sidecars: list[k8s.Container],
    node_selector: Mapping[str, str],
    tolerations: list[k8s.Toleration],
) -> None:
    """A node-local Alloy DaemonSet: pod logs, kubelet and node-local monitors, a WAL on the node.

    `host_mounts` (volume, host path, hostPath type) are mounted read-only into Alloy, at the same
    path, besides `/var/log/pods`.
    """
    name = pods.selector["app.kubernetes.io/name"]
    metadata = k8s.ObjectMeta(name=name, namespace=NAMESPACE, labels=pods.selector)
    k8s.KubeServiceAccount(chart, f"{name}-sa", metadata=metadata)
    k8s.KubeClusterRoleBinding(
        chart,
        f"{name}-binding",
        metadata=k8s.ObjectMeta(name=name, labels=pods.selector),
        role_ref=k8s.RoleRef(api_group="rbac.authorization.k8s.io", kind="ClusterRole", name=_NODE_COLLECTOR_ROLE),
        subjects=[k8s.Subject(kind="ServiceAccount", name=name, namespace=NAMESPACE)],
    )
    # Its scrape target, by Service name: rules.py's alerts select `service`, the dashboards `job`.
    k8s.KubeService(
        chart,
        f"{name}-service",
        metadata=metadata,
        spec=k8s.ServiceSpec(
            selector=pods.selector,
            ports=[
                k8s.ServicePort(
                    name="http-metrics", port=_HTTP_PORT, target_port=k8s.IntOrString.from_number(_HTTP_PORT)
                )
            ],
        ),
    )
    ServiceMonitor(
        chart,
        f"{name}-service-monitor",
        metadata=ApiObjectMetadata(name=name, namespace=NAMESPACE),
        spec=ServiceMonitorSpec(
            selector=ServiceMonitorSpecSelector(match_labels=pods.selector),
            endpoints=[Endpoint.plain(port="http-metrics")],
        ),
    )
    host_mounts = (("pod-logs", "/var/log/pods", "Directory"), *host_mounts)
    daemonset = k8s.KubeDaemonSet(
        chart,
        f"{name}-daemonset",
        metadata=k8s.ObjectMeta(
            name=name,
            namespace=NAMESPACE,
            labels=pods.selector,
            # The namespace default scales limits with requests: a VPA that had seen only a
            # crash loop gave alloy-nixos a 300Mi limit, and it spent ~20 cores in reclaim.
            # Size requests only, within bounds; the limit stays _NODE_RESOURCES'.
            annotations=namespaces.initial_request_annotations(
                ContainerPolicy(
                    container_name="alloy",
                    controlled_values=ControlledValues.REQUESTS_ONLY,
                    controlled_resources=("cpu", "memory"),
                    min_allowed={"cpu": "50m", "memory": "512Mi"},
                    max_allowed={"cpu": "1", "memory": "1536Mi"},
                )
            ),
        ),
        spec=k8s.DaemonSetSpec(
            selector=k8s.LabelSelector(match_labels=pods.selector),
            min_ready_seconds=10,
            template=k8s.PodTemplateSpec(
                metadata=k8s.ObjectMeta(
                    labels=pods.selector, annotations={"kubectl.kubernetes.io/default-container": "alloy"}
                ),
                spec=k8s.PodSpec(
                    service_account_name=name,
                    host_network=host_network,
                    dns_policy="ClusterFirstWithHostNet" if host_network else "ClusterFirst",
                    node_selector=dict(node_selector),
                    tolerations=tolerations,
                    affinity=_after_replaced(),
                    containers=[
                        k8s.Container(
                            name="alloy",
                            image=_IMAGE,
                            args=[
                                "run",
                                f"/etc/alloy/{_NODE_CONFIG_KEY}",
                                f"--storage.path={_NODE_STORAGE_PATH}",
                                f"--server.http.listen-addr={listen_host}:{_HTTP_PORT}",
                                f"--stability.level={stability_level}",
                                "--disable-reporting",
                            ],
                            env=[
                                k8s.EnvVar(name="MIMIR_PUSH_URL", value=mimir.PUSH_URL),
                                k8s.EnvVar(name="LOKI_PUSH_URL", value=loki_endpoints.PUSH_URL),
                                k8s.EnvVar(
                                    name="NODE_NAME",
                                    value_from=k8s.EnvVarSource(
                                        field_ref=k8s.ObjectFieldSelector(field_path="spec.nodeName")
                                    ),
                                ),
                                *env,
                            ],
                            ports=[k8s.ContainerPort(name="http-metrics", container_port=_HTTP_PORT)],
                            readiness_probe=k8s.Probe(
                                http_get=k8s.HttpGetAction(
                                    path="/-/ready", port=k8s.IntOrString.from_number(_HTTP_PORT)
                                ),
                                initial_delay_seconds=10,
                            ),
                            # Root reads every pod's log files and, on NixOS, the journal.
                            security_context=k8s.SecurityContext(run_as_user=0, read_only_root_filesystem=True),
                            resources=_NODE_RESOURCES,
                            volume_mounts=[
                                k8s.VolumeMount(name="config", mount_path="/etc/alloy", read_only=True),
                                k8s.VolumeMount(name="wal", mount_path=_NODE_STORAGE_PATH),
                                *(
                                    k8s.VolumeMount(name=volume, mount_path=path, read_only=True)
                                    for volume, path, _ in host_mounts
                                ),
                            ],
                        ),
                        *sidecars,
                    ],
                    volumes=[
                        k8s.Volume(name="config", config_map=k8s.ConfigMapVolumeSource(name=config_map.name)),
                        _host_volume("wal", _NODE_STORAGE_PATH, "DirectoryOrCreate"),
                        *(_host_volume(volume, path, kind) for volume, path, kind in host_mounts),
                        *sidecar_volumes,
                    ],
                ),
            ),
        ),
    )
    pod_policy.harden(daemonset)


def chart(app: App) -> Chart:
    chart = Chart(app, endpoints.CENTRAL_NAME, disable_resource_name_hashes=True)
    config_dir = Runfiles.CreateOrRaise().root() / "ducktape/cluster/cdk8s/monitoring"

    def fragment(name: str) -> str:
        return (config_dir / name).read_text()

    def make_config_map(release_name: str, key: str, *fragments: str) -> ConfigMap:
        name = f"{release_name}-config"
        config = fragment(key) + "".join(fragments)
        return ConfigMap(chart, name, metadata=ApiObjectMetadata(name=name, namespace=NAMESPACE), data={key: config})

    config_map = make_config_map(endpoints.CENTRAL_NAME, _CONFIG_KEY)
    node_fragments = (fragment("pod-logs.alloy"), "\n" + ovh_dns_probes.alloy_config())
    talos_config_map = make_config_map(
        alloy_node_collectors.TALOS_NAME,
        _NODE_CONFIG_KEY,
        *node_fragments,
        "\n" + fragment("talos-runtime.alloy"),
        "\n" + fragment("talos.alloy"),
    )
    nixos_config_map = make_config_map(
        alloy_node_collectors.NIXOS_NAME, _NODE_CONFIG_KEY, *node_fragments, "\n" + fragment("journal.alloy")
    )
    syslog_config_map = make_config_map(endpoints.SYSLOG_NAME, _SYSLOG_CONFIG_KEY)
    k8s.KubeClusterRole(
        chart, "node-collector-role", metadata=k8s.ObjectMeta(name=_NODE_COLLECTOR_ROLE), rules=_NODE_COLLECTOR_RULES
    )

    def release(name: str, *, values: dict[str, object]) -> None:
        # The central and syslog collectors: the same image as the node-local ones, each publishing
        # its own scrape target.
        helm_release(
            chart,
            name,
            NAMESPACE,
            repository=grafana_helmrepository.SOURCE_REF,
            chart="alloy",
            version=_CHART_VERSION,
            interval="30m",
            chart_interval="12h",
            values={**values, "image": {"digest": _IMAGE_DIGEST}, "serviceMonitor": {"enabled": True}},
        )

    release(
        endpoints.CENTRAL_NAME,
        values={
            "alloy": {
                "configMap": {"name": config_map.name, "key": _CONFIG_KEY, "create": False},
                "extraEnv": [{"name": name, "value": value} for name, value in _CONFIG_ENV.items()],
                # The Grafana Alloy chart reads extraPorts from .Values.alloy and reuses
                # them for both the Service and the container port list.
                "extraPorts": [
                    {"name": ref.port.name, "port": ref.port.number, "targetPort": ref.pod_port, "protocol": "TCP"}
                    for ref in (endpoints.OTLP_GRPC, endpoints.OTLP_HTTP)
                ],
            },
            "controller": {
                "type": "deployment",
                # Single replica is load-bearing, not just sizing: config.alloy's
                # `loki.source.kubernetes_events` watches events cluster-wide, so a second
                # replica ingests every event a second time. Scaling this up means scoping
                # or removing that component first.
                "replicas": 1,
                # Every cluster-wide metric reaches Mimir through this one pod, so it runs beside
                # Mimir: on a home node, a home WAN outage would cut off the whole cluster's metrics.
                "nodeSelector": node_scheduling.HIL_OVH_NODE_SELECTOR,
            },
        },
    )
    # Talos: the host network, because Talos streams its logs to host loopback. Pods on this node
    # stay reachable despite their NetworkPolicies (Cilium admits the local host by default,
    # `allow-localhost`; never set it to `policy`). Every address this Alloy serves must therefore
    # be loopback or the node's Nebula address, never 0.0.0.0: Talos's host firewall admits `world`.
    _node_collector(
        chart,
        endpoints.TALOS,
        talos_config_map,
        host_network=True,
        # Kubelet expands `$(HOST_IP)`: the Nebula address, where kubelet probes and the
        # ServiceMonitor reach this Alloy.
        listen_host="$(HOST_IP)",
        # `otelcol.receiver.tcplog` in talos.alloy is still experimental (Alloy 1.23).
        stability_level="experimental",
        env=[
            k8s.EnvVar(
                name="HOST_IP",
                value_from=k8s.EnvVarSource(field_ref=k8s.ObjectFieldSelector(field_path="status.hostIP")),
            ),
            k8s.EnvVar(name="TALOS_LISTEN_ADDRESS", value=_TALOS_LOG_LISTEN_ADDRESS),
        ],
        host_mounts=(),
        # Only the `talos-runtime` exporter sees the host cgroups.
        sidecar_volumes=[_host_volume("cgroup", "/sys/fs/cgroup", "Directory")],
        sidecars=[
            k8s.Container(
                name="talos-runtime",
                image="ghcr.io/arianvp/cgroup-exporter:0.3.3-amd64@sha256:05d2f08a9eb409b8c569a6049744e478f6e00ec05209a4bfe1104d9b750d1944",
                args=["-listen-address=127.0.0.1:13232", "-cgroup=podruntime/runtime"],
                volume_mounts=[k8s.VolumeMount(name="cgroup", mount_path="/sys/fs/cgroup", read_only=True)],
                security_context=k8s.SecurityContext(
                    run_as_user=65534, run_as_non_root=True, read_only_root_filesystem=True
                ),
                resources=container_resources(cpu="2m", memory="16Mi", memory_limit="48Mi"),
            )
        ],
        node_selector=node_scheduling.TALOS_NODE_SELECTOR,
        tolerations=[node_scheduling.CONTROL_PLANE_TOLERATION],
    )
    # NixOS, including the roaming laptops: the pod network, reading the host journal. It
    # tolerates the laptops' taint but not the out-of-service taint the roaming node controller
    # sets on an offline laptop, so an offline laptop leaves the DaemonSet's desired count.
    _node_collector(
        chart,
        endpoints.NIXOS,
        nixos_config_map,
        host_network=False,
        listen_host="0.0.0.0",
        stability_level="generally-available",
        env=[],
        host_mounts=(("journal", "/var/log/journal", "Directory"), ("machine-id", "/etc/machine-id", "File")),
        sidecar_volumes=[],
        sidecars=[],
        node_selector=node_scheduling.NIXOS_NODE_SELECTOR,
        tolerations=[node_scheduling.ROAMING_TOLERATION],
    )
    release(
        endpoints.SYSLOG_NAME,
        values={
            "nameOverride": endpoints.SYSLOG_NAME,
            "alloy": {
                "configMap": {"name": syslog_config_map.name, "key": _SYSLOG_CONFIG_KEY, "create": False},
                "extraEnv": [
                    {"name": "LOKI_PUSH_URL", "value": loki_endpoints.PUSH_URL},
                    {"name": "SYSLOG_LISTEN_ADDRESS", "value": f"0.0.0.0:{_SYSLOG_LISTEN_PORT}"},
                    {"name": "GATEWAY_SYSLOG_LISTEN_ADDRESS", "value": f"0.0.0.0:{_GATEWAY_SYSLOG_LISTEN_PORT}"},
                ],
                "extraPorts": [
                    {
                        "name": "syslog",
                        "port": SYSLOG_HOST_PORT,
                        "targetPort": _SYSLOG_LISTEN_PORT,
                        "hostPort": SYSLOG_HOST_PORT,
                        "protocol": "UDP",
                    },
                    {
                        "name": "gateway-syslog",
                        "port": GATEWAY_SYSLOG_HOST_PORT,
                        "targetPort": _GATEWAY_SYSLOG_LISTEN_PORT,
                        "hostPort": GATEWAY_SYSLOG_HOST_PORT,
                        "protocol": "UDP",
                    },
                ],
                "resources": {"requests": {"cpu": "10m", "memory": "128Mi"}},
                # The gateway listener's `raw` syslog format is experimental.
                "stabilityLevel": "experimental",
            },
            "controller": {
                "type": "deployment",
                "replicas": 1,
                "nodeSelector": node_scheduling.OPTIPLEX.node_selector,
                # A surge pod could never schedule beside the old one holding the hostPort.
                "updateStrategy": {"type": "Recreate"},
            },
        },
    )
    k8s.KubeNetworkPolicy(
        chart,
        "otlp-ingress",
        metadata=k8s.ObjectMeta(name="alloy-otlp-ingress", namespace=NAMESPACE),
        spec=k8s.NetworkPolicySpec(
            pod_selector=k8s.LabelSelector(match_labels=endpoints.CENTRAL.selector),
            policy_types=["Ingress"],
            ingress=[
                # Allow OTLP/HTTP from Authentik embedded outpost (proxies external clients).
                k8s.NetworkPolicyIngressRule(
                    from_=[
                        k8s.NetworkPolicyPeer(
                            namespace_selector=k8s.LabelSelector(
                                match_labels={"kubernetes.io/metadata.name": "authentik"}
                            ),
                            pod_selector=k8s.LabelSelector(
                                match_labels={
                                    "app.kubernetes.io/component": "server",
                                    "app.kubernetes.io/instance": "authentik",
                                }
                            ),
                        )
                    ],
                    ports=[
                        k8s.NetworkPolicyPort(
                            port=k8s.IntOrString.from_number(endpoints.OTLP_HTTP.pod_port), protocol="TCP"
                        )
                    ],
                ),
                # Agentplane services, runners, and their egress sidecars emit from labelled Pods
                # in the staging namespace.
                k8s.NetworkPolicyIngressRule(
                    from_=[
                        k8s.NetworkPolicyPeer(
                            namespace_selector=k8s.LabelSelector(
                                match_labels={"kubernetes.io/metadata.name": STAGING_NAMESPACE}
                            ),
                            pod_selector=k8s.LabelSelector(match_labels=telemetry.EMITTER_LABELS),
                        )
                    ],
                    ports=[
                        k8s.NetworkPolicyPort(port=k8s.IntOrString.from_number(port), protocol="TCP")
                        for port in (endpoints.OTLP_GRPC.pod_port, endpoints.OTLP_HTTP.pod_port)
                    ],
                ),
                # No rule for the chart's ServiceMonitor: this pod runs on a Talos node
                # (HIL_OVH_NODE_SELECTOR), where alloy-talos scrapes it as the local host.
            ],
        ),
    )
    # A successful scrape can be empty if the Talos cgroup path or hierarchy changes.
    missing = Rule.alert(
        "TalosRuntimeMetricsMissing",
        'group by (node) (kube_node_info{job="kube-state-metrics",os_image=~"Talos.*"}) unless on (node) '
        'cgroup_memory_pgmajfault{job="talos-runtime",cgroup="podruntime/runtime"}',
        for_="15m",
        labels={"severity": "warning"},
        summary="Missing containerd cgroup metrics on {{ $labels.node }}",
        description="Check the alloy-talos talos-runtime sidecar and whether /podruntime/runtime is still a leaf cgroup.",
    )
    PrometheusRule(
        chart,
        "talos-runtime-metrics",
        metadata=ApiObjectMetadata(name="talos-runtime-metrics", namespace=NAMESPACE),
        spec=PrometheusRuleSpec(groups=[group("talos-runtime", [missing])]),
    )
    return chart


def alloy(
    chart: Chart,
    directory: RenderedDirectory,
    monitoring_crds: Kustomization,
    *,
    health_checks: list[KustomizationSpecHealthChecks],
) -> Kustomization:
    return flux_kustomization(
        chart,
        endpoints.CENTRAL_NAME,
        directory,
        wait=None,
        health_checks=health_checks,
        timeout="5m",
        # the chart's serviceMonitor
        depends_on=flux_kustomization_depends_on_many(monitoring_crds),
    )
