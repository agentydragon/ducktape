"""Wyrm2 Basalt performance and memory headroom."""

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


def _stat(panel_id: int, title: str, expr: str, unit: str, description: str, *, legend: str = "") -> stat.Panel:
    return (
        stat.Panel()
        .id(panel_id)
        .title(title)
        .description(description)
        .datasource(mimir())
        .grid_pos(dashboard.GridPos(h=4, w=5, x=(panel_id - 1) * 5, y=0))
        .unit(unit)
        .color_mode(common.BigValueColorMode.NONE)
        .graph_mode(common.BigValueGraphMode.NONE)
        .reduce_options(ReduceDataOptions().calcs(["lastNotNull"]).fields("").values(False))
        .with_target(mimir_query(expr, legend).instant())
    )


def _chart(panel_id: int, title: str, unit: str, description: str) -> timeseries.Panel:
    # Keep existing panel IDs (and links) stable when pairing the two latency charts.
    row, col = divmod((5, 13, 4, 6, 7, 8, 9, 10, 11, 12, 15).index(panel_id), 2)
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


def build_dashboard() -> dashboard.Dashboard:
    bucket = "basalt_time_to_first_token_seconds_bucket"
    first = f"sum by (le) (rate({bucket}{_TARGET}[5m]))"
    # Basalt exports le="60". Mimir normalizes the label to "60.0".
    slow = (
        f'sum by (model_name) (increase({bucket}{{{_LABELS},le="+Inf"}}[5m]))'
        f' - sum by (model_name) (increase({bucket}{{{_LABELS},le=~"60([.]0)?"}}[5m]))'
    )
    hits = _rate("prefix_cache_hit_tokens")
    inputs = _rate("prefix_cache_query_tokens")
    waiting = f"basalt_requests_waiting{_TARGET}"
    # Unloaded models still export slot gauges (request_slots falls back to 1), so keep only models with an active state.
    loaded = f'max by (model_name) (basalt_model_state{{{_LABELS},state!="unloaded"}} == 1)'

    def _loaded(metric: str) -> str:
        return f"{metric}{_TARGET} * on (model_name) group_left() ({loaded})"

    result = (
        Dashboard("Basalt inference")
        .uid("basalt-inference")
        .description(
            "On-demand inference on Wyrm2. Request metrics cover the Basalt pool. Hardware metrics include other GPU users."
        )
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
                "Combined live generation rate at the last scrape. Zero whenever nothing is decoding: idle, reading a prompt, "
                "or loading a model. Every configured model reports this gauge, including unloaded ones, so check Model "
                "state and Metrics scrape before reading zero as a fault.",
            )
        )
        .with_panel(_stat(3, "Requests waiting", f"sum({waiting})", "short", "Engine queues plus the router queue."))
        .with_panel(
            _stat(
                14,
                "Model state",
                f'max by (model_name, state) (basalt_model_state{{{_LABELS},state!="unloaded"}} == 1)',
                "short",
                "Latest reported state of each model in memory or loading. Unloaded routes are excluded.",
                legend="{{model_name}} · {{state}}",
            )
            .grid_pos(dashboard.GridPos(h=4, w=9, x=15, y=0))
            .text_mode(common.BigValueTextMode.NAME)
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
                "Five-minute estimates from Basalt arrival to first model token, including queue time. Quantiles stop at 60 seconds. See the adjacent chart for longer waits.",
            )
            .with_target(mimir_query(f"histogram_quantile(0.5, {first})", "Median"))
            .with_target(mimir_query(f"histogram_quantile(0.95, {first})", "p95", "B"))
        )
        .with_panel(
            _chart(
                13,
                "First-token waits over 60 seconds",
                "short",
                "Estimated requests per model in the trailing five minutes. Counts observations above the last "
                "finite bucket, including queue time. A request still waiting for its first token is not counted.",
            ).with_target(mimir_query(slow, "{{model_name}}"))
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
                "Experts in VRAM",
                "percentunit",
                "Dense models such as Muse have no routed experts. Expert cache slots on both cards over the model's routed experts. Below 100% the KV cache has "
                "taken slots, and the experts without one run on the CPU, which slows decode.",
            )
            .max(1)
            .with_target(
                mimir_query(f"sum(basalt_gpu_expert_slots{_TARGET}) / max(basalt_experts{_TARGET})", "Experts in VRAM")
            )
        )
        .with_panel(
            _chart(
                15,
                "Generation slots",
                "short",
                "Running and waiting requests against each loaded model's slot capacity. A pool model's capacity sums "
                "its replicas. Waiting counts engine queues plus the router queue.",
            )
            .with_target(mimir_query(_loaded("basalt_requests_running"), "{{model_name}} · running"))
            .with_target(mimir_query(_loaded("basalt_requests_waiting"), "{{model_name}} · waiting", "B"))
            .with_target(mimir_query(_loaded("basalt_request_slots"), "{{model_name}} · slots", "C"))
        )
        .build()
    )
    result.schema_version = 39
    return result
