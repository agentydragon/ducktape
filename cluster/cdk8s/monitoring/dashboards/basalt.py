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


def _chart(panel_id: int, title: str, unit: str, description: str, x: int, y: int) -> timeseries.Panel:
    return (
        line_panel()
        .id(panel_id)
        .title(title)
        .description(description)
        .grid_pos(dashboard.GridPos(h=8, w=12, x=x, y=y))
        .unit(unit)
        .min(0)
        .legend(VizLegendOptions().display_mode(common.LegendDisplayMode.LIST).show_legend(True))
    )


def build_dashboard() -> dashboard.Dashboard:
    bucket = "basalt_time_to_first_token_seconds_bucket"
    first = f"sum by (le) (rate({bucket}{_TARGET}[5m]))"
    queue_bucket = "basalt_request_queue_time_seconds_bucket"
    queued = f"sum by (le) (rate({queue_bucket}{_TARGET}[5m]))"
    # Basalt exports le="60". Mimir normalizes the label to "60.0".
    slow = (
        f'sum by (model_name) (increase({bucket}{{{_LABELS},le="+Inf"}}[5m]))'
        f' - sum by (model_name) (increase({bucket}{{{_LABELS},le=~"60([.]0)?"}}[5m]))'
    )
    hits = _rate("prefix_cache_hit_tokens")
    inputs = _rate("prefix_cache_query_tokens")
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
                "Decode speed",
                f"sum(basalt_decode_tokens_per_second{_TARGET})",
                "suffix: tok/s",
                "Instant live generation rate at the last scrape, summed across loaded models. Zero whenever nothing is "
                "decoding, including while reading a prompt or loading. Pair with Prefill speed: one of the two being "
                "non-zero is the working signal.",
            )
        )
        .with_panel(
            _stat(
                3,
                "Prefill speed",
                f"sum(basalt_prefill_tokens_per_second{_TARGET})",
                "suffix: tok/s",
                "Instant prompt-read rate at the last scrape, summed across loaded models. Zero whenever no prompt is "
                "being read. A high prefill rate with zero decode is a cold long prompt, not a stall.",
            )
        )
        .with_panel(
            _stat(
                4,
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
                5,
                "Slot occupancy",
                "short",
                "Requests in an engine slot against capacity, per loaded model. A pool model's capacity sums its "
                "replicas. Running excludes requests waiting for a free slot or KV room, so it can sit below capacity "
                "while the queue is full; waiting is shown with queue time below.",
                0,
                4,
            )
            .with_target(mimir_query(_loaded("basalt_requests_running"), "{{model_name}} · running"))
            .with_target(mimir_query(_loaded("basalt_request_slots"), "{{model_name}} · slots", "B"))
        )
        .with_panel(
            _chart(
                6,
                "KV cache",
                "suffix: tok",
                "Tokens of context held in the KV cache against the elastic ceiling, per model. Only reported while a "
                "model is loaded. Near the ceiling, new prompts are refused or preempted.",
                12,
                4,
            )
            .with_target(
                mimir_query(f"max by (model_name) (basalt_kv_cache_used_tokens{_TARGET})", "{{model_name}} · used")
            )
            .with_target(
                mimir_query(
                    f"max by (model_name) (basalt_kv_cache_capacity_tokens{_TARGET})", "{{model_name}} · capacity", "B"
                )
            )
        )
        .with_panel(
            _chart(
                7,
                "Time to first token",
                "s",
                "Five-minute estimates from Basalt arrival to first model token, including queue time. Quantiles stop at "
                "60 seconds. Compare with Queue time: the gap is prompt-read time.",
                0,
                12,
            )
            .with_target(mimir_query(f"histogram_quantile(0.5, {first})", "Median"))
            .with_target(mimir_query(f"histogram_quantile(0.95, {first})", "p95", "B"))
        )
        .with_panel(
            _chart(
                8,
                "Queue time",
                "s",
                "Five-minute estimates of time from Basalt arrival to the start of the prompt read, excluding prefill "
                "and decode. A request still waiting is not counted until its read starts.",
                12,
                12,
            )
            .with_target(mimir_query(f"histogram_quantile(0.5, {queued})", "Median"))
            .with_target(mimir_query(f"histogram_quantile(0.95, {queued})", "p95", "B"))
        )
        .with_panel(
            _chart(
                9,
                "Tokens per wall second",
                "suffix: tok/s",
                "Five-minute rates include idle time. New input excludes cache hits.",
                0,
                20,
            )
            .with_target(mimir_query(_rate("generation_tokens"), "Generated"))
            .with_target(mimir_query(f"{inputs} - {hits}", "New input", "B"))
        )
        .with_panel(
            _chart(
                10,
                "Prefix reuse (aggregate)",
                "percentunit",
                "Share of input tokens reused over five minutes. Basalt exports only this aggregate, with no tier "
                "split. With the parked tiers off, hits come from live slots, checkpoints, and idle slots only.",
                12,
                20,
            )
            .max(1)
            .with_target(mimir_query(f"{hits} / {inputs}", "Prefix reuse"))
        )
        .with_panel(
            _chart(
                11,
                "Draft acceptance",
                "percentunit",
                "Share of proposed speculative draft tokens accepted over five minutes. Gaps mean no draft proposals.",
                0,
                28,
            )
            .max(1)
            .with_target(mimir_query(f"{_rate('draft_tokens_accepted')} / {_rate('draft_tokens')}", "Draft acceptance"))
        )
        .with_panel(
            _chart(
                12,
                "First-token waits over 60 seconds",
                "short",
                "Estimated requests per model in the trailing five minutes. Counts observations above the last "
                "finite bucket, including queue time. A request still waiting for its first token is not counted.",
                12,
                28,
            ).with_target(mimir_query(slow, "{{model_name}}"))
        )
        .with_panel(
            _chart(
                13, "GPU utilization", "percentunit", "Whole-device utilization includes the desktop on GPU 0.", 0, 36
            )
            .max(1)
            .with_target(mimir_query(f"max by (gpu) (basalt_gpu_utilization_ratio{_TARGET})", "GPU {{gpu}}"))
        )
        .with_panel(
            _chart(14, "Free VRAM", "bytes", "Device memory remaining after all GPU allocations.", 12, 36).with_target(
                mimir_query(
                    f"max by (gpu) (basalt_gpu_memory_total_bytes{_TARGET} - basalt_gpu_memory_used_bytes{_TARGET})",
                    "GPU {{gpu}}",
                )
            )
        )
        .with_panel(
            _chart(
                15,
                "Basalt container memory",
                "bytes",
                "Working set excludes inactive file cache. The container limit applies to total charged memory.",
                0,
                44,
            )
            .with_target(mimir_query(f"max(container_memory_working_set_bytes{{{_CONTAINER}}})", "Working set"))
            .with_target(
                mimir_query(f'max(kube_pod_container_resource_limits{{{_CONTAINER},resource="memory"}})', "Limit", "B")
            )
        )
        .with_panel(
            _chart(
                16, "GPU power", "watt", "Board power on each card, including other applications.", 12, 44
            ).with_target(mimir_query(f"max by (gpu) (basalt_gpu_power_watts{_TARGET})", "GPU {{gpu}}"))
        )
        .with_panel(
            _chart(
                17,
                "Experts in VRAM",
                "percentunit",
                "Dense models such as Muse have no routed experts. Expert cache slots on both cards over the model's routed experts. Below 100% the KV cache has "
                "taken slots, and the experts without one run on the CPU, which slows decode. MoE only: dense models "
                "export no basalt_experts, so this panel is empty for them by construction.",
                0,
                52,
            )
            .max(1)
            .with_target(
                mimir_query(f"sum(basalt_gpu_expert_slots{_TARGET}) / max(basalt_experts{_TARGET})", "Experts in VRAM")
            )
        )
        .build()
    )
    result.schema_version = 39
    return result
