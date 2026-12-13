"""Panels shared by the home network overview and gateway detail dashboards."""

from collections.abc import Sequence

from grafana_foundation_sdk.builders import prometheus
from grafana_foundation_sdk.cog.variants import Dataquery
from grafana_foundation_sdk.models import common, dashboard, statetimeline

from cluster.cdk8s.monitoring.dashboards.foundation import mimir, mimir_query, stat_options


def stat_panel(
    panel_id: int,
    title: str,
    query: prometheus.Dataquery,
    *,
    grid_pos: dashboard.GridPos,
    field_config: dashboard.FieldConfigSource,
    description: str | None = None,
    color_mode: common.BigValueColorMode = common.BigValueColorMode.BACKGROUND,
) -> dashboard.Panel:
    return dashboard.Panel(
        type_val="stat",
        id_val=panel_id,
        targets=[query.build()],
        title=title,
        description=description,
        datasource=mimir(),
        grid_pos=grid_pos,
        options=stat_options(color_mode),
        field_config=field_config,
    )


def uptime_fields() -> dashboard.FieldConfigSource:
    return dashboard.FieldConfigSource(
        defaults=dashboard.FieldConfig(
            unit="s",
            thresholds=dashboard.ThresholdsConfig(
                steps=[dashboard.Threshold(color="orange"), dashboard.Threshold(value=3600, color="green")]
            ),
        )
    )


def up_down_fields(*, timeline: bool = False) -> dashboard.FieldConfigSource:
    return dashboard.FieldConfigSource(
        defaults=dashboard.FieldConfig(
            mappings=[
                dashboard.ValueMap(
                    options={
                        "0": dashboard.ValueMappingResult(text="Down", color="red"),
                        "1": dashboard.ValueMappingResult(text="Up", color="green"),
                    }
                )
            ],
            thresholds=dashboard.ThresholdsConfig(
                steps=[dashboard.Threshold(color="red"), dashboard.Threshold(value=1, color="green")]
            ),
            custom=statetimeline.FieldConfig(fill_opacity=80) if timeline else None,
        )
    )


def link_timeline(
    panel_id: int, title: str, queries: Sequence[tuple[str, str]], *, description: str, grid_pos: dashboard.GridPos
) -> dashboard.Panel:
    return dashboard.Panel(
        type_val="state-timeline",
        id_val=panel_id,
        targets=[
            mimir_query(expr, legend=legend, ref_id=chr(ord("A") + index)).build()
            for index, (expr, legend) in enumerate(queries)
        ],
        title=title,
        description=description,
        datasource=mimir(),
        grid_pos=grid_pos,
        options=statetimeline.Options(
            per_page=None,
            show_value=common.VisibilityMode.NEVER,
            row_height=0.8,
            tooltip=common.VizTooltipOptions(sort=common.SortOrder.NONE),
        ),
        field_config=up_down_fields(timeline=True),
    )


def gateway_error_queries(interface: str, *, legend_prefix: str = "") -> list[Dataquery]:
    return [
        mimir_query(
            f"increase(att_gateway_{interface}_{direction}_{kind}_total[5m])",
            legend=f"{legend_prefix}{label} {kind}",
            ref_id=chr(ord("A") + index),
        ).build()
        for index, (direction, label, kind) in enumerate(
            (direction, label, kind)
            for direction, label in (("receive", "rx"), ("transmit", "tx"))
            for kind in ("errors", "drops")
        )
    ]
