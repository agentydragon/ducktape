"""OVH node network health dashboard."""

from grafana_foundation_sdk.models import common, dashboard, text

from cluster.cdk8s.monitoring.dashboards.foundation import (
    SELECTED_NODE_EXPORTER_JOIN,
    line_style,
    mimir,
    mimir_multi_variable,
    mimir_query,
    series_options,
)
from cluster.cdk8s.monitoring.pod_nodes import NODE_EXPORTER_LABELS, pod_node_join

_NODE_EXPORTER = f'job="node-exporter",{NODE_EXPORTER_LABELS}'
_NODE_MATCH = 'node=~"$node"'
_OVH_NODES = 'label_values(node_uname_info{job="node-exporter",nodename=~"ovh-ns.*"}, nodename)'
_NAMESPACE_MATCH = 'namespace=~"$namespace"'
_WORKLOAD_LABELS = 'job="kubelet",node=~"$node",namespace!="",pod!="",interface="eth0"'
_DNS_LABELS = 'job="monitoring/ovh-dns-probes",node=~"$node"'
_DNS_DETAIL_LABELS = f'{_DNS_LABELS},name=~"$dns_name"'
_DNS_GROUP = "node,server_type,server,protocol,name"
_DNS_SUMMARY_GROUP = "node,server_type,server,protocol"
_CILIUM_NODE_JOIN = pod_node_join('namespace="kube-system"', 'pod=~"cilium-.+"', _NODE_MATCH)
_COREDNS_NODE_JOIN = pod_node_join('namespace="kube-system"', 'pod=~"coredns-.+"', _NODE_MATCH)


def _node_exporter_metric(metric: str, *matchers: str) -> str:
    labels = ",".join((_NODE_EXPORTER, *matchers))
    return f"{metric}{{{labels}}}"


def _node_exporter_rate(metric: str, group_by: str, *matchers: str) -> str:
    return f"sum by ({group_by}) (rate({_node_exporter_metric(metric, *matchers)}[5m]) * {SELECTED_NODE_EXPORTER_JOIN})"


def _drop_ppm(direction: str, device: str) -> str:
    dropped = _node_exporter_rate(f"node_network_{direction}_drop_total", "node", f'device="{device}"')
    packets = _node_exporter_rate(f"node_network_{direction}_packets_total", "node", f'device="{device}"')
    return f"1e6 * ({dropped}) / (({packets}) > 0)"


def _panel_fields(unit: str, *, maximum: float | None = None) -> dashboard.FieldConfigSource:
    return dashboard.FieldConfigSource(
        defaults=dashboard.FieldConfig(unit=unit, min_val=0, max_val=maximum, custom=line_style())
    )


def _chart(
    *,
    panel_id: int,
    title: str,
    description: str,
    position: dashboard.GridPos,
    queries: tuple[tuple[str, str], ...],
    unit: str,
    maximum: float | None = None,
) -> dashboard.Panel:
    return dashboard.Panel(
        type_val="timeseries",
        id_val=panel_id,
        title=title,
        description=description,
        datasource=mimir(),
        targets=[
            mimir_query(expr, legend=legend, ref_id=chr(ord("A") + index)).build()
            for index, (expr, legend) in enumerate(queries)
        ],
        grid_pos=position,
        options=series_options(sort=common.SortOrder.DESCENDING),
        field_config=_panel_fields(unit, maximum=maximum),
    )


def _row(panel_id: int, title: str, y: int) -> dashboard.RowPanel:
    return dashboard.RowPanel(title=title, grid_pos=dashboard.GridPos(h=1, w=24, y=y), id_val=panel_id)


def _rate_by_node(metric: str, labels: str, grouping: str) -> str:
    return f"sum by ({grouping}) (rate({metric}{{{labels}}}[5m]) * {_COREDNS_NODE_JOIN})"


def build_dashboard() -> dashboard.Dashboard:
    physical_rx = _node_exporter_rate("node_network_receive_bytes_total", "node", 'device="eno1"')
    physical_tx = _node_exporter_rate("node_network_transmit_bytes_total", "node", 'device="eno1"')
    physical_rx_packets = _node_exporter_rate("node_network_receive_packets_total", "node", 'device="eno1"')
    physical_tx_packets = _node_exporter_rate("node_network_transmit_packets_total", "node", 'device="eno1"')
    nebula_tx = _node_exporter_rate("node_network_transmit_bytes_total", "node", 'device="nebula1"')
    nebula_tx_drop_ppm = _drop_ppm("transmit", "nebula1")
    nebula_tx_drops = _node_exporter_rate("node_network_transmit_drop_total", "node", 'device="nebula1"')

    driver_metrics = tuple(
        (_node_exporter_rate(metric, "node", 'device="eno1"'), legend)
        for metric, legend in (
            ("node_ethtool_received_missed_errors", "Missed / {{node}}"),
            ("node_ethtool_received_fifo_errors", "FIFO / {{node}}"),
            ("node_ethtool_received_no_buffer_count", "No buffer / {{node}}"),
        )
    )

    queue_selector = f'{{__name__=~"node_ethtool_received_queue_[0-9]+_packets",{_NODE_EXPORTER},device="eno1"}}'
    # Extract queue before rate; rate drops the metric name needed for this label.
    queue_rate = (
        "rate(label_replace("
        f'{queue_selector}, "queue", "$1", "__name__", "node_ethtool_received_queue_([0-9]+)_packets")[5m:])'
        f" * {SELECTED_NODE_EXPORTER_JOIN}"
    )
    queue_distribution = f"sum by (node, queue) ({queue_rate})"

    squeezed = _node_exporter_rate("node_softnet_times_squeezed_total", "node, cpu")
    softnet_drops = _node_exporter_rate("node_softnet_dropped_total", "node")
    softirq = _node_exporter_rate("node_cpu_seconds_total", "node, cpu", 'mode="softirq"')
    udp_rcvbuf_errors = _node_exporter_rate("node_netstat_Udp_RcvbufErrors", "node")
    tcp_retransmits = _node_exporter_rate("node_netstat_Tcp_RetransSegs", "node")

    cilium_drops = (
        "sum by (node, direction, reason) "
        '(rate(cilium_drop_count_total{job="cilium-agent",direction=~"INGRESS|EGRESS"}[5m]) '
        f"* {_CILIUM_NODE_JOIN})"
    )
    cilium_ct_pressure = (
        "max by (node, map_name) "
        '(cilium_bpf_map_pressure{job="cilium-agent",map_name=~"ct4_global|ct_any4_global"} '
        f"* {_CILIUM_NODE_JOIN})"
    )
    cilium_ct_gc_entries = (
        "max by (node, protocol, status) "
        '(cilium_datapath_conntrack_gc_entries{job="cilium-agent",family="ipv4"} '
        f"* {_CILIUM_NODE_JOIN})"
    )

    dns_summary_samples = f"sum by ({_DNS_SUMMARY_GROUP}) (count_over_time(probe_success{{{_DNS_DETAIL_LABELS}}}[5m]))"
    dns_summary_successes = f"sum by ({_DNS_SUMMARY_GROUP}) (sum_over_time(probe_success{{{_DNS_DETAIL_LABELS}}}[5m]))"
    dns_summary_loss = f"(({dns_summary_samples}) - ({dns_summary_successes})) / (({dns_summary_samples}) > 0)"
    dns_detail_samples = f"sum by ({_DNS_GROUP}) (count_over_time(probe_success{{{_DNS_DETAIL_LABELS}}}[5m]))"
    dns_detail_successes = f"sum by ({_DNS_GROUP}) (sum_over_time(probe_success{{{_DNS_DETAIL_LABELS}}}[5m]))"
    dns_detail_loss = f"(({dns_detail_samples}) - ({dns_detail_successes})) / (({dns_detail_samples}) > 0)"
    dns_query_samples = f"count_over_time(probe_dns_query_succeeded{{{_DNS_DETAIL_LABELS}}}[5m])"
    dns_query_successes = f"sum_over_time(probe_dns_query_succeeded{{{_DNS_DETAIL_LABELS}}}[5m])"
    dns_failed_exchanges = f"sum by ({_DNS_GROUP}) (({dns_query_samples}) - ({dns_query_successes}))"
    dns_rejected_answers = (
        f"sum by ({_DNS_GROUP}) (({dns_query_successes}) - sum_over_time(probe_success{{{_DNS_DETAIL_LABELS}}}[5m]))"
    )
    dns_success = f"max by ({_DNS_GROUP}) (probe_success{{{_DNS_DETAIL_LABELS}}})"
    dns_latency = f"max by ({_DNS_GROUP}) (probe_duration_seconds{{{_DNS_DETAIL_LABELS}}})"

    coredns_requests = _rate_by_node(
        "coredns_dns_requests_total", 'job="coredns",namespace="kube-system"', "node, proto"
    )
    coredns_responses = _rate_by_node(
        "coredns_dns_responses_total", 'job="coredns",namespace="kube-system"', "node, rcode"
    )
    coredns_latency = (
        "histogram_quantile(0.95, sum by (node, le) "
        '(rate(coredns_dns_request_duration_seconds_bucket{job="coredns",namespace="kube-system"}[5m]) '
        f"* {_COREDNS_NODE_JOIN}))"
    )

    workload_namespace_top = (
        "topk(10, "
        f"sum by (node, namespace) (rate(container_network_receive_bytes_total{{{_WORKLOAD_LABELS},{_NAMESPACE_MATCH}}}[5m])) + "
        f"sum by (node, namespace) (rate(container_network_transmit_bytes_total{{{_WORKLOAD_LABELS},{_NAMESPACE_MATCH}}}[5m])))"
    )
    workload_rx = (
        "(8 * sum by (node, namespace) "
        f"(rate(container_network_receive_bytes_total{{{_WORKLOAD_LABELS},{_NAMESPACE_MATCH}}}[5m]))) "
        f"and on (node, namespace) ({workload_namespace_top})"
    )
    workload_tx = (
        "(8 * sum by (node, namespace) "
        f"(rate(container_network_transmit_bytes_total{{{_WORKLOAD_LABELS},{_NAMESPACE_MATCH}}}[5m]))) "
        f"and on (node, namespace) ({workload_namespace_top})"
    )
    workload_top = (
        "topk(10, 8 * ("
        f"sum by (node, namespace, pod) (rate(container_network_receive_bytes_total{{{_WORKLOAD_LABELS},{_NAMESPACE_MATCH}}}[5m])) + "
        f"sum by (node, namespace, pod) (rate(container_network_transmit_bytes_total{{{_WORKLOAD_LABELS},{_NAMESPACE_MATCH}}}[5m]))))"
    )

    return dashboard.Dashboard(
        uid="ovh-network-health",
        title="OVH Network Health",
        description="Node, overlay, kernel, Cilium, DNS and workload network signals for the OVH cluster.",
        tags=["cluster", "network", "ovh"],
        editable=False,
        graph_tooltip=dashboard.DashboardCursorSync.CROSSHAIR,
        time=dashboard.DashboardDashboardTime(from_val="now-24h"),
        refresh="1m",
        schema_version=41,
        panels=[
            dashboard.Panel(
                type_val="text",
                id_val=1,
                title="How to read OVH Network Health",
                grid_pos=dashboard.GridPos(h=5, w=24, y=0),
                options=text.Options(
                    content=(
                        "Choose OVH nodes; DNS-name and namespace filters narrow probe and workload charts. NIC and Nebula counters "
                        "cover interface traffic, and drop ppm is not DNS loss. Driver missed and FIFO counters can overlap; do not "
                        "add them. RX queue charts show per-queue rates. Nebula TX is local tunnel egress, not destination-specific "
                        "delivery. Cilium drops and conntrack pressure are separate signals. DNS probes compare the Service VIP with "
                        "CoreDNS backends; probe failures differ from CoreDNS response codes. Pod eth0 rates are container traffic "
                        "and do not add to host totals."
                    )
                ),
            ),
            _row(2, "Node overview", 5),
            _chart(
                panel_id=10,
                title="Physical NIC throughput",
                description="Receive and transmit bit rates for eno1, grouped by OVH node. RX and TX are shown as separate series.",
                position=dashboard.GridPos(h=8, w=12, x=0, y=6),
                queries=((f"8 * ({physical_rx})", "RX / {{node}}"), (f"8 * ({physical_tx})", "TX / {{node}}")),
                unit="bps",
            ),
            _chart(
                panel_id=11,
                title="Physical NIC packets",
                description="Receive and transmit packet rates on eno1. Rates are per node and direction.",
                position=dashboard.GridPos(h=8, w=12, x=12, y=6),
                queries=((physical_rx_packets, "RX / {{node}}"), (physical_tx_packets, "TX / {{node}}")),
                unit="ops",
            ),
            _chart(
                panel_id=12,
                title="Physical NIC drops per million packets",
                description="eno1 drop counters divided by the matching direction's packet rate. These host interface counters cover all traffic and do not measure DNS-specific loss.",
                position=dashboard.GridPos(h=8, w=24, x=0, y=14),
                queries=(
                    (_drop_ppm("receive", "eno1"), "RX / {{node}}"),
                    (_drop_ppm("transmit", "eno1"), "TX / {{node}}"),
                ),
                unit="short",
            ),
            _row(3, "Physical NIC and Nebula", 22),
            _chart(
                panel_id=20,
                title="Physical NIC receive driver counters",
                description="Rates for ethtool missed, FIFO and no-buffer counters on eno1. On some drivers FIFO and missed counters mirror one another; do not add these series.",
                position=dashboard.GridPos(h=8, w=12, x=0, y=23),
                queries=driver_metrics,
                unit="ops",
            ),
            _chart(
                panel_id=21,
                title="Physical NIC receive packets by queue",
                description="eno1 receive packet rates split by the queue number encoded in node-exporter's ethtool metric name. Queue rates are shown separately for each node.",
                position=dashboard.GridPos(h=8, w=12, x=12, y=23),
                queries=((queue_distribution, "{{node}} / RX queue {{queue}}"),),
                unit="ops",
            ),
            _chart(
                panel_id=22,
                title="Nebula transmit throughput",
                description="Bit rate leaving the local nebula1 interface, grouped by node. This counter covers all tunnel traffic.",
                position=dashboard.GridPos(h=8, w=12, x=0, y=31),
                queries=((f"8 * ({nebula_tx})", "{{node}}"),),
                unit="bps",
            ),
            _chart(
                panel_id=23,
                title="Nebula transmit drops",
                description="Absolute transmit drop rate on nebula1, in packets per second. This local tunnel counter covers all traffic and does not identify a destination.",
                position=dashboard.GridPos(h=8, w=12, x=12, y=31),
                queries=((nebula_tx_drops, "{{node}}"),),
                unit="ops",
            ),
            _chart(
                panel_id=24,
                title="Nebula transmit drops per million packets",
                description="nebula1 transmit drop counters divided by transmit packet rate. This is a local tunnel interface signal, not a per-destination loss measurement.",
                position=dashboard.GridPos(h=8, w=12, x=0, y=39),
                queries=((nebula_tx_drop_ppm, "{{node}}"),),
                unit="short",
            ),
            _row(4, "Linux network stack", 47),
            _chart(
                panel_id=30,
                title="Softnet time squeezes by CPU",
                description="Rate of Linux softnet times-squeezed events, grouped by node and CPU. This is a per-core receive-path pressure signal.",
                position=dashboard.GridPos(h=8, w=12, x=0, y=48),
                queries=((squeezed, "{{node}} / CPU {{cpu}}"),),
                unit="ops",
            ),
            _chart(
                panel_id=31,
                title="Softnet dropped packets",
                description="Linux softnet backlog drops per second, summed across CPUs for each node.",
                position=dashboard.GridPos(h=8, w=12, x=12, y=48),
                queries=((softnet_drops, "{{node}}"),),
                unit="ops",
            ),
            _chart(
                panel_id=32,
                title="Softirq CPU time by core",
                description="Percentage of each core's CPU time spent in softirq mode. Cores are separate series and should not be stacked across nodes.",
                position=dashboard.GridPos(h=8, w=12, x=0, y=56),
                queries=((f"100 * ({softirq})", "{{node}} / CPU {{cpu}}"),),
                unit="percent",
                maximum=100,
            ),
            _chart(
                panel_id=33,
                title="UDP receive buffer errors",
                description="Host-wide UDP socket receive-buffer errors per second from node_exporter. These counters are not broken down by process or socket.",
                position=dashboard.GridPos(h=8, w=12, x=12, y=56),
                queries=((udp_rcvbuf_errors, "{{node}}"),),
                unit="ops",
            ),
            _chart(
                panel_id=34,
                title="TCP retransmitted segments",
                description="Host-wide TCP retransmitted segment rate from node_exporter. This is not attributed to a specific workload or destination.",
                position=dashboard.GridPos(h=8, w=12, x=0, y=64),
                queries=((tcp_retransmits, "{{node}}"),),
                unit="ops",
            ),
            _row(5, "Cilium and DNS", 72),
            _chart(
                panel_id=40,
                title="Cilium dropped packets by reason",
                description="Cilium datapath drops per second by node, direction and reason. These are cluster datapath events, not only DNS packets.",
                position=dashboard.GridPos(h=8, w=12, x=0, y=73),
                queries=((cilium_drops, "{{node}} / {{direction}} / {{reason}}"),),
                unit="ops",
            ),
            _chart(
                panel_id=41,
                title="Cilium conntrack map pressure",
                description="Current Cilium BPF map pressure for the IPv4 conntrack maps, by node and map. This is map occupancy pressure, not a count of DNS failures.",
                position=dashboard.GridPos(h=8, w=12, x=12, y=73),
                queries=((cilium_ct_pressure, "{{node}} / {{map_name}}"),),
                unit="percentunit",
                maximum=1,
            ),
            _chart(
                panel_id=42,
                title="Cilium IPv4 conntrack GC entries",
                description="IPv4 conntrack entries observed by Cilium garbage collection, split by protocol class and alive/deleted status. This is distinct from BPF map pressure.",
                position=dashboard.GridPos(h=8, w=12, x=0, y=81),
                queries=((cilium_ct_gc_entries, "{{node}} / {{protocol}} / {{status}}"),),
                unit="short",
            ),
            _chart(
                panel_id=43,
                title="Synthetic DNS failure fraction",
                description="Failure fraction among Blackbox probe samples in the preceding five minutes, grouped by node, VIP or backend and protocol. The name selector filters samples before aggregation; missing samples are not counted as success.",
                position=dashboard.GridPos(h=8, w=12, x=12, y=81),
                queries=((dns_summary_loss, "{{node}} / {{server_type}} {{server}} / {{protocol}}"),),
                unit="percentunit",
                maximum=1,
            ),
            _chart(
                panel_id=44,
                title="Synthetic DNS failure fraction by query name",
                description="Failure fraction among Blackbox probe samples in the preceding five minutes for the selected DNS name, split by node, VIP or backend server, and UDP or TCP.",
                position=dashboard.GridPos(h=8, w=12, x=0, y=89),
                queries=((dns_detail_loss, "{{node}} / {{server_type}} {{server}} / {{protocol}} / {{name}}"),),
                unit="percentunit",
                maximum=1,
            ),
            _chart(
                panel_id=45,
                title="Synthetic DNS last probe latency",
                description="Most recent Blackbox probe duration in seconds for the selected query name and each node/server/protocol tuple. Use the failure-fraction panels for intermittent failures between scrapes.",
                position=dashboard.GridPos(h=8, w=12, x=12, y=89),
                queries=((dns_latency, "{{node}} / {{server_type}} {{server}} / {{protocol}} / {{name}}"),),
                unit="s",
            ),
            _chart(
                panel_id=46,
                title="Synthetic DNS last probe success",
                description="Most recent Blackbox probe result (1 success, 0 failure) for the selected name and each target. A successful latest probe does not rule out earlier failures.",
                position=dashboard.GridPos(h=8, w=12, x=0, y=97),
                queries=((dns_success, "{{node}} / {{server_type}} {{server}} / {{protocol}} / {{name}}"),),
                unit="short",
                maximum=1,
            ),
            _chart(
                panel_id=47,
                title="DNS exchange failures vs rejected answers",
                description="Counts in the preceding five minutes for the selected query name. A failed exchange received no DNS reply; a rejected answer received a reply that failed the configured success check. These metrics do not expose response codes.",
                position=dashboard.GridPos(h=8, w=12, x=12, y=97),
                queries=(
                    (
                        dns_failed_exchanges,
                        "{{node}} / {{server_type}} {{server}} / {{protocol}} / {{name}} / Failed exchange",
                    ),
                    (
                        dns_rejected_answers,
                        "{{node}} / {{server_type}} {{server}} / {{protocol}} / {{name}} / Rejected answer",
                    ),
                ),
                unit="short",
            ),
            _chart(
                panel_id=48,
                title="CoreDNS request rate by protocol",
                description="CoreDNS requests per second, joined to the node running each CoreDNS Pod. This server-side count does not prove that a reply reached its client.",
                position=dashboard.GridPos(h=8, w=12, x=0, y=105),
                queries=((coredns_requests, "{{node}} / {{proto}}"),),
                unit="ops",
            ),
            _chart(
                panel_id=49,
                title="CoreDNS DNS request latency p95",
                description="p95 CoreDNS request duration by node, calculated from the server's request-duration histogram.",
                position=dashboard.GridPos(h=8, w=12, x=12, y=105),
                queries=((coredns_latency, "{{node}}"),),
                unit="s",
            ),
            _chart(
                panel_id=50,
                title="CoreDNS responses by response code",
                description="CoreDNS response rate by node and DNS response code. Response counters describe server output, not endpoint delivery.",
                position=dashboard.GridPos(h=8, w=24, x=0, y=113),
                queries=((coredns_responses, "{{node}} / {{rcode}}"),),
                unit="ops",
            ),
            _row(6, "Workload network traffic", 121),
            _chart(
                panel_id=52,
                title="Top 10 namespace eth0 traffic",
                description="Receive and transmit rates for the ten busiest node/namespace pairs across the selected nodes and namespace filter. Ranking uses receive plus transmit traffic.",
                position=dashboard.GridPos(h=8, w=12, x=0, y=122),
                queries=(
                    (workload_rx, "RX / {{node}} / {{namespace}}"),
                    (workload_tx, "TX / {{node}} / {{namespace}}"),
                ),
                unit="bps",
            ),
            _chart(
                panel_id=53,
                title="Top 10 pods by eth0 traffic",
                description="The ten highest current receive-plus-transmit rates across selected nodes and namespaces. The total is the sum of the two directions for each pod's eth0 interface.",
                position=dashboard.GridPos(h=8, w=12, x=12, y=122),
                queries=((workload_top, "{{node}} / {{namespace}} / {{pod}}"),),
                unit="bps",
            ),
        ],
        templating=dashboard.DashboardDashboardTemplating(
            list_val=[
                mimir_multi_variable(
                    name="node",
                    label="OVH node",
                    query=_OVH_NODES,
                    current=dashboard.VariableOption(selected=True, text="All", value=["$__all"]),
                    all_value="ovh-ns[0-9]+",
                    refresh=dashboard.VariableRefresh.ON_DASHBOARD_LOAD,
                ),
                mimir_multi_variable(
                    name="dns_name",
                    label="DNS query name",
                    query='label_values(probe_success{job="monitoring/ovh-dns-probes"}, name)',
                    current=dashboard.VariableOption(selected=True, text="All", value=["$__all"]),
                    all_value=".*",
                    refresh=dashboard.VariableRefresh.ON_DASHBOARD_LOAD,
                ),
                mimir_multi_variable(
                    name="namespace",
                    label="Namespace",
                    query=(
                        "query_result(max by (namespace) (container_network_receive_bytes_total"
                        '{job="kubelet",node=~"$node",namespace!="",pod!="",interface="eth0"}))'
                    ),
                    current=dashboard.VariableOption(selected=True, text="All", value=["$__all"]),
                    all_value=".*",
                    regex='/namespace="([^"]+)"/',
                    refresh=dashboard.VariableRefresh.ON_DASHBOARD_LOAD,
                ),
            ]
        ),
    )
