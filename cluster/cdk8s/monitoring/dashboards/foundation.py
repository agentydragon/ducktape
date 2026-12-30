"""Shared query and presentation defaults for authored Grafana dashboards."""

from collections.abc import Mapping, Sequence

from grafana_foundation_sdk.builders import loki, prometheus, timeseries
from grafana_foundation_sdk.builders.common import VizLegendOptions, VizTooltipOptions
from grafana_foundation_sdk.builders.dashboard import QueryVariable
from grafana_foundation_sdk.cog.runtime import UnknownDataquery
from grafana_foundation_sdk.models import (  # Builder/model name collision.
    barchart,
    common,
    dashboard,
    prometheus as prometheus_model,
    stat,
    timeseries as timeseries_model,
)

from cluster.cdk8s.monitoring.pod_nodes import NODE_EXPORTER_LABELS, pod_node_join

SELECTED_NODE_EXPORTER_JOIN = pod_node_join(NODE_EXPORTER_LABELS, 'node=~"$node"')
_WHOLE_DISK_PATTERN = "nvme[0-9]+n[0-9]+|mmcblk[0-9]+|[a-z]+"
WHOLE_DISK_DEVICE_MATCHER = f'device=~"{_WHOLE_DISK_PATTERN}"'

_SYSTEM_DISK_DEVICE_INFO = (
    "max by (node, device) (label_replace("
    f'cluster:talos_system_disk_device_info{{disk=~"{_WHOLE_DISK_PATTERN}"}}, '
    '"device", "$1", "disk", "(.*)"))'
)
_SYSTEM_DISK_NODES = f"max by (node) ({_SYSTEM_DISK_DEVICE_INFO})"


def data_physical_disk_series(expression: str) -> str:
    """Keep the series of whole disks other than the Talos /var disk, on nodes where that disk is known."""
    return (
        f"(({expression}) and on (node) ({_SYSTEM_DISK_NODES})) unless on (node, device) ({_SYSTEM_DISK_DEVICE_INFO})"
    )


def classify_physical_disk_series(expression: str) -> str:
    """Add system/data roles from Talos /var metadata, leaving unmapped nodes unclassified."""
    system = f"({expression}) and on (node, device) ({_SYSTEM_DISK_DEVICE_INFO})"
    data = data_physical_disk_series(expression)
    unclassified = f"({expression}) unless on (node) ({_SYSTEM_DISK_NODES})"
    return " or ".join(
        f'label_replace(({series}), "disk_role", "{role}", "device", ".*")'
        for role, series in (("system", system), ("data", data), ("unclassified", unclassified))
    )


def scoped_query(job: str):
    """A `_query`-style builder scoping every metric to the `job` selector."""

    def query(metric: str, labels: str = "") -> str:
        extra_labels = f", {labels}" if labels else ""
        return f"{metric}{{{job}{extra_labels}}}"

    return query


def mimir() -> common.DataSourceRef:
    """The Operator replaces this input with the provisioned datasource UID."""
    return common.DataSourceRef(type_val="prometheus", uid="${DS_MIMIR}")


def mimir_query(expr: str, legend: str | None = None, ref_id: str = "A") -> prometheus.Dataquery:
    """Grafana defaults to range queries; use .instant() for a current-value query."""
    query = prometheus.Dataquery().datasource(mimir()).expr(expr).ref_id(ref_id)
    if legend is not None:
        query.legend_format(legend)
    return query


def mimir_table_query(expr: str, legend: str | None = None, ref_id: str = "A") -> prometheus.Dataquery:
    return mimir_query(expr, legend, ref_id).format(prometheus_model.PromQueryFormat.TABLE).instant()


def line_panel() -> timeseries.Panel:
    return (
        timeseries.Panel()
        .datasource(mimir())
        .draw_style(common.GraphDrawStyle.LINE)
        .line_width(1)
        .fill_opacity(10)
        .show_points(common.VisibilityMode.NEVER)
        .tooltip(VizTooltipOptions().mode(common.TooltipDisplayMode.MULTI).sort(common.SortOrder.DESCENDING))
    )


def mimir_timeseries_panel(
    panel_id: int,
    title: str,
    expression: str,
    legend: str | None = None,
    *,
    unit: str = "short",
    description: str | None = None,
) -> timeseries.Panel:
    x = 0 if panel_id % 2 else 12
    y = ((panel_id - 1) // 2) * 8
    panel = (
        line_panel()
        .id(panel_id)
        .title(title)
        .grid_pos(dashboard.GridPos(h=8, x=x, y=y, w=12))
        .unit(unit)
        .legend(VizLegendOptions().display_mode(common.LegendDisplayMode.LIST).show_legend(True))
        .with_target(mimir_query(expression, legend))
    )
    if description:
        panel.description(description)
    return panel


def loki_datasource() -> common.DataSourceRef:
    return common.DataSourceRef(type_val="loki", uid="${DS_LOKI}")


def loki_query(expr: str, legend: str | None = None) -> loki.Dataquery:
    query = loki.Dataquery().datasource(loki_datasource()).expr(expr).ref_id("A")
    if legend is not None:
        query.legend_format(legend)
    return query


class HeaderLink(dashboard.DashboardLink):
    def to_json(self) -> dict[str, object]:
        payload = super().to_json()
        # The SDK cannot omit placement; Grafana requires it absent for header links.
        payload.pop("placement")
        return payload


def last_value() -> common.ReduceDataOptions:
    return common.ReduceDataOptions(values=False, calcs=["lastNotNull"], fields="")


def series_options(
    sort: common.SortOrder = common.SortOrder.NONE, *, legend_calcs: Sequence[str] | None = None
) -> timeseries_model.Options:
    return timeseries_model.Options(
        legend=common.VizLegendOptions(
            show_legend=True,
            display_mode=common.LegendDisplayMode.TABLE if legend_calcs is not None else common.LegendDisplayMode.LIST,
            calcs=list(legend_calcs) if legend_calcs is not None else None,
        ),
        tooltip=common.VizTooltipOptions(mode=common.TooltipDisplayMode.MULTI, sort=sort),
    )


def stat_options(color_mode: common.BigValueColorMode = common.BigValueColorMode.VALUE) -> stat.Options:
    return stat.Options(graph_mode=common.BigValueGraphMode.NONE, color_mode=color_mode, reduce_options=last_value())


def merged_table(
    columns: Mapping[str, str], *, sort_by: str, positions: Mapping[str, int] | None = None
) -> list[dashboard.DataTransformerConfig]:
    """Merge instant queries, hide time and sort descending after renaming the fields."""
    indexes = {name: i for i, name in enumerate(columns)}
    if positions:
        indexes.update(positions)
    return [
        dashboard.DataTransformerConfig(id_val="merge", options={}),
        dashboard.DataTransformerConfig(
            id_val="organize",
            options={"excludeByName": {"Time": True}, "indexByName": indexes, "renameByName": columns},
        ),
        dashboard.DataTransformerConfig(
            id_val="sortBy", options={"fields": {}, "sort": [{"field": columns[sort_by], "desc": True}]}
        ),
    ]


def field_override(
    name: str, properties: Mapping[str, object], *, regex: bool = False
) -> dashboard.DashboardFieldConfigSourceOverrides:
    return dashboard.DashboardFieldConfigSourceOverrides(
        matcher=dashboard.MatcherConfig(id_val="byRegexp" if regex else "byName", options=name),
        properties=[dashboard.DynamicConfigValue(id_val=key, value=value) for key, value in properties.items()],
    )


def line_style(draw_style: common.GraphDrawStyle | None = common.GraphDrawStyle.LINE) -> common.GraphFieldConfig:
    return common.GraphFieldConfig(
        draw_style=draw_style, line_width=2, fill_opacity=10, show_points=common.VisibilityMode.NEVER, span_nulls=False
    )


def postgres_datasource() -> common.DataSourceRef:
    return common.DataSourceRef(type_val="grafana-postgresql-datasource", uid="cdviz")


def postgres_query(sql: str, format: str = "table", ref_id: str = "A") -> UnknownDataquery:
    # The SDK has no PostgreSQL query model; keep the plugin's native query shape.
    return UnknownDataquery(
        {
            "datasource": postgres_datasource(),
            "editorMode": "code",
            "format": format,
            "rawQuery": True,
            "rawSql": sql,
            "refId": ref_id,
        }
    )


def clickhouse_datasource() -> common.DataSourceRef:
    return common.DataSourceRef(type_val="grafana-clickhouse-datasource", uid="clickhouse")


def clickhouse_query(sql: str, format: int = 0) -> UnknownDataquery:
    # The SDK has no ClickHouse query model; keep the plugin's native query shape.
    return UnknownDataquery(
        {"datasource": clickhouse_datasource(), "format": format, "queryType": "sql", "rawSql": sql, "refId": "A"}
    )


def mimir_multi_variable(
    *,
    name: str,
    label: str | None,
    query: str,
    current: dashboard.VariableOption | None = None,
    refresh: dashboard.VariableRefresh = dashboard.VariableRefresh.ON_DASHBOARD_LOAD,
    sort: dashboard.VariableSort | None = dashboard.VariableSort.ALPHABETICAL_ASC,
    all_value: str | None = None,
    regex: str | None = None,
    hide: dashboard.VariableHide | None = None,
) -> dashboard.VariableModel:
    return dashboard.VariableModel(
        name=name,
        label=label,
        query=query,
        datasource=mimir(),
        current=current if current is not None else dashboard.VariableOption(text="All", value=["$__all"]),
        multi=True,
        refresh=refresh,
        sort=sort,
        include_all=True,
        all_value=all_value,
        regex=regex,
        hide=hide,
        definition=query,
    )


def mimir_multi_query_variable(name: str, label: str, query: str) -> QueryVariable:
    """`mimir_multi_variable`'s builder twin, since `Dashboard.with_variable` takes builders: multi-select,
    All by default and matching anything, unsorted."""
    return (
        QueryVariable(name)
        .label(label)
        .datasource(mimir())
        .definition(query)
        .query(query)
        .include_all(True)
        .multi(True)
        .all_value(".*")
        .refresh(dashboard.VariableRefresh.ON_DASHBOARD_LOAD)
        .current(dashboard.VariableOption(text="All", value=["$__all"]))
    )


def storage_panel(
    panel_id: int,
    title: str,
    expr: str,
    *,
    legend: str,
    description: str,
    position: dashboard.GridPos,
    table_view: bool = False,
    field: dashboard.FieldConfig | None = None,
) -> dashboard.Panel:
    query = mimir_table_query(expr, legend=legend) if table_view else mimir_query(expr, legend=legend)
    return dashboard.Panel(
        type_val="table" if table_view else "timeseries",
        id_val=panel_id,
        title=title,
        description=description,
        datasource=mimir(),
        grid_pos=position,
        targets=[query.build()],
        transformations=[dashboard.DataTransformerConfig(id_val="organize", options={"excludeByName": {"Time": True}})]
        if table_view
        else None,
        options=None if table_view else series_options(sort=common.SortOrder.DESCENDING),
        field_config=dashboard.FieldConfigSource(
            defaults=field if field is not None else dashboard.FieldConfig(unit="bytes")
        ),
    )


def storage_bar_options(axis: str) -> barchart.Options:
    return barchart.Options(
        x_field=axis,
        orientation=common.VizOrientation.HORIZONTAL,
        stacking=common.StackingMode.NORMAL,
        show_value=common.VisibilityMode.NEVER,
        bar_width=0.8,
        tooltip=common.VizTooltipOptions(
            mode=common.TooltipDisplayMode.MULTI, sort=common.SortOrder.DESCENDING, hide_zeros=True
        ),
    )


def storage_bar_fields(overrides: list[dashboard.DashboardFieldConfigSourceOverrides]) -> dashboard.FieldConfigSource:
    return dashboard.FieldConfigSource(
        defaults=dashboard.FieldConfig(
            unit="bytes",
            min_val=0,
            color=dashboard.FieldColor(mode=dashboard.FieldColorModeId.PALETTE_CLASSIC),
            custom=barchart.FieldConfig(
                line_width=0, fill_opacity=85, axis_placement=common.AxisPlacement.AUTO, axis_soft_min=0
            ),
        ),
        overrides=overrides,
    )


STORAGE_MACHINE_HELP = (
    "The Storage tier selector filters by node labels; Machine filters node-owned panels. This is node-level "
    "filtering. If a node later has both SSD and HDD, per-device media labels will be needed to separate "
    "those disks."
)
STORAGE_TIER_LABEL = "label_storage_allegedly_works_tier"
STORAGE_TIER_MATCHER = f'{STORAGE_TIER_LABEL}=~"$storage_tier"'


def storage_tier_variable() -> dashboard.VariableModel:
    return dashboard.VariableModel(
        type_val=dashboard.VariableType.CUSTOM,
        name="storage_tier",
        label="Storage tier",
        query="SSD : ssd,HDD : hdd,Both : ssd|hdd",
        current=dashboard.VariableOption(selected=True, text="Both", value="ssd|hdd"),
        options=[
            dashboard.VariableOption(selected=False, text="SSD", value="ssd"),
            dashboard.VariableOption(selected=False, text="HDD", value="hdd"),
            dashboard.VariableOption(selected=True, text="Both", value="ssd|hdd"),
        ],
    )


def storage_machine_variables() -> list[dashboard.VariableModel]:
    return [
        storage_tier_variable(),
        mimir_multi_variable(
            name="node", label="Machine", query=f"label_values(kube_node_labels{{{STORAGE_TIER_MATCHER}}}, node)"
        ),
    ]


def topk_variable(label: str) -> dashboard.VariableModel:
    """The `$topk` row-count choice that a panel's `topk(${topk}, ...)` reads."""
    return dashboard.VariableModel(
        type_val=dashboard.VariableType.CUSTOM,
        name="topk",
        label=label,
        query="10,25,50",
        current=dashboard.VariableOption(text="10", value="10"),
        options=[
            dashboard.VariableOption(selected=True, text="10", value="10"),
            dashboard.VariableOption(selected=False, text="25", value="25"),
            dashboard.VariableOption(selected=False, text="50", value="50"),
        ],
    )
