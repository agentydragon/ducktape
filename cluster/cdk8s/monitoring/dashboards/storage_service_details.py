"""Storage workload and collector details dashboard."""

from grafana_foundation_sdk.models import dashboard, text

from cluster.cdk8s.monitoring.dashboards.foundation import (
    STORAGE_MACHINE_HELP,
    mimir_multi_variable,
    storage_machine_variables,
    storage_panel,
)
from cluster.cdk8s.monitoring.pod_nodes import pod_node_join
from cluster.cdk8s.seaweedfs import health_promql

_SELECTED_NODE = 'node=~"$node"'
_SEAWEEDFS_JOIN = pod_node_join('namespace="seaweedfs"', _SELECTED_NODE)
_CLICKHOUSE_JOIN = pod_node_join('namespace="clickhouse"', _SELECTED_NODE)

_CNPG_DESCRIPTION = (
    "CNPG exporter database-size values from pods on the selected machine. This database metric is not total "
    "PGDATA filesystem use; replicas report their own copies and must not be added across machines as unique "
    "data."
)
_CNPG_BYTES = f'max by (node, namespace, job, datname) (cnpg_pg_database_size_bytes{{datname!~"template0|template1"}} * {pod_node_join(_SELECTED_NODE)})'

_CNPG_TABLE_LEGEND = "{{job}} {{datname}}.{{schemaname}}.{{relname}}"
_CNPG_TABLE_LABELS = "namespace, job, datname, schemaname, relname"
_CNPG_TABLE_SELECTOR = 'cnpg_pg_table_total_bytes{namespace=~"$pg_namespace", job=~"$pg_job", datname=~"$pg_database", schemaname=~"$pg_schema"}'
# This is a primary-only gauge. Collapsing scrape labels makes the logical table key
# stable and prevents a primary transition from temporarily counting two pods.
_CNPG_TABLE_BYTES = f"max by ({_CNPG_TABLE_LABELS}) ({_CNPG_TABLE_SELECTOR})"
_CNPG_TABLE_BYTES_AT_END = f"max by ({_CNPG_TABLE_LABELS}) ({_CNPG_TABLE_SELECTOR} @ end())"
_CNPG_TABLE_BYTES_TOP_TEN = f"topk(10, {_CNPG_TABLE_BYTES_AT_END})"
_CNPG_TABLE_BYTES_OVER_TIME = f"({_CNPG_TABLE_BYTES} and on ({_CNPG_TABLE_LABELS}) {_CNPG_TABLE_BYTES_TOP_TEN})"
_CNPG_TABLE_GROWTH_1H = f"delta(({_CNPG_TABLE_BYTES})[1h:])"
_CNPG_TABLE_GROWTH_1H_AT_END = f"delta(({_CNPG_TABLE_BYTES})[1h:] @ end())"
_CNPG_TABLE_GROWTH_TOP_TEN = f"topk(10, {_CNPG_TABLE_GROWTH_1H_AT_END} > 0)"
_CNPG_TABLE_GROWTH_OVER_TIME = f"({_CNPG_TABLE_GROWTH_1H} and on ({_CNPG_TABLE_LABELS}) {_CNPG_TABLE_GROWTH_TOP_TEN})"

_COLLECTION_BYTES = f'sum by (node, collection) (max by (node, collection, pod) (SeaweedFS_volumeServer_total_disk_size{{namespace="seaweedfs",type="normal",collection!=""}} * {_SEAWEEDFS_JOIN}))'

_LOGICAL_BUCKET_BYTES = 'max by (bucket) (SeaweedFS_s3_bucket_size_bytes{namespace="seaweedfs",bucket!=""})'

_PHYSICAL_BUCKET_BYTES = 'max by (bucket) (SeaweedFS_s3_bucket_physical_size_bytes{namespace="seaweedfs",bucket!=""})'

_SMALL_REPLICAS = "seaweedfs:small_volume_replicas:lower_bound"
_SMALL_DESCRIPTION = (
    "Minimum number of physical replicas under 1 MiB per named collection across all machines. "
    "Each server can have at most one replica at or above 1 MiB per full MiB of reported data. "
    "Large volumes can hide small ones. Tiny replicas may hold live data. The warning threshold is 36 for one hour."
)

_CLICKHOUSE_DESCRIPTION = (
    "MergeTree bytes reported by ClickHouse pods on the selected machine, including the existing system-table "
    "metric. This per-pod collector detail is separate from host filesystem and Piraeus pool use."
)
_CLICKHOUSE_BYTES = f'(max by (node, namespace, pod) (ClickHouseAsyncMetrics_TotalBytesOfMergeTreeTables{{namespace="clickhouse"}} * {_CLICKHOUSE_JOIN}) + max by (node, namespace, pod) (ClickHouseAsyncMetrics_TotalBytesOfMergeTreeTablesSystem{{namespace="clickhouse"}} * {_CLICKHOUSE_JOIN}))'


def build_dashboard() -> dashboard.Dashboard:
    return dashboard.Dashboard(
        uid="storage-service-details",
        title="Storage workload and collector details",
        tags=["cluster", "storage", "workload", "collector"],
        graph_tooltip=dashboard.DashboardCursorSync.CROSSHAIR,
        time=dashboard.DashboardDashboardTime(from_val="now-24h"),
        refresh="5m",
        schema_version=39,
        version=1,
        panels=[
            dashboard.Panel(
                type_val="text",
                id_val=1,
                title="How to read this dashboard",
                grid_pos=dashboard.GridPos(h=6, w=24),
                options=text.Options(
                    content="These are workload and collector measurements, not a third layer to add to host filesystem or Piraeus pool totals. CNPG database size is not total PGDATA filesystem use. SeaweedFS logical bucket bytes omit replicas; physical bucket and collection values overlap. ClickHouse MergeTree bytes are per-pod collector values.\n\nMachine and Storage tier filter node-owned panels. SeaweedFS S3 bucket panels are cluster-wide and are not filtered by node ownership. CNPG table panels are also cluster-wide; their filters use namespace, job, database, and schema.\n\n"
                    + STORAGE_MACHINE_HELP
                ),
            ),
            dashboard.RowPanel(title="CNPG database detail", grid_pos=dashboard.GridPos(h=1, w=24, y=6), id_val=24),
            storage_panel(
                6,
                "CNPG database size by machine now",
                f"sort_desc({_CNPG_BYTES})",
                legend="{{node}} {{namespace}} {{job}} {{datname}}",
                description=_CNPG_DESCRIPTION,
                position=dashboard.GridPos(y=7),
                table_view=True,
            ),
            storage_panel(
                7,
                "Largest CNPG databases by machine over time",
                f"topk(10, {_CNPG_BYTES})",
                legend="{{node}} {{namespace}} {{job}} {{datname}}",
                description=_CNPG_DESCRIPTION,
                position=dashboard.GridPos(x=12, y=7),
            ),
            dashboard.RowPanel(
                title="CNPG table detail · cluster-wide", grid_pos=dashboard.GridPos(h=1, w=24, y=16), id_val=25
            ),
            storage_panel(
                18,
                "Largest CNPG tables now",
                f"sort_desc(topk(10, {_CNPG_TABLE_BYTES}))",
                legend=_CNPG_TABLE_LEGEND,
                description="Current allocated bytes for the ten largest tables and materialized views across the selected CNPG namespaces and jobs. The exporter reports the primary only. Grouping by namespace, job, database, schema, and relation collapses pod labels and avoids counting overlapping primary scrapes twice. The Machine and Storage tier selectors do not apply.",
                position=dashboard.GridPos(y=17, w=24, h=8),
                table_view=True,
            ),
            storage_panel(
                19,
                "Largest CNPG tables over time",
                _CNPG_TABLE_BYTES_OVER_TIME,
                legend=_CNPG_TABLE_LEGEND,
                description="Allocated bytes over time for the ten largest tables at the end of the selected time range. The end-ranked set stays fixed for the whole graph. The exporter reports the primary only; grouping by the logical table labels collapses pod labels and avoids counting overlapping primary scrapes twice.",
                position=dashboard.GridPos(x=0, y=26, w=12, h=8),
            ),
            storage_panel(
                20,
                "Fastest-growing CNPG tables · 1h byte change",
                _CNPG_TABLE_GROWTH_OVER_TIME,
                legend=_CNPG_TABLE_LEGEND,
                description="One-hour change in allocated table bytes, calculated with delta because the source is a gauge. The ten fastest growers at the end of the selected range stay fixed for the whole graph; earlier points for those tables may be flat or negative. The metric is newly collected, so until a full hour is available this rolling estimate uses the samples collected so far and extrapolates across the one-hour window. The exporter reports the primary only; grouping by logical table labels avoids counting overlapping primary scrapes twice.",
                position=dashboard.GridPos(x=12, y=26, w=12, h=8),
            ),
            dashboard.RowPanel(
                title="SeaweedFS volume-server detail", grid_pos=dashboard.GridPos(h=1, w=24, y=36), id_val=40
            ),
            storage_panel(
                8,
                "SeaweedFS volume-server disks by machine now",
                f'sort_desc(max by (node, pod, name, type) (SeaweedFS_volumeServer_resource{{namespace="seaweedfs",type=~"all|avail|used"}} * {_SEAWEEDFS_JOIN}))',
                legend="{{node}} {{pod}} {{name}} {{type}}",
                description="Volume-server all/available/used resource gauges from pods on the selected machine. These per-server values are collector detail and are not additive to the filesystem or Piraeus pool totals.",
                position=dashboard.GridPos(y=37),
                table_view=True,
            ),
            storage_panel(
                9,
                "SeaweedFS volume-server disk use by machine over time",
                f'max by (node, pod, name) (SeaweedFS_volumeServer_resource{{namespace="seaweedfs",type="used"}} * {_SEAWEEDFS_JOIN})',
                legend="{{node}} {{pod}} {{name}}",
                description="Volume-server reported used bytes per selected storage node and server disk. This is a per-collector view; do not add it to the independent pool and filesystem accounting layers.",
                position=dashboard.GridPos(x=12, y=37),
            ),
            storage_panel(
                14,
                "SeaweedFS collection bytes by machine now",
                f"sort_desc({_COLLECTION_BYTES})",
                legend="{{node}} {{collection}}",
                description="Collection bytes reported by volume-server pods on the selected machine. Each replica is counted on its storage node; these collector values overlap physical bucket bytes.",
                position=dashboard.GridPos(y=46),
                table_view=True,
            ),
            storage_panel(
                15,
                "Largest SeaweedFS collections by machine over time",
                f"topk(10, {_COLLECTION_BYTES})",
                legend="{{node}} {{collection}}",
                description="Collection bytes reported by volume-server pods on the selected machine over time. Each replica is counted on its storage node; these collector values overlap physical bucket bytes.",
                position=dashboard.GridPos(x=12, y=46),
            ),
            dashboard.RowPanel(
                title="SeaweedFS S3 bucket detail · cluster-wide",
                grid_pos=dashboard.GridPos(h=1, w=24, y=55),
                id_val=41,
            ),
            storage_panel(
                10,
                "SeaweedFS S3 logical bucket size now (cluster-wide)",
                f"sort_desc({_LOGICAL_BUCKET_BYTES})",
                legend="{{bucket}}",
                description="Logical S3 object bytes by bucket across the cluster. The Machine selector does not apply because this metric has no storage-node ownership.",
                position=dashboard.GridPos(y=56),
                table_view=True,
            ),
            storage_panel(
                11,
                "Largest SeaweedFS S3 logical buckets over time (cluster-wide)",
                f"topk(10, {_LOGICAL_BUCKET_BYTES})",
                legend="{{bucket}}",
                description="Logical S3 object bytes by bucket across the cluster. The Machine selector does not apply because this metric has no storage-node ownership; logical bytes omit replicas.",
                position=dashboard.GridPos(x=12, y=56),
            ),
            storage_panel(
                12,
                "SeaweedFS S3 physical bucket size now (cluster-wide)",
                f"sort_desc({_PHYSICAL_BUCKET_BYTES})",
                legend="{{bucket}}",
                description="S3-reported physical bucket bytes across the cluster. The Machine selector does not apply because this metric has no storage-node ownership.",
                position=dashboard.GridPos(y=65),
                table_view=True,
            ),
            storage_panel(
                13,
                "Largest SeaweedFS S3 physical buckets over time (cluster-wide)",
                f"topk(10, {_PHYSICAL_BUCKET_BYTES})",
                legend="{{bucket}}",
                description="S3-reported physical bucket bytes across the cluster. The Machine selector does not apply because this metric has no storage-node ownership; these overlap with collection-level replica bytes.",
                position=dashboard.GridPos(x=12, y=65),
            ),
            dashboard.RowPanel(
                title="SeaweedFS sparse volumes · cluster-wide", grid_pos=dashboard.GridPos(h=1, w=24, y=74), id_val=43
            ),
            storage_panel(
                21,
                "Minimum replicas under 1 MiB by collection now",
                f"sort_desc({_SMALL_REPLICAS})",
                legend="{{collection}}",
                description=_SMALL_DESCRIPTION,
                position=dashboard.GridPos(y=75),
                field=dashboard.FieldConfig(unit="short", decimals=0),
                table_view=True,
            ),
            storage_panel(
                22,
                "Minimum replicas under 1 MiB over time · top 10 at range end",
                f"{_SMALL_REPLICAS} and on (collection) topk(10, {_SMALL_REPLICAS} @ end())",
                legend="{{collection}}",
                description=_SMALL_DESCRIPTION,
                position=dashboard.GridPos(x=12, y=75),
                field=dashboard.FieldConfig(unit="short", decimals=0, min_val=0),
            ),
            dashboard.RowPanel(
                title="ClickHouse MergeTree detail", grid_pos=dashboard.GridPos(h=1, w=24, y=84), id_val=42
            ),
            storage_panel(
                16,
                "ClickHouse MergeTree bytes by machine now",
                f"sort_desc({_CLICKHOUSE_BYTES})",
                legend="{{node}} {{pod}}",
                description=_CLICKHOUSE_DESCRIPTION,
                position=dashboard.GridPos(y=85),
                table_view=True,
            ),
            storage_panel(
                17,
                "ClickHouse MergeTree bytes by machine over time",
                _CLICKHOUSE_BYTES,
                legend="{{node}} {{pod}}",
                description=_CLICKHOUSE_DESCRIPTION,
                position=dashboard.GridPos(x=12, y=85),
            ),
            dashboard.RowPanel(
                title="SeaweedFS service health", grid_pos=dashboard.GridPos(h=1, w=24, y=94), id_val=47
            ),
            storage_panel(
                44,
                "Master heartbeat stream errors · 5 min",
                health_promql.MASTER_HEARTBEAT_STREAM_ERRORS_5M,
                legend="Cluster total",
                description=(
                    "Cluster-wide five-minute increase in the SeaweedFS masters' type=error heartbeat counters. "
                    "This matches the warning threshold of more than 10 errors for 2 minutes. It records heartbeat "
                    "stream errors and does not prove that a volume server missed the master's timeout or left topology."
                ),
                position=dashboard.GridPos(y=95),
                field=dashboard.FieldConfig(unit="short", min_val=0),
            ),
            storage_panel(
                45,
                "Volume-server master disconnections · 1 h",
                health_promql.VOLUME_SERVER_MASTER_DISCONNECTIONS_1H,
                legend="{{pod}} {{address}}",
                description=(
                    "One-hour increase in the SeaweedFS volume-server master-disconnection counter by server pod "
                    "and master address. Correlate changes with heartbeat errors and replica placement before "
                    "treating them as an outage."
                ),
                position=dashboard.GridPos(x=12, y=95),
                field=dashboard.FieldConfig(unit="short", min_val=0),
            ),
            storage_panel(
                46,
                "Recent volume-server OOM terminations · 24 h",
                health_promql.VOLUME_SERVER_OOM_AGE_SECONDS_24H_RECORDING,
                legend="{{pod}} {{uid}}",
                description=(
                    "Age in seconds of volume-container terminations for which kube-state-metrics reported "
                    "reason=OOMKilled, limited to termination timestamps in the past 24 hours. Reason and "
                    "timestamp are joined at each evaluation by pod UID before retaining the event, so a later "
                    "non-OOM termination cannot make an older OOM look newer. An empty table means no recent OOM "
                    "termination is currently reported."
                ),
                position=dashboard.GridPos(y=104, w=24, h=8),
                table_view=True,
                field=dashboard.FieldConfig(unit="s", decimals=0, min_val=0),
            ),
        ],
        templating=dashboard.DashboardDashboardTemplating(
            list_val=[
                *storage_machine_variables(),
                mimir_multi_variable(
                    name="pg_namespace",
                    label="PG namespace",
                    query="label_values(cnpg_pg_table_total_bytes, namespace)",
                ),
                mimir_multi_variable(
                    name="pg_job",
                    label="PG cluster job",
                    query='label_values(cnpg_pg_table_total_bytes{namespace=~"$pg_namespace"}, job)',
                ),
                mimir_multi_variable(
                    name="pg_database",
                    label="Database",
                    query='label_values(cnpg_pg_table_total_bytes{namespace=~"$pg_namespace",job=~"$pg_job"}, datname)',
                ),
                mimir_multi_variable(
                    name="pg_schema",
                    label="Schema",
                    query='label_values(cnpg_pg_table_total_bytes{namespace=~"$pg_namespace",job=~"$pg_job",datname=~"$pg_database"}, schemaname)',
                ),
            ]
        ),
    )
