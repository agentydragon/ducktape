"""Kernel packet drops by device and reason on the OVH nodes (`//cluster/exporters/skb_drops`).

`FULL_RING` on `nebula1` means the Nebula process did not drain its TUN queue in time. Packets the
NIC misses never become an skb and are not counted here; node-exporter's ethtool counters have them.
"""

from __future__ import annotations

from cdk8s import ApiObjectMetadata, App, Chart
from cdk8s_plus_34 import k8s
from prometheus_operator_podmonitor_crds.com.coreos.monitoring import (
    PodMonitor,
    PodMonitorSpec,
    PodMonitorSpecPodMetricsEndpoints,
    PodMonitorSpecPodMetricsEndpointsRelabelings,
    PodMonitorSpecSelector,
)

from cluster.cdk8s import node_scheduling, pod_policy
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.manifest_roots import GENERATED_ROOT, HAND_WRITTEN_ROOT
from cluster.cdk8s.monitoring.namespace import NAMESPACE
from cluster.cdk8s.service_ref import Port

NAME = "skb-drop-exporter"
OUTPUT_DIR = f"{GENERATED_ROOT}/monitoring/{NAME}"
PINS_DIR = f"{HAND_WRITTEN_ROOT}/{NAME}-image-pins"
_LABELS = {"app.kubernetes.io/name": NAME}
_HTTP = Port(name="http", number=9435)
# The tag is a placeholder: `PINS_DIR` sets the real one.
_IMAGE = f"{image_automation.GITLAB_REGISTRY}/{NAME}:unset"


def _daemon_set(chart: Chart) -> k8s.KubeDaemonSet:
    tcp = k8s.Probe(tcp_socket=k8s.TcpSocketAction(port=k8s.IntOrString.from_string(_HTTP.name)), period_seconds=30)
    return k8s.KubeDaemonSet(
        chart,
        "daemonset",
        metadata=k8s.ObjectMeta(
            name=NAME,
            namespace=NAMESPACE,
            labels=_LABELS,
            annotations={"description": "Kernel packet drops by device and reason, from an eBPF tracepoint program."},
        ),
        spec=k8s.DaemonSetSpec(
            selector=k8s.LabelSelector(match_labels=_LABELS),
            template=k8s.PodTemplateSpec(
                metadata=k8s.ObjectMeta(labels=_LABELS),
                spec=k8s.PodSpec(
                    # The tracepoint sees every network namespace, so the Pod needs no host access.
                    image_pull_secrets=[k8s.LocalObjectReference(name=image_automation.GITLAB_PULL_SECRET)],
                    tolerations=[node_scheduling.CONTROL_PLANE_TOLERATION],
                    automount_service_account_token=False,
                    termination_grace_period_seconds=10,
                    containers=[
                        k8s.Container(
                            name="exporter",
                            image=_IMAGE,
                            image_pull_policy="IfNotPresent",
                            ports=[_HTTP.k8s_container_port()],
                            liveness_probe=tcp,
                            readiness_probe=tcp,
                            security_context=k8s.SecurityContext(
                                # Added capabilities take effect only for UID 0. The exporter drops
                                # both once the program is attached.
                                run_as_user=0,
                                allow_privilege_escalation=False,
                                read_only_root_filesystem=True,
                                capabilities=k8s.Capabilities(drop=["ALL"], add=["BPF", "PERFMON"]),
                            ),
                            resources=container_resources(cpu="10m", memory="64Mi", memory_limit="128Mi"),
                        )
                    ],
                ),
            ),
        ),
    )


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    daemon_set = _daemon_set(chart)
    pod_policy.harden(daemon_set)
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
                            source_labels=["__meta_kubernetes_pod_node_name"], target_label="node"
                        )
                    ],
                )
            ],
        ),
    )
    return chart
