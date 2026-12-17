"""Host network loss alerts for the OVH underlay and Nebula interfaces."""

from __future__ import annotations

from textwrap import dedent

from cdk8s import ApiObjectMetadata, App, Chart
from prometheus_operator_prometheusrule_crds.com.coreos.monitoring import PrometheusRule, PrometheusRuleSpec

from cluster.cdk8s.monitoring.namespace import NAMESPACE
from cluster.cdk8s.monitoring.pod_nodes import NODE_EXPORTER_JOIN
from cluster.cdk8s.providers.prometheus_operator.prometheus_rule import Rule, group

NAME = "network-health-alerts"


def _node_device_rate(metric: str, device_matcher: str) -> str:
    """Rate one node-exporter device counter and attach the Kubernetes node name."""
    return f'max by (node, device) (rate({metric}{{job="node-exporter",{device_matcher}}}[5m]) * {NODE_EXPORTER_JOIN})'


def _ovh_rx_loss_ppm() -> str:
    missed = _node_device_rate("node_ethtool_received_missed_errors", 'device="eno1"')
    received = _node_device_rate("node_ethtool_received_packets_total", 'device="eno1"')
    return f"1000000 * {missed} / {received}"


_OVH_NODE_SCOPE = 'max by (node) (kube_node_info{node=~"ovh-ns[0-9]+"})'
_OVH_RX_LOSS_PPM = _ovh_rx_loss_ppm()
_OVH_RX_LOSS_WARNING = dedent(
    f"""\
    ({_OVH_RX_LOSS_PPM} > 100)
    and on (node) {_OVH_NODE_SCOPE}
    """
).strip()
_OVH_RX_LOSS_SEVERE = dedent(
    f"""\
    ({_OVH_RX_LOSS_PPM} > 1000)
    and on (node) {_OVH_NODE_SCOPE}
    """
).strip()

_NEBULA_DROPS_PER_SECOND = _node_device_rate("node_network_transmit_drop_total", 'device=~"nebula.*"')
_NEBULA_PACKETS_PER_SECOND = _node_device_rate("node_network_transmit_packets_total", 'device=~"nebula.*"')
_NEBULA_TX_LOSS_PPM = f"1000000 * {_NEBULA_DROPS_PER_SECOND} / {_NEBULA_PACKETS_PER_SECOND}"
_NEBULA_TX_LOSS = dedent(
    f"""\
    ({_NEBULA_TX_LOSS_PPM} > 100)
    and on (node, device) ({_NEBULA_DROPS_PER_SECOND} > 1)
    and on (node) {_OVH_NODE_SCOPE}
    """
).strip()

# The exporter emits these counters per CPU. Keep one rate per node and CPU across
# overlapping DaemonSet pods during a rollout, then let the alert identify the CPU.
_SOFTNET_DROPS_PER_SECOND = (
    f'max by (node, cpu) (rate(node_softnet_dropped_total{{job="node-exporter"}}[5m]) * {NODE_EXPORTER_JOIN})'
)

_NETWORK_ALERTS = [
    Rule.alert(
        "OvhNicReceiveLoss",
        _OVH_RX_LOSS_WARNING,
        for_="15m",
        keep_firing_for="5m",
        labels={"severity": "warning", "level": "warning"},
        summary=("OVH {{ $labels.node }} {{ $labels.device }} is losing receive packets ({{ $value | humanize }} ppm)"),
        description=(
            "The OVH eno1 driver reports more than 100 missed receive packets per million received packets for 15 "
            "minutes. This host-level signal covers all ingress traffic; compare missed, no-buffer, FIFO, and per-queue "
            "counters before attributing loss to a workload or protocol."
        ),
    ),
    Rule.alert(
        "OvhNicReceiveLoss",
        _OVH_RX_LOSS_SEVERE,
        for_="10m",
        keep_firing_for="5m",
        labels={"severity": "warning", "level": "severe"},
        summary=(
            "OVH {{ $labels.node }} {{ $labels.device }} has severe receive packet loss ({{ $value | humanize }} ppm)"
        ),
        description=(
            "The OVH eno1 driver reports more than 1000 missed receive packets per million received packets for 10 "
            "minutes. This host-level signal covers all ingress traffic; compare missed, no-buffer, FIFO, and per-queue "
            "counters before attributing loss to a workload or protocol."
        ),
    ),
    Rule.alert(
        "NebulaTransmitLoss",
        _NEBULA_TX_LOSS,
        for_="15m",
        keep_firing_for="5m",
        labels={"severity": "warning"},
        summary="{{ $labels.node }} {{ $labels.device }} is dropping Nebula transmit packets",
        description=(
            "The host has dropped more than 1 Nebula transmit packet per second and more than 100 packets per million "
            "transmitted for 15 minutes. These interface counters include all tunnel traffic and do not identify an "
            "individual workload or destination."
        ),
    ),
    Rule.alert(
        "LinuxSoftnetDrops",
        f"({_SOFTNET_DROPS_PER_SECOND} > 0) and on (node) {_OVH_NODE_SCOPE}",
        for_="15m",
        keep_firing_for="5m",
        labels={"severity": "warning"},
        summary="{{ $labels.node }} CPU {{ $labels.cpu }} is dropping softnet packets",
        description=(
            "Linux has reported softnet packet drops on this CPU for at least 15 minutes. Check receive processing "
            "pressure, CPU scheduling, and the NIC queue counters on the same node."
        ),
    ),
]


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    PrometheusRule(
        chart,
        "prometheus-rule",
        metadata=ApiObjectMetadata(name=NAME, namespace=NAMESPACE),
        spec=PrometheusRuleSpec(groups=[group("network-health", _NETWORK_ALERTS)]),
    )
    return chart
