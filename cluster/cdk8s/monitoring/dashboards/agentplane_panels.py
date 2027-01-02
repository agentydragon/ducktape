"""Agentplane dashboard layout: four summary stats above two columns of time series."""

from grafana_foundation_sdk.builders import stat
from grafana_foundation_sdk.builders.common import ReduceDataOptions, StackingConfig, VizLegendOptions
from grafana_foundation_sdk.builders.dashboard import Dashboard, FieldColor, ThresholdsConfig
from grafana_foundation_sdk.models import common, dashboard

from cluster.cdk8s.monitoring.dashboards.foundation import HeaderLink, line_panel, mimir, mimir_query

_PAGES = {
    "agentplane-services": "Services",
    "agentplane-environments": "Environments",
    "agentplane-runtime-gateway": "Runtime Gateway",
    "agentplane-go-runtime": "Go runtime",
    "agentplane": "Sampler",
    "agentplane-code-mode": "Code Mode",
    "agentplane-history": "History",
    "agentplane-postgres": "PostgreSQL",
    "agentplane-github-observer": "GitHub Observer",
}


class AgentplaneDashboard:
    def __init__(self, title: str, uid: str, description: str, tag: str, *, crosshair: bool = False):
        self._dashboard = (
            Dashboard(f"Agentplane • {title}")
            .uid(uid)
            .description(description)
            .tags(["agentplane", "staging", tag])
            .refresh("30s")
            .time("now-1h", "now")
            .version(1)
        )
        if crosshair:
            self._dashboard.tooltip(dashboard.DashboardCursorSync.CROSSHAIR)

    def summary(
        self,
        number: int,
        title: str,
        expr: str,
        description: str,
        *,
        unit: str = "short",
        decimals: int | None = None,
        warn: bool = False,
    ) -> None:
        panel = (
            stat.Panel()
            .id(number)
            .title(title)
            .description(description)
            .datasource(mimir())
            .grid_pos(dashboard.GridPos(h=4, w=6, x=(number - 1) * 6, y=0))
            .unit(unit)
            .reduce_options(ReduceDataOptions().calcs(["lastNotNull"]).fields("").values(False))
            .with_target(mimir_query(expr, "").instant())
        )
        if decimals is not None:
            panel.decimals(decimals)
        if warn:
            panel.color_mode(common.BigValueColorMode.VALUE).color_scheme(
                FieldColor().mode(dashboard.FieldColorModeId.THRESHOLDS)
            ).thresholds(
                ThresholdsConfig().steps(
                    [dashboard.Threshold(color="green"), dashboard.Threshold(color="orange", value=1)]
                )
            )
        else:
            panel.color_mode(common.BigValueColorMode.NONE)
        self._dashboard.with_panel(panel)

    def chart(
        self,
        number: int,
        title: str,
        unit: str,
        description: str,
        *queries: tuple[str, str],
        min_value: float | None = 0,
        stacked: bool = False,
        color_by_name: bool = False,
        ranked: bool = False,
        slot: int | None = None,
    ) -> None:
        # Keep existing panel links stable when a chart moves.
        position = number if slot is None else slot
        legend_options = VizLegendOptions().display_mode(common.LegendDisplayMode.LIST).show_legend(True)
        width = 12
        if ranked:
            # Many series: rank them in a table beside the chart. Grafana caps a right-hand legend
            # at 60% of the panel, which in a half-width panel cuts off the value columns.
            if position % 2:
                raise ValueError(f"A ranked chart fills its row, so it needs an even slot: {title=} {position=}")
            width = 24
            legend_options.display_mode(common.LegendDisplayMode.TABLE).placement(common.LegendPlacement.RIGHT).calcs(
                ["mean", "max"]
            ).sort_by("Mean").sort_desc(True)
        panel = (
            line_panel()
            .id(number + 5)
            .title(title)
            .description(description)
            .grid_pos(dashboard.GridPos(h=8, w=width, x=12 * (position % 2), y=4 + 8 * (position // 2)))
            .unit(unit)
            .legend(legend_options)
        )
        if stacked:
            panel.stacking(StackingConfig().mode(common.StackingMode.NORMAL).group("A")).fill_opacity(50)
        if color_by_name:
            panel.color_scheme(FieldColor().mode(dashboard.FieldColorModeId.PALETTE_CLASSIC_BY_NAME))
        if min_value is not None:
            panel.min(min_value)
        for ref, (expr, legend) in zip("ABCDEFGHIJKLMNOPQRSTUVWXYZ", queries, strict=False):
            panel.with_target(mimir_query(expr, legend, ref))
        self._dashboard.with_panel(panel)

    def build(self) -> dashboard.Dashboard:
        built = self._dashboard.build()
        built.schema_version = 39
        built.links = [
            HeaderLink(title=title, icon="dashboard", url=f"/d/{uid}", keep_time=True)
            for uid, title in _PAGES.items()
            if uid != built.uid
        ]
        return built
