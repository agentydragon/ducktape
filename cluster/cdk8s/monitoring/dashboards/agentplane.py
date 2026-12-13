"""Agentplane staging sampler latency and service health."""

from grafana_foundation_sdk.builders import stat
from grafana_foundation_sdk.builders.common import ReduceDataOptions, VizLegendOptions
from grafana_foundation_sdk.builders.dashboard import Dashboard
from grafana_foundation_sdk.models import common, dashboard

from cluster.cdk8s.monitoring.dashboards.foundation import line_panel, mimir, mimir_query

_JOB = 'job="agentplane/central-sampler"'
_NS = 'namespace="agentplane-staging"'
_SERVICES = "central-sampler|actions|history-service|llm-ingress|app"
_CONTAINERS = f'{_NS},container=~"{_SERVICES}"'
_PENDING = f"sampler_pending_provider_events{{{_JOB}}}"
_AGE = f"sampler_oldest_unpersisted_event_age_seconds{{{_JOB}}}"
_AVAILABLE = f'kube_deployment_status_replicas_available{{{_NS},deployment="central-sampler"}}'


def _quantile(metric: str, q: float = 0.95, *, group: str = "", filters: str = "") -> str:
    labels = f"le, {group}" if group else "le"
    buckets = f"sampler_{metric}_seconds_bucket{{{_JOB}{filters}}}"
    return f"histogram_quantile({q}, sum by ({labels}) (rate({buckets}[5m])))"


def build_dashboard() -> dashboard.Dashboard:
    result = (
        Dashboard("Agentplane • Sampler and services")
        .uid("agentplane")
        .description(
            "Agentplane staging. Follow provider events from the network read through persistence and tool dispatch."
        )
        .tags(["agentplane", "staging", "inference"])
        .refresh("30s")
        .time("now-1h", "now")
        .version(1)
    )
    for index, (title, expr, unit, description) in enumerate(
        [
            ("Available sampler replicas", f"max({_AVAILABLE})", "short", "Kubernetes deployment availability."),
            (
                "Sampler exporters",
                f"count(group by (instance) (target_info{{{_JOB}}})) or vector(0)",
                "short",
                "Distinct sampler instances reporting telemetry, including idle replicas. Old instances can linger after rollouts.",
            ),
            (
                "Events awaiting commit",
                f"sum({_PENDING})",
                "short",
                "Complete SSE frames in memory across all reporting replicas.",
            ),
            (
                "Oldest uncommitted event",
                f"max({_AGE})",
                "s",
                "Age since the read containing the frame delimiter. Excludes unread bytes and partial frames.",
            ),
        ]
    ):
        result.with_panel(
            stat.Panel()
            .color_mode(common.BigValueColorMode.NONE)
            .id(index + 1)
            .title(title)
            .description(description)
            .datasource(mimir())
            .grid_pos(dashboard.GridPos(h=4, w=6, x=index * 6, y=0))
            .unit(unit)
            .reduce_options(ReduceDataOptions().calcs(["lastNotNull"]).fields("").values(False))
            .with_target(mimir_query(expr, "").instant())
        )

    def chart(number: int, title: str, unit: str, description: str, *queries: tuple[str, str]) -> None:
        panel = (
            line_panel()
            .id(number + 5)
            .title(title)
            .description(description)
            .grid_pos(dashboard.GridPos(h=8, w=12, x=12 * (number % 2), y=4 + 8 * (number // 2)))
            .unit(unit)
            .min(0)
            .legend(VizLegendOptions().display_mode(common.LegendDisplayMode.LIST).show_legend(True))
        )
        for ref, (expr, legend) in zip("ABCDEFGHIJKLMNOPQRSTUVWXYZ", queries, strict=False):
            panel.with_target(mimir_query(expr, legend, ref))
        result.with_panel(panel)

    chart(
        0,
        "Generation and completion lag · p95",
        "s",
        "Responses only. Provider generation versus time from provider completion to local parsing. Clock skew and transport buffering affect lag. Five-minute windows.",
        (_quantile("provider_generation"), "Provider generation"),
        (_quantile("provider_completion_lag"), "Completion lag"),
    )
    chart(
        1,
        "Wire to durable projection",
        "s",
        "Final byte read to committed observation. Includes processing earlier events from the same read. Five-minute windows.",
        (_quantile("wire_to_projection", 0.5), "Median"),
        (_quantile("wire_to_projection"), "p95"),
    )
    chart(
        2,
        "Stream throughput",
        "suffix: events/s",
        "Five-minute rates. A failed stream can leave fewer committed than received events.",
        (f"sum by (stage) (rate(sampler_provider_events_total{{{_JOB}}}[5m]))", "{{stage}}"),
    )
    chart(
        3,
        "Buffered events",
        "short",
        "Complete events still awaiting persistence. Short bursts between exports can be missed.",
        (f"sum({_PENDING})", "Pending"),
    )
    chart(
        4,
        "Age of buffered events",
        "s",
        "Maximum age across reporting instances. A growing age indicates the reader has complete frames it has yet to commit.",
        (f"max({_AGE})", "Age"),
    )

    chart(
        5,
        "Evidence per transaction",
        "suffix: payloads",
        "Mean payloads per successful transaction over five minutes. Raw reads and HTTP headers each count as one.",
        (
            f"sum(rate(sampler_evidence_batch_size_sum{{{_JOB}}}[5m])) / sum(rate(sampler_evidence_batch_size_count{{{_JOB}}}[5m]))",
            "Mean batch size",
        ),
    )
    chart(
        6,
        "Evidence transaction time",
        "s",
        "Successful evidence writes including transaction setup and commit. Five-minute windows.",
        *[
            (_quantile("evidence_transaction", q, filters=',outcome="ok"'), name)
            for q, name in [(0.5, "Median"), (0.95, "p95")]
        ],
    )
    chart(
        7,
        "Persistence phases · p95",
        "s",
        "Five-minute percentiles. Journal sealing overlaps append and covers all journal writes. Do not add phase percentiles.",
        (_quantile("evidence_phase", group="phase"), "{{phase}}"),
    )
    chart(
        8,
        "Journal result to dispatch · p95",
        "s",
        "Gap between journal marks in the same turn. Includes the result commit only for separate transactions. "
        "Excludes the dispatch commit, including any shared commit, and request preparation after it. "
        "See the result-to-request panels for time to the actual send attempt.",
        (_quantile("sampling_result_to_cell_dispatch"), "Model result → tool dispatch"),
        (_quantile("cell_result_to_sampling_dispatch"), "Tool result → model dispatch"),
    )
    chart(
        9,
        "Sampler PostgreSQL sessions",
        "short",
        "Connections by state across staging database instances.",
        (f'sum by (state) (cnpg_backends_total{{{_NS},datname="central_sampler"}})', "{{state}}"),
    )
    chart(
        10,
        "Available replicas",
        "short",
        "Ready-to-serve replicas of core staging deployments.",
        (
            f'max by (deployment) (kube_deployment_status_replicas_available{{{_NS},deployment=~"{_SERVICES}"}})',
            "{{deployment}}",
        ),
    )
    chart(
        11,
        "Container restarts · 15 min",
        "short",
        "Rolling 15-minute increase across core service containers. Planned pod replacements do not count as restarts.",
        (
            f"sum by (container) (increase(kube_pod_container_status_restarts_total{{{_CONTAINERS}}}[15m]))",
            "{{container}}",
        ),
    )
    chart(
        12,
        "CPU usage",
        "suffix: cores",
        "Five-minute CPU usage summed across replicas.",
        (
            f'sum by (container) (rate(container_cpu_usage_seconds_total{{{_CONTAINERS},cpu="total"}}[5m]))',
            "{{container}}",
        ),
    )
    chart(
        13,
        "Memory working set",
        "bytes",
        "Container working set summed across replicas.",
        (f"sum by (container) (container_memory_working_set_bytes{{{_CONTAINERS}}})", "{{container}}"),
    )
    for offset, (direction, label) in enumerate([("model_to_cell", "Model → tool"), ("cell_to_model", "Tool → model")]):
        selector = f'{_JOB},direction="{direction}"'
        count = f'sum(rate(sampler_handoff_phase_seconds_count{{{selector},phase="result_transaction_finish"}}[5m]))'
        chart(
            14 + offset,
            f"{label} · mean time per handoff",
            "s",
            "Five-minute averages for handoffs across non-overlapping transactions. Panel 13 also includes gaps that cannot be split. "
            "The four phases add up to the mean gap. Outside transactions includes application work and waiting.",
            (
                f"sum by (phase) (rate(sampler_handoff_phase_seconds_sum{{{selector}}}[5m])) / scalar({count})",
                "{{phase}}",
            ),
        )
        chart(
            16 + offset,
            f"{label} · intervening transactions",
            "s",
            "Mean seconds per measured handoff spent in each operation group over five minutes. "
            "These groups break down the intervening_transactions phase above.",
            (
                f"sum by (operation_group) (rate(sampler_handoff_intervening_transaction_seconds_sum{{{selector}}}[5m]))"
                f" / scalar({count})",
                "{{operation_group}}",
            ),
        )
        boundary = (
            "From a usable model reply to the host frame write attempt for the first tool."
            if direction == "model_to_cell"
            else "From the last tool result to the first model HTTP transport attempt."
        )
        chart(
            18 + offset,
            f"{label} · result to request",
            "s",
            f"{boundary} Includes local preparation and commit time. Excludes remote execution. "
            "Five-minute percentiles split by whether the result and dispatch intent shared a commit. "
            "Only paired requests contribute. Check coverage below.",
            *[
                (_quantile("handoff_to_request", q, group="commit_path", filters=f',direction="{direction}"'), legend)
                for q, legend in [(0.5, "{{commit_path}} p50"), (0.95, "{{commit_path}} p95")]
            ],
        )
        chart(
            20 + offset,
            f"{label} · pairing coverage · 5 min",
            "short",
            "Estimated counts over the last five minutes. Paired outcomes contribute to request latency. "
            "Missing starts or sends, interruptions and superseded handoffs do not. "
            "A process crash can lose an unfinished pair.",
            (f"sum by (outcome) (increase(sampler_handoff_pairs_total{{{selector}}}[5m]))", "{{outcome}}"),
        )
    chart(
        22,
        "JavaScript SEND · journal transaction",
        "s",
        "Five-minute percentiles by operation and outcome. Covers the store transaction through commit. "
        "Excludes frame conversion, the host write and remote execution.",
        *[
            (_quantile("javascript_send_journal", q, group="operation, outcome"), "{{operation}} {{outcome}} " + label)
            for q, label in [(0.5, "p50"), (0.95, "p95")]
        ],
    )
    for offset, operation in enumerate(("execute", "wait", "other")):
        selector = f'{_JOB},operation="{operation}"'
        chart(
            23 + offset,
            f"JavaScript SEND · {operation} · mean time per phase",
            "s",
            "Five-minute averages for successful transactions only. The phases add up to the mean transaction time. "
            "Lock queries include reading rows. Encode includes compression. Flush includes sealing, cursor and wakeup. "
            "Commit includes transaction teardown.",
            (
                f"sum by (phase) (rate(sampler_javascript_send_phase_seconds_sum{{{selector}}}[5m]))"
                f" / sum by (phase) (rate(sampler_javascript_send_phase_seconds_count{{{selector}}}[5m]))",
                "{{phase}}",
            ),
        )
    chart(
        26,
        "Turn checkpoint lookups · 5 min",
        "short",
        "Estimated lookups by checkpoint source and outcome. Empty means no checkpoint was available. "
        "Reload counts attempts to read from PostgreSQL, including failures. A turn can have several lookups.",
        (
            f"sum by (source, outcome) (increase(sampler_turn_checkpoint_lookups_total{{{_JOB}}}[5m]))",
            "{{source}} · {{outcome}}",
        ),
    )
    completions = f"sum(increase(sampler_terminal_wire_reads_count{{{_JOB}}}[5m]))"
    chart(
        27,
        "Committed Responses completions · 5 min",
        "short",
        "Estimated number of successfully persisted completion events behind the read share and latency below. "
        "Failed writes are excluded.",
        (completions, "Completions"),
    )
    chart(
        28,
        "Completions in one read",
        "percentunit",
        "Share of committed Responses completion events received in one HTTP body read over five minutes. "
        "One read can contain several events. Gaps mean no completions were observed.",
        (f'sum(increase(sampler_terminal_wire_reads_bucket{{{_JOB},le="1"}}[5m])) / {completions}', "Single read"),
    )
    chart(
        29,
        "Completion · first read to commit",
        "s",
        "From the first read containing part of a Responses completion to the parsed event commit. "
        "Includes raw writes, waits for more fragments, and parsing. Measured on the sampler clock over five minutes.",
        (_quantile("terminal_first_read_to_commit", 0.5), "Median"),
        (_quantile("terminal_first_read_to_commit"), "p95"),
    )
    built = result.build()
    built.schema_version = 39
    return built
