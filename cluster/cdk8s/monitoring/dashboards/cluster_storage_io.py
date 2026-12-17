"""Storage I/O dashboard."""

from grafana_foundation_sdk.models import common, dashboard, stat, text

from cluster.cdk8s.monitoring.dashboards.foundation import (
    STORAGE_TIER_LABEL,
    STORAGE_TIER_MATCHER,
    WHOLE_DISK_DEVICE_MATCHER,
    classify_physical_disk_series,
    last_value,
    loki_datasource,
    loki_query,
    mimir,
    mimir_multi_variable,
    mimir_query,
    series_options,
    storage_panel,
    storage_tier_variable,
    topk_variable,
)
from cluster.cdk8s.monitoring.pod_nodes import NODE_EXPORTER_POD, pod_node_join

_SERVICE_SCOPE = "Cluster-wide service telemetry; storage tier selection does not apply."
_STORAGE_TIER = f'max by (node, {STORAGE_TIER_LABEL}) (kube_node_labels{{node=~"$node", {STORAGE_TIER_MATCHER}}})'
_EXPORTER_JOIN = pod_node_join(NODE_EXPORTER_POD)


def _physical_disk_rate(metric: str) -> str:
    series = f"sum by (node, device) (((rate(node_disk_{metric}_total{{{WHOLE_DISK_DEVICE_MATCHER}}}[5m]) * {_EXPORTER_JOIN}) * on (node) group_left () {_STORAGE_TIER}))"
    return classify_physical_disk_series(series)


def _top_container_io(metric: str) -> str:
    return f'topk(${{topk}}, sum by (namespace, pod, container, node, device) (rate(container_fs_{metric}_total{{namespace!="", pod!="", container!="", container!="POD", node=~"$node"}}[5m]) * on (node) group_left () {_STORAGE_TIER}))'


def build_dashboard() -> dashboard.Dashboard:
    return dashboard.Dashboard(
        uid="cluster-storage-io",
        title="Storage I/O",
        tags=["cluster", "storage", "io"],
        graph_tooltip=dashboard.DashboardCursorSync.CROSSHAIR,
        time=dashboard.DashboardDashboardTime(from_val="now-1h"),
        refresh="1m",
        schema_version=39,
        version=1,
        panels=[
            dashboard.Panel(
                type_val="text",
                id_val=1,
                title="How to read this dashboard",
                grid_pos=dashboard.GridPos(h=5, w=24),
                options=text.Options(
                    content="The **Storage tier** selector scopes node-owned panels to Kubernetes nodes labeled `storage.allegedly.works/tier`; **Both** selects `ssd` and `hdd`. The node selector narrows within that set. Nodes without a tier label, including Wyrm2 and its local OpenEBS volumes, are omitted.\n\nDisk panels show node-exporter counters once per whole block device: partitions and stacked devices such as device-mapper and DRBD are excluded to avoid counting the same I/O at multiple layers. `system` marks the device backing Talos `/var`; `data` marks another whole disk on a node with a known system disk; `unclassified` means the system-disk mapping is not available for that node.\n\nContainer panels show cAdvisor filesystem reads and writes grouped by container and filesystem device. They are producer attribution, not physical-device totals. SeaweedFS, Loki, and Mimir metrics are grouped under **Cluster-wide service traffic**; the tier selector does not apply because those series have no storage-node ownership. These layers overlap and must not be added together as one total. Rate panels use a fixed 5-minute window so the same PromQL and LogQL remain valid in dashboard rendering and Explore."
                ),
            ),
            storage_panel(
                2,
                "Physical disk write throughput",
                _physical_disk_rate("written_bytes"),
                legend="{{node}} {{disk_role}} {{device}}",
                description="Node-exporter writes per whole block device, labeled system, data, or unclassified on nodes in the selected storage tier.",
                position=dashboard.GridPos(h=8, w=24, y=5),
                field=dashboard.FieldConfig(unit="Bps"),
            ),
            storage_panel(
                3,
                "Physical disk read throughput",
                _physical_disk_rate("read_bytes"),
                legend="{{node}} {{disk_role}} {{device}}",
                description="Node-exporter reads per whole block device, labeled system, data, or unclassified on nodes in the selected storage tier.",
                position=dashboard.GridPos(h=8, w=24, y=13),
                field=dashboard.FieldConfig(unit="Bps"),
            ),
            storage_panel(
                4,
                "Physical disk write IOPS",
                _physical_disk_rate("writes_completed"),
                legend="{{node}} {{disk_role}} {{device}}",
                description="Completed writes per second per whole block device, labeled system, data, or unclassified on nodes in the selected storage tier.",
                position=dashboard.GridPos(h=8, w=24, y=21),
                field=dashboard.FieldConfig(unit="ops"),
            ),
            storage_panel(
                5,
                "Physical disk read IOPS",
                _physical_disk_rate("reads_completed"),
                legend="{{node}} {{disk_role}} {{device}}",
                description="Completed reads per second per whole block device, labeled system, data, or unclassified on nodes in the selected storage tier.",
                position=dashboard.GridPos(h=8, w=24, y=29),
                field=dashboard.FieldConfig(unit="ops"),
            ),
            storage_panel(
                6,
                "Physical disk busy fraction",
                _physical_disk_rate("io_time_seconds"),
                legend="{{node}} {{disk_role}} {{device}}",
                description="Fraction of the last five minutes each whole block device had I/O in flight on nodes in the selected storage tier.",
                position=dashboard.GridPos(h=8, w=24, y=37),
                field=dashboard.FieldConfig(unit="percentunit", min_val=0, max_val=1),
            ),
            storage_panel(
                8,
                "Top container writers",
                _top_container_io("writes_bytes"),
                legend="{{namespace}}/{{pod}} {{container}} {{node}} {{device}}",
                description="cAdvisor filesystem bytes written per second grouped by namespace, pod, container, node, and filesystem device on nodes in the selected storage tier. This is producer attribution, not a physical-device total.",
                position=dashboard.GridPos(h=10, w=24, y=45),
                table_view=True,
                field=dashboard.FieldConfig(unit="Bps"),
            ),
            storage_panel(
                7,
                "Top container readers",
                _top_container_io("reads_bytes"),
                legend="{{namespace}}/{{pod}} {{container}} {{node}} {{device}}",
                description="cAdvisor filesystem bytes read per second grouped by namespace, pod, container, node, and filesystem device on nodes in the selected storage tier. This is producer attribution, not a physical-device total.",
                position=dashboard.GridPos(h=10, w=24, y=55),
                table_view=True,
                field=dashboard.FieldConfig(unit="Bps"),
            ),
            storage_panel(
                10,
                "Top container write IOPS",
                _top_container_io("writes"),
                legend="{{namespace}}/{{pod}} {{container}} {{node}} {{device}}",
                description="cAdvisor filesystem write operations per second grouped by namespace, pod, container, node, and filesystem device on nodes in the selected storage tier.",
                position=dashboard.GridPos(h=10, w=24, y=65),
                table_view=True,
                field=dashboard.FieldConfig(unit="ops"),
            ),
            storage_panel(
                9,
                "Top container read IOPS",
                _top_container_io("reads"),
                legend="{{namespace}}/{{pod}} {{container}} {{node}} {{device}}",
                description="cAdvisor filesystem read operations per second grouped by namespace, pod, container, node, and filesystem device on nodes in the selected storage tier.",
                position=dashboard.GridPos(h=10, w=24, y=75),
                table_view=True,
                field=dashboard.FieldConfig(unit="ops"),
            ),
            dashboard.RowPanel(
                title="Cluster-wide service traffic · tier selector does not apply",
                grid_pos=dashboard.GridPos(h=1, w=24, y=85),
                id_val=19,
            ),
            storage_panel(
                12,
                "Cluster-wide S3 bytes received by bucket",
                'topk(${topk}, sum by (bucket) (rate(SeaweedFS_s3_bucket_traffic_received_bytes_total{bucket!=""}[5m])))',
                legend="{{bucket}}",
                description=f"{_SERVICE_SCOPE} Logical bytes received by SeaweedFS S3, broken down by bucket. This is ingress to SeaweedFS and is not the same as physical disk writes.",
                position=dashboard.GridPos(h=10, y=86),
                table_view=True,
                field=dashboard.FieldConfig(unit="Bps"),
            ),
            storage_panel(
                13,
                "Cluster-wide S3 bytes sent by bucket",
                'topk(${topk}, sum by (bucket) (rate(SeaweedFS_s3_bucket_traffic_sent_bytes_total{bucket!=""}[5m])))',
                legend="{{bucket}}",
                description=f"{_SERVICE_SCOPE} Logical bytes sent by SeaweedFS S3, broken down by bucket.",
                position=dashboard.GridPos(h=10, x=12, y=86),
                table_view=True,
                field=dashboard.FieldConfig(unit="Bps"),
            ),
            dashboard.Panel(
                type_val="timeseries",
                id_val=14,
                targets=[
                    loki_query('sum by (namespace) (bytes_rate({namespace=~".+"}[5m]))').query_type("range").build()
                ],
                title="Cluster-wide Loki log bytes by namespace",
                description=f"{_SERVICE_SCOPE} Logical log volume accepted by Loki, grouped by namespace.",
                datasource=loki_datasource(),
                grid_pos=dashboard.GridPos(h=10, y=96),
                options=series_options(sort=common.SortOrder.DESCENDING),
                field_config=dashboard.FieldConfigSource(defaults=dashboard.FieldConfig(unit="Bps")),
            ),
            dashboard.Panel(
                type_val="timeseries",
                id_val=15,
                targets=[
                    loki_query('topk(${topk}, sum by (namespace, pod) (bytes_rate({namespace=~".+"}[5m])))')
                    .query_type("range")
                    .build()
                ],
                title="Cluster-wide Loki log bytes by pod",
                description=f"{_SERVICE_SCOPE} Logical log volume accepted by Loki, grouped by namespace and pod.",
                datasource=loki_datasource(),
                grid_pos=dashboard.GridPos(h=10, x=12, y=96),
                options=series_options(sort=common.SortOrder.DESCENDING),
                field_config=dashboard.FieldConfigSource(defaults=dashboard.FieldConfig(unit="Bps")),
            ),
            storage_panel(
                16,
                "Cluster-wide scraped samples/s by target",
                'topk(${topk}, sum by (job, namespace, service, instance) (sum_over_time(scrape_samples_post_metric_relabeling{job!=""}[5m]) / 300))',
                legend="{{job}} {{namespace}}/{{service}} {{instance}}",
                description=f"{_SERVICE_SCOPE} Estimated samples/s per scrape target, derived from the per-scrape sample count over five minutes. Shows only the selected top rows; this pre-ingestion estimate does not include direct OTLP or Tempo metrics-generator writes counted by Mimir.",
                position=dashboard.GridPos(h=10, y=106),
                table_view=True,
                field=dashboard.FieldConfig(unit="ops"),
            ),
            dashboard.Panel(
                type_val="stat",
                id_val=17,
                targets=[
                    mimir_query(
                        'sum(rate(cortex_distributor_received_samples_total{user="anonymous"}[5m]))', legend="samples/s"
                    ).build()
                ],
                title="Cluster-wide Mimir samples/s",
                description=f"{_SERVICE_SCOPE} Samples accepted by Mimir's distributor for the anonymous tenant, including scrape and direct-write sources. Rejected and deduplicated samples are excluded, so this is not expected to equal the scrape-target estimate.",
                datasource=mimir(),
                grid_pos=dashboard.GridPos(h=10, w=6, x=12, y=106),
                options=stat.Options(reduce_options=last_value()),
                field_config=dashboard.FieldConfigSource(defaults=dashboard.FieldConfig(unit="ops", decimals=0)),
            ),
            dashboard.Panel(
                type_val="stat",
                id_val=18,
                targets=[
                    mimir_query(
                        'sum(sum_over_time(scrape_samples_post_metric_relabeling{job!=""}[5m])) / 300',
                        legend="samples/s",
                    ).build()
                ],
                title="Cluster-wide scraped samples/s",
                description=f"{_SERVICE_SCOPE} Estimated average rate from per-scrape sample counts over five minutes, across all scrape targets. Excludes direct OTLP and Tempo metrics-generator writes sent to Mimir.",
                datasource=mimir(),
                grid_pos=dashboard.GridPos(h=10, w=6, x=18, y=106),
                options=stat.Options(reduce_options=last_value()),
                field_config=dashboard.FieldConfigSource(defaults=dashboard.FieldConfig(unit="ops", decimals=0)),
            ),
        ],
        templating=dashboard.DashboardDashboardTemplating(
            list_val=[
                storage_tier_variable(),
                mimir_multi_variable(
                    name="node",
                    label="Cluster node",
                    query="label_values(kube_node_info, node)",
                    sort=None,
                    current=dashboard.VariableOption(text="All cluster nodes", value=["$__all"]),
                    all_value="optiplex|ovh-.*",
                    regex="/^(optiplex|ovh-.*)$/",
                ),
                topk_variable("Rows"),
            ]
        ),
    )
