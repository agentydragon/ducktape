"""One-way UDP loss between every ordered pair of OVH nodes, on the public and the Nebula path.

Each node sends numbered packets to every other node's public and Nebula address, and the
receiver counts the gaps. Loss on both paths is the underlay or the NIC; loss only on Nebula is
the tunnel. The Pods use the host network, so Cilium's VXLAN overlay is not part of either path.

A receiver that hears nothing cannot see a gap: `lost` stays flat during a blackout and catches up
when packets return. `total` keeps growing at the expected rate meanwhile, and `success` stops.
"""

from __future__ import annotations

from dataclasses import dataclass

import yaml
from cdk8s import ApiObjectMetadata, App, Chart
from cdk8s_plus_34 import k8s
from prometheus_operator_podmonitor_crds.com.coreos.monitoring import (
    PodMonitor,
    PodMonitorSpec,
    PodMonitorSpecPodMetricsEndpoints,
    PodMonitorSpecPodMetricsEndpointsMetricRelabelings,
    PodMonitorSpecPodMetricsEndpointsMetricRelabelingsAction,
    PodMonitorSpecPodMetricsEndpointsRelabelings,
    PodMonitorSpecSelector,
)

from cluster.cdk8s import node_scheduling, pod_policy
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.flux import ConfigMapArgs
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.monitoring.namespace import NAMESPACE
from cluster.cdk8s.service_ref import Port
from cluster.scripts.nebula_mesh import Mesh

NAME = "ovh-path-probes"
OUTPUT_DIR = f"{GENERATED_ROOT}/monitoring/{NAME}"
_LABELS = {"app.kubernetes.io/name": NAME}
_IMAGE = (
    "docker.io/cloudprober/cloudprober:v0.14.7@sha256:1831f31dd5570d502dae7ce3ed1f4f270a8a1eafcf6afc7c81043accfcd4fe9e"
)
_HTTP = Port(name="http", number=9313)
_CONFIG_DIR = "/etc/cloudprober"
_METRICS_PREFIX = "ovh_path_probe_"
# 10 packets/s per path and direction: loss around 0.1% needs thousands of samples to show.
_INTERVAL = "100ms"
# Nothing replies, so this only bounds how long a sender waits before it starts the next round.
_TIMEOUT = "50ms"
# Every sender uses a few source ports, in case the underlay balances flows by port.
_SOURCE_PORTS = 4


@dataclass(frozen=True, kw_only=True)
class _Path:
    name: str
    # Outside the NodePort and ephemeral ranges. The host firewall admits it from cluster nodes
    # and not from `world` (cluster/cdk8s/host-firewall-canary.yaml).
    udp_port: int
    # Node name to the address its peers dial on this path.
    addresses: dict[str, str]


def _paths(mesh: Mesh) -> list[_Path]:
    nodes = mesh.public_kubernetes_nodes()
    return [
        _Path(
            name="public",
            udp_port=4250,
            addresses={name: ip for name, node in nodes.items() if (ip := node.public_ip) is not None},
        ),
        _Path(name="nebula", udp_port=4251, addresses={name: node.nebula_ip for name, node in nodes.items()}),
    ]


def _probes(path: _Path, node: str) -> list[dict[str, object]]:
    # Bound to one address, so a listener is never reachable on the other path.
    common = {"interval": _INTERVAL, "timeout": _TIMEOUT, "source_ip": path.addresses[node]}
    peers = {name: address for name, address in sorted(path.addresses.items()) if name != node}
    return [
        {
            "name": f"receive_{path.name}",
            "type": "UDP_LISTENER",
            **common,
            # Packets carry their sender's hostname, which is its node name on the host network.
            "targets": {"host_names": ",".join(peers)},
            "additional_label": [{"key": "path", "value": path.name}],
            "udp_listener_probe": {"port": path.udp_port, "type": "DISCARD"},
        },
        {
            "name": f"send_{path.name}",
            "type": "UDP",
            **common,
            "targets": {"endpoint": [{"name": name, "ip": address} for name, address in peers.items()]},
            "udp_probe": {"port": path.udp_port, "num_tx_ports": _SOURCE_PORTS},
        },
    ]


def config_map(mesh: Mesh) -> ConfigMapArgs:
    """One config file per node: a node's peers and bind addresses are its own."""
    paths = _paths(mesh)
    return ConfigMapArgs(
        name=f"{NAME}-config",
        namespace=NAMESPACE,
        data={
            f"{name}.yaml": yaml.safe_dump(
                {
                    "host": node.nebula_ip,
                    "port": _HTTP.number,
                    "probe": [probe for path in paths for probe in _probes(path, name)],
                    "surfacer": [{"type": "PROMETHEUS", "prometheus_surfacer": {"metrics_prefix": _METRICS_PREFIX}}],
                },
                sort_keys=False,
            )
            for name, node in mesh.public_kubernetes_nodes().items()
        },
    )


def _daemon_set(chart: Chart, config_map_name: str) -> k8s.KubeDaemonSet:
    health = k8s.HttpGetAction(path="/health", port=k8s.IntOrString.from_string(_HTTP.name))
    return k8s.KubeDaemonSet(
        chart,
        "daemonset",
        metadata=k8s.ObjectMeta(
            name=NAME,
            namespace=NAMESPACE,
            labels=_LABELS,
            annotations={"description": "One-way UDP loss between OVH nodes over the public and Nebula paths."},
        ),
        spec=k8s.DaemonSetSpec(
            selector=k8s.LabelSelector(match_labels=_LABELS),
            template=k8s.PodTemplateSpec(
                metadata=k8s.ObjectMeta(labels=_LABELS),
                spec=k8s.PodSpec(
                    host_network=True,
                    tolerations=[node_scheduling.CONTROL_PLANE_TOLERATION],
                    automount_service_account_token=False,
                    termination_grace_period_seconds=10,
                    security_context=k8s.PodSecurityContext(
                        run_as_user=65534, run_as_group=65534, run_as_non_root=True
                    ),
                    containers=[
                        k8s.Container(
                            name="cloudprober",
                            image=_IMAGE,
                            args=[f"--config_file={_CONFIG_DIR}/$(NODE_NAME).yaml", "--logtostderr"],
                            env=[
                                k8s.EnvVar(
                                    name="NODE_NAME",
                                    value_from=k8s.EnvVarSource(
                                        field_ref=k8s.ObjectFieldSelector(field_path="spec.nodeName")
                                    ),
                                )
                            ],
                            ports=[_HTTP.k8s_container_port()],
                            liveness_probe=k8s.Probe(http_get=health, period_seconds=30),
                            readiness_probe=k8s.Probe(http_get=health, period_seconds=10),
                            security_context=k8s.SecurityContext(read_only_root_filesystem=True),
                            volume_mounts=[k8s.VolumeMount(name="config", mount_path=_CONFIG_DIR, read_only=True)],
                            resources=container_resources(cpu="20m", memory="64Mi", memory_limit="128Mi"),
                        )
                    ],
                    volumes=[k8s.Volume(name="config", config_map=k8s.ConfigMapVolumeSource(name=config_map_name))],
                ),
            ),
        ),
    )


def chart(app: App, mesh: Mesh) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    daemon_set = _daemon_set(chart, config_map(mesh).name)
    pod_policy.harden(daemon_set)
    # The zone holds the same nodes as `public_kubernetes_nodes`, which each have a config file.
    pod_policy.place(daemon_set, node_scheduling.HIL_OVH)
    PodMonitor(
        chart,
        "pod-monitor",
        metadata=ApiObjectMetadata(name=NAME, namespace=NAMESPACE),
        spec=PodMonitorSpec(
            selector=PodMonitorSpecSelector(match_labels=_LABELS),
            pod_metrics_endpoints=[
                PodMonitorSpecPodMetricsEndpoints(
                    port=_HTTP.name,
                    path="/metrics",
                    interval="30s",
                    scrape_timeout="10s",
                    relabelings=[
                        PodMonitorSpecPodMetricsEndpointsRelabelings(
                            source_labels=["__meta_kubernetes_pod_node_name"], target_label="destination_node"
                        )
                    ],
                    metric_relabelings=[
                        # A sender hears no replies and would report every packet as failed.
                        PodMonitorSpecPodMetricsEndpointsMetricRelabelings(
                            source_labels=["__name__", "probe"],
                            regex=f"{_METRICS_PREFIX}(total|success|lost|delayed);receive_.+",
                            action=PodMonitorSpecPodMetricsEndpointsMetricRelabelingsAction.KEEP,
                        ),
                        # On a listener, `dst` names the peer it hears from.
                        PodMonitorSpecPodMetricsEndpointsMetricRelabelings(
                            source_labels=["dst"], target_label="source_node"
                        ),
                        PodMonitorSpecPodMetricsEndpointsMetricRelabelings(
                            regex="dst|probe|ptype",
                            action=PodMonitorSpecPodMetricsEndpointsMetricRelabelingsAction.LABELDROP,
                        ),
                    ],
                )
            ],
        ),
    )
    return chart
