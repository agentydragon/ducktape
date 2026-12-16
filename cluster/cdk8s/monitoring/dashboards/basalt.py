"""Wyrm2 Basalt pool performance and memory headroom."""

from grafana_foundation_sdk.builders import stat, timeseries
from grafana_foundation_sdk.builders.common import ReduceDataOptions, VizLegendOptions
from grafana_foundation_sdk.builders.dashboard import Dashboard, ThresholdsConfig
from grafana_foundation_sdk.models import common, dashboard

from cluster.cdk8s.monitoring.dashboards.foundation import line_panel, mimir, mimir_query

_LABELS = 'namespace="ollama",job="ollama/basalt"'
_TARGET = f"{{{_LABELS}}}"
_CONTAINER = 'namespace="ollama",container="basalt"'


def _rate(metric: str) -> str:
    return f"sum(rate(basalt_{metric}_total{_TARGET}[5m]))"


def _stat(panel_id: int, title: str, expr: str, unit: str, description: str) -> stat.Panel:
    return (
        stat.Panel()
        .id(panel_id)
        .title(title)
        .description(description)
        .datasource(mimir())
        .grid_pos(dashboard.GridPos(h=4, w=8, x=(panel_id - 1) * 8, y=0))
        .unit(unit)
        .color_mode(common.BigValueColorMode.NONE)
        .graph_mode(common.BigValueGraphMode.NONE)
        .reduce_options(ReduceDataOptions().calcs(["lastNotNull"]).fields("").values(False))
        .with_target(mimir_query(expr, "").instant())
    )


def _chart(panel_id: int, title: str, unit: str, description: str) -> timeseries.Panel:
    row, col = divmod(panel_id - 4, 2)
    return (
        line_panel()
        .id(panel_id)
        .title(title)
        .description(description)
        .grid_pos(dashboard.GridPos(h=8, w=12, x=col * 12, y=4 + row * 8))
        .unit(unit)
        .min(0)
        .legend(VizLegendOptions().display_mode(common.LegendDisplayMode.LIST).show_legend(True))
    )


def _lookup_share(tier: str) -> str:
    lookups = "basalt_expert_lookups_total"
    return f'sum(rate({lookups}{{{_LABELS},tier="{tier}"}}[5m])) / sum(rate({lookups}{_TARGET}[5m]))'


def build_dashboard() -> dashboard.Dashboard:
    # Basalt v0.7.3 shares request counters and histograms across engines. The live running count
    # and prefill speed come from one replica, so neither measures the pool.
    first = f"sum by (le) (rate(basalt_time_to_first_token_seconds_bucket{_TARGET}[5m]))"
    hits = _rate("prefix_cache_hit_tokens")
    inputs = _rate("prefix_cache_query_tokens")
    waiting = f"basalt_requests_waiting{_TARGET}"
    result = (
        Dashboard("Basalt inference")
        .uid("basalt-inference")
        .description("Qwen4 on Wyrm2. Request metrics cover the Basalt pool. Hardware metrics include other GPU users.")
        .tags(["inference", "basalt", "gpu"])
        .refresh("30s")
        .time("now-1h", "now")
        .version(1)
        .with_panel(
            _stat(1, "Metrics scrape", f"max(up{_TARGET}) or vector(0)", "short", "Zero if down or scaled to zero.")
            .color_mode(common.BigValueColorMode.VALUE)
            .thresholds(
                ThresholdsConfig().steps(
                    [dashboard.Threshold(color="red"), dashboard.Threshold(value=1, color="green")]
                )
            )
        )
        .with_panel(
            _stat(
                2,
                "Pool decode speed",
                f"sum(basalt_decode_tokens_per_second{_TARGET})",
                "suffix: tok/s",
                "Combined live generation rate at the last scrape. Short bursts can fall between scrapes.",
            )
        )
        .with_panel(
            _stat(3, "Requests waiting", f"sum({waiting})", "short", "Both engine queues plus the router queue.")
        )
        .with_panel(
            _chart(
                4,
                "Tokens per wall second",
                "suffix: tok/s",
                "Five-minute rates include idle time. New input excludes cache hits.",
            )
            .with_target(mimir_query(_rate("generation_tokens"), "Generated"))
            .with_target(mimir_query(f"{inputs} - {hits}", "New input", "B"))
        )
        .with_panel(
            _chart(
                5,
                "Time to first token",
                "s",
                "Five-minute estimates from Basalt arrival to first model token, including queue time. The highest finite bucket is 60 seconds.",
            )
            .with_target(mimir_query(f"histogram_quantile(0.5, {first})", "Median"))
            .with_target(mimir_query(f"histogram_quantile(0.95, {first})", "p95", "B"))
        )
        .with_panel(
            _chart(
                6,
                "Prefix reuse and draft acceptance",
                "percentunit",
                "Share of input tokens reused and proposed draft tokens accepted over five minutes. Gaps mean no observations.",
            )
            .max(1)
            .with_target(mimir_query(f"{hits} / {inputs}", "Prefix reuse"))
            .with_target(
                mimir_query(f"{_rate('draft_tokens_accepted')} / {_rate('draft_tokens')}", "Draft acceptance", "B")
            )
        )
        .with_panel(
            _chart(
                7,
                "Peak waiting requests",
                "short",
                "Largest queue seen at a scrape in the last five minutes. Brief waits can go unobserved.",
            ).with_target(mimir_query(f"max(max_over_time({waiting}[5m]))", "Waiting"))
        )
        .with_panel(
            _chart(8, "GPU utilization", "percentunit", "Whole-device utilization includes the desktop on GPU 0.")
            .max(1)
            .with_target(mimir_query(f"max by (gpu) (basalt_gpu_utilization_ratio{_TARGET})", "GPU {{gpu}}"))
        )
        .with_panel(
            _chart(9, "Free VRAM", "bytes", "Device memory remaining after all GPU allocations.").with_target(
                mimir_query(
                    f"max by (gpu) (basalt_gpu_memory_total_bytes{_TARGET} - basalt_gpu_memory_used_bytes{_TARGET})",
                    "GPU {{gpu}}",
                )
            )
        )
        .with_panel(
            _chart(
                10,
                "Basalt container memory",
                "bytes",
                "Working set excludes inactive file cache. The container limit applies to total charged memory.",
            )
            .with_target(mimir_query(f"max(container_memory_working_set_bytes{{{_CONTAINER}}})", "Working set"))
            .with_target(
                mimir_query(f'max(kube_pod_container_resource_limits{{{_CONTAINER},resource="memory"}})', "Limit", "B")
            )
        )
        .with_panel(
            _chart(11, "GPU power", "watt", "Board power on each card, including other applications.").with_target(
                mimir_query(f"max by (gpu) (basalt_gpu_power_watts{_TARGET})", "GPU {{gpu}}")
            )
        )
        .with_panel(
            _chart(
                12,
                "Expert cache hit rate",
                "percentunit",
                "Share of routed expert lookups over five minutes, summed over both engines. "
                "Misses run on the CPU from RAM or SSD and slow decode. Gaps mean no decoding.",
            )
            .max(1)
            .with_target(mimir_query(_lookup_share("vram"), "VRAM hits"))
            .with_target(mimir_query(_lookup_share("ssd"), "From SSD", "B"))
        )
        .build()
    )
    result.schema_version = 39
    return result
