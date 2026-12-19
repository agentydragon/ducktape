"""Piraeus volume I/O dashboard: disk traffic per volume replica, measured on each node's backing LV."""

from grafana_foundation_sdk.models import dashboard, text

from cluster.cdk8s.monitoring.dashboards.foundation import (
    SELECTED_NODE_EXPORTER_JOIN,
    WHOLE_DISK_DEVICE_MATCHER,
    data_physical_disk_series,
    field_override,
    merged_table,
    mimir,
    mimir_multi_variable,
    mimir_table_query,
    storage_panel,
    storage_tier_variable,
    topk_variable,
)

_SERVICE_SCOPE = "Cluster-wide service telemetry; storage tier and node selection do not apply."
_VOLUME_LABELS = "node, namespace, persistentvolumeclaim, storageclass"
# `storage_tier` expands to `ssd`, `hdd` or `ssd|hdd`; Piraeus StorageClasses are `piraeus-<tier>-*`.
_CLAIMS = (
    "max by (volumename, namespace, persistentvolumeclaim, storageclass) "
    '(kube_persistentvolumeclaim_info{storageclass=~"piraeus-($storage_tier)-.+"})'
)


def _volume_rate(metric: str) -> str:
    """Per-replica node-exporter rate on the thin LV beneath DRBD, labeled by the PVC it backs.

    The LV is the DRBD backing device, so it sees this node's local writes and writes replicated from
    peers, but not reads served by a peer. `lv_name` is `<PV name>_00000`.
    """
    lv = (
        f'rate(node_disk_{metric}_total{{device=~"dm-.+"}}[5m])'
        " * on (instance, device) group_left (lv_name) max by (instance, device, lv_name) "
        '(node_disk_device_mapper_info{lv_name=~"pvc-.+_00000"})'
        f" * {SELECTED_NODE_EXPORTER_JOIN}"
    )
    return (
        f"sum by ({_VOLUME_LABELS}) ("
        f'label_replace(sum by (node, lv_name) ({lv}), "volumename", "$1", "lv_name", "(pvc-.+)_00000") '
        f"* on (volumename) group_left (namespace, persistentvolumeclaim, storageclass) {_CLAIMS})"
    )


def _unattributed(metric: str) -> str:
    """Bytes the data disk moved beyond the volumes' LVs: thin-pool metadata, resync and anything outside Piraeus."""
    disk = data_physical_disk_series(
        f"sum by (node, device) (rate(node_disk_{metric}_total{{{WHOLE_DISK_DEVICE_MATCHER}}}[5m]) * {SELECTED_NODE_EXPORTER_JOIN})"
    )
    return f"sum by (node) ({disk}) - on (node) sum by (node) ({_volume_rate(metric)})"


def _volume_panel(panel_id: int, title: str, metric: str, unit: str, *, y: int, x: int) -> dashboard.Panel:
    return storage_panel(
        panel_id,
        title,
        f"topk(${{topk}}, {_volume_rate(metric)})",
        legend="{{namespace}}/{{persistentvolumeclaim}} on {{node}}",
        description="node-exporter rate on each volume replica's backing LV. One series per replica (node, PVC), so a "
        "replicated volume appears once per node holding a copy. Not additive with container or S3 panels.",
        position=dashboard.GridPos(h=10, w=12, x=x, y=y),
        field=dashboard.FieldConfig(unit=unit),
    )


def build_dashboard() -> dashboard.Dashboard:
    return dashboard.Dashboard(
        uid="volume-io",
        title="Storage I/O by volume",
        tags=["cluster", "storage", "io", "piraeus"],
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
                grid_pos=dashboard.GridPos(h=7, w=24),
                options=text.Options(
                    content="Each row is one **replica** of a Piraeus volume: the node-exporter counters of the thin LV (`pvc-<uid>_00000`) that backs the volume's DRBD device on that node, joined to its PVC. A volume replicated to two nodes has two rows, so this answers what each disk actually did, once, with no double counting between a volume and its replicas. The LV sees writes issued locally and writes replicated from peers, and reads served by this node; reads that a peer serves are on the peer's row. CNPG replicas are separate PVCs and separate rows.\n\nSeaweedFS volume servers are one PVC each, so they are one row for all their buckets. SeaweedFS exposes no per-bucket I/O on volume servers, so the **Cluster-wide service traffic** panels show S3 logical bytes per bucket next to it: they say which buckets drive load, not which disk serves it.\n\nIOPS here are LV requests before the block layer merges them, so a node's volumes can sum to more IOPS than its disk completes. Byte rates do add up: **Unattributed** is the data disk's bytes minus the volumes' bytes (thin-pool metadata, resync, anything outside Piraeus). Volumes and the disk are different layers from container (cAdvisor) and S3 numbers; do not add across layers. Rates use a fixed 5-minute window."
                ),
            ),
            dashboard.Panel(
                type_val="table",
                id_val=2,
                targets=[
                    mimir_table_query(_volume_rate(metric), ref_id=ref_id).build()
                    for ref_id, metric in (
                        ("A", "written_bytes"),
                        ("B", "read_bytes"),
                        ("C", "writes_completed"),
                        ("D", "reads_completed"),
                    )
                ],
                title="Volume replicas",
                description="One row per volume replica on a node in the selected tier, from the node-exporter counters of its backing LV.",
                datasource=mimir(),
                grid_pos=dashboard.GridPos(h=14, w=24, y=7),
                transformations=merged_table(
                    {
                        "node": "Node",
                        "namespace": "Namespace",
                        "persistentvolumeclaim": "PVC",
                        "storageclass": "StorageClass",
                        "Value #A": "Write B/s",
                        "Value #B": "Read B/s",
                        "Value #C": "Write IOPS",
                        "Value #D": "Read IOPS",
                    },
                    sort_by="Value #A",
                ),
                field_config=dashboard.FieldConfigSource(
                    defaults=dashboard.FieldConfig(unit="short"),
                    overrides=[
                        field_override("Write B/s", {"unit": "Bps"}),
                        field_override("Read B/s", {"unit": "Bps"}),
                        field_override("Write IOPS", {"unit": "ops"}),
                        field_override("Read IOPS", {"unit": "ops"}),
                    ],
                ),
            ),
            _volume_panel(3, "Volume replica write throughput", "written_bytes", "Bps", y=21, x=0),
            _volume_panel(4, "Volume replica read throughput", "read_bytes", "Bps", y=21, x=12),
            _volume_panel(5, "Volume replica write IOPS", "writes_completed", "ops", y=31, x=0),
            _volume_panel(6, "Volume replica read IOPS", "reads_completed", "ops", y=31, x=12),
            dashboard.RowPanel(
                title="Unattributed disk traffic · data disk minus volumes",
                grid_pos=dashboard.GridPos(h=1, w=24, y=41),
                id_val=7,
            ),
            storage_panel(
                8,
                "Unattributed write throughput by node",
                _unattributed("written_bytes"),
                legend="{{node}}",
                description="Bytes per second the node's data disk wrote beyond its volumes' LVs: thin-pool metadata, resync and anything outside Piraeus. Nodes whose system disk is unknown are omitted. Bytes only: IOPS do not subtract because LV requests are counted before merging.",
                position=dashboard.GridPos(h=8, w=12, y=42),
                field=dashboard.FieldConfig(unit="Bps"),
            ),
            storage_panel(
                9,
                "Unattributed read throughput by node",
                _unattributed("read_bytes"),
                legend="{{node}}",
                description="Bytes per second the node's data disk read beyond its volumes' LVs: thin-pool metadata, resync source reads and anything outside Piraeus. Nodes whose system disk is unknown are omitted.",
                position=dashboard.GridPos(h=8, w=12, x=12, y=42),
                field=dashboard.FieldConfig(unit="Bps"),
            ),
            dashboard.RowPanel(
                title="Cluster-wide service traffic · not disk I/O, tier and node selectors do not apply",
                grid_pos=dashboard.GridPos(h=1, w=24, y=50),
                id_val=10,
            ),
            storage_panel(
                11,
                "Cluster-wide S3 bytes received by bucket",
                'topk(${topk}, sum by (bucket) (rate(SeaweedFS_s3_bucket_traffic_received_bytes_total{bucket!=""}[5m])))',
                legend="{{bucket}}",
                description=f"{_SERVICE_SCOPE} Logical bytes received by SeaweedFS S3 per bucket. No node or disk is attached, and it is not physical writes: replication, vacuum and index writes are not in it.",
                position=dashboard.GridPos(h=10, w=12, y=51),
                table_view=True,
                field=dashboard.FieldConfig(unit="Bps"),
            ),
            storage_panel(
                12,
                "Cluster-wide S3 bytes sent by bucket",
                'topk(${topk}, sum by (bucket) (rate(SeaweedFS_s3_bucket_traffic_sent_bytes_total{bucket!=""}[5m])))',
                legend="{{bucket}}",
                description=f"{_SERVICE_SCOPE} Logical bytes sent by SeaweedFS S3 per bucket. No node or disk is attached.",
                position=dashboard.GridPos(h=10, w=12, x=12, y=51),
                table_view=True,
                field=dashboard.FieldConfig(unit="Bps"),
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
