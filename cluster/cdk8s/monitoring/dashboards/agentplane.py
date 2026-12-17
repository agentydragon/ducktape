"""Agentplane staging sampler latency and service health."""

from grafana_foundation_sdk.models import dashboard

from cluster.cdk8s.monitoring.dashboards.agentplane_panels import AgentplaneDashboard

_DIRECTIONS = (("model_to_cell", "Model → tool"), ("cell_to_model", "Tool → model"))
_JOB = 'job="agentplane/central-sampler"'
_NS = 'namespace="agentplane-staging"'
_PENDING = f"sampler_pending_provider_events{{{_JOB}}}"
_AGE = f"sampler_oldest_unpersisted_event_age_seconds{{{_JOB}}}"
_AVAILABLE = f'kube_deployment_status_replicas_available{{{_NS},deployment="central-sampler"}}'


def _quantile(metric: str, q: float = 0.95, *, group: str = "", filters: str = "") -> str:
    labels = f"le, {group}" if group else "le"
    buckets = f"sampler_{metric}_seconds_bucket{{{_JOB}{filters}}}"
    return f"histogram_quantile({q}, sum by ({labels}) (rate({buckets}[5m])))"


def _replica(expr: str) -> str:
    # Keep the full instance ID for matching. Shorten only the legend.
    return f'label_replace({expr}, "replica", "$1", "instance", "(.{{1,8}}).*")'


def build_dashboard() -> dashboard.Dashboard:
    result = AgentplaneDashboard(
        "Sampler",
        "agentplane",
        "Agentplane staging. Follow provider events from the network read through persistence and tool dispatch.",
        "inference",
    )
    result.summary(1, "Available sampler replicas", f"max({_AVAILABLE})", "Kubernetes deployment availability.")
    result.summary(
        2,
        "Sampler exporters",
        f"count(group by (instance) (target_info{{{_JOB}}})) or vector(0)",
        "Distinct sampler instances reporting telemetry, including idle replicas. Old instances can linger after rollouts.",
    )
    result.summary(
        3, "Events awaiting commit", f"sum({_PENDING})", "Complete SSE frames in memory across all reporting replicas."
    )
    result.summary(
        4,
        "Oldest uncommitted event",
        f"max({_AGE})",
        "Age since the read containing the frame delimiter. Excludes unread bytes and partial frames.",
        unit="s",
    )

    result.chart(
        0,
        "Generation and completion lag · p95",
        "s",
        "Responses only. Provider generation versus time from provider completion to local parsing. Clock skew and transport buffering affect lag. Five-minute windows.",
        (_quantile("provider_generation"), "Provider generation"),
        (_quantile("provider_completion_lag"), "Completion lag"),
    )
    result.chart(
        1,
        "Wire to durable projection",
        "s",
        "Final byte read to committed observation. Includes processing earlier events from the same read. Five-minute windows.",
        (_quantile("wire_to_projection", 0.5), "Median"),
        (_quantile("wire_to_projection"), "p95"),
    )
    result.chart(
        2,
        "Stream throughput",
        "suffix: events/s",
        "Five-minute rates. A failed stream can leave fewer committed than received events.",
        (f"sum by (stage) (rate(sampler_provider_events_total{{{_JOB}}}[5m]))", "{{stage}}"),
    )
    result.chart(
        3,
        "Buffered events",
        "short",
        "Complete events still awaiting persistence. Short bursts between exports can be missed.",
        (f"sum({_PENDING})", "Pending"),
    )
    result.chart(
        4,
        "Age of buffered events",
        "s",
        "Maximum age across reporting instances. A growing age indicates the reader has complete frames it has yet to commit.",
        (f"max({_AGE})", "Age"),
    )

    result.chart(
        5,
        "Evidence per transaction",
        "suffix: payloads",
        "Mean payloads per successful transaction over five minutes. Raw reads and HTTP headers each count as one.",
        (
            f"sum(rate(sampler_evidence_batch_size_sum{{{_JOB}}}[5m])) / sum(rate(sampler_evidence_batch_size_count{{{_JOB}}}[5m]))",
            "Mean batch size",
        ),
    )
    result.chart(
        6,
        "Evidence transaction time",
        "s",
        "Successful evidence writes including transaction setup and commit. Five-minute windows.",
        *[
            (_quantile("evidence_transaction", q, filters=',outcome="ok"'), name)
            for q, name in [(0.5, "Median"), (0.95, "p95")]
        ],
    )
    result.chart(
        7,
        "Persistence phases · p95",
        "s",
        "Five-minute percentiles. Journal sealing overlaps append and covers all journal writes. Do not add phase percentiles.",
        (_quantile("evidence_phase", group="phase"), "{{phase}}"),
    )
    result.chart(
        8,
        "Journal result to dispatch · p95",
        "s",
        "Gap between journal marks in the same turn. Includes the result commit only for separate transactions. "
        "Excludes the dispatch commit, including any shared commit, and request preparation after it. "
        "See the result-to-request panels for time to the actual send attempt.",
        (_quantile("sampling_result_to_cell_dispatch"), "Model result → tool dispatch"),
        (_quantile("cell_result_to_sampling_dispatch"), "Tool result → model dispatch"),
    )
    result.chart(
        9,
        "Sampler PostgreSQL sessions",
        "short",
        "Connections by state across staging database instances.",
        (f'sum by (state) (cnpg_backends_total{{{_NS},datname="central_sampler"}})', "{{state}}"),
        stacked=True,
    )
    result.chart(
        50,
        "History export backlog · Sessions",
        "short",
        "Distinct Sessions with journal entries not yet covered by a completed History snapshot. Each Sampler replica "
        "reports the same database-wide gauge; max avoids counting it once per replica. HTTP body handoff cleanup is "
        "a separate queue and is not included.",
        (f"max(sampler_history_export_pending_sessions{{{_JOB}}})", "Pending Sessions"),
        slot=10,
    )
    result.chart(
        51,
        "History export backlog · entries",
        "short",
        "Journal entries not yet covered by a completed History snapshot. Each Sampler replica reports the same "
        "database-wide gauge; max avoids counting it once per replica. HTTP body handoff cleanup is a separate queue "
        "and is not included.",
        (f"max(sampler_history_export_pending_entries{{{_JOB}}})", "Pending entries"),
        slot=11,
    )
    for offset, (direction, label) in enumerate(_DIRECTIONS):
        selector = f'{_JOB},direction="{direction}"'
        count = f'sum(rate(sampler_handoff_phase_seconds_count{{{selector},phase="result_transaction_finish"}}[5m]))'
        result.chart(
            14 + offset,
            f"{label} · mean time per handoff",
            "s",
            "Five-minute averages for handoffs across non-overlapping transactions. Panel 13 also includes gaps that cannot be split. "
            "The four phases add up to the mean gap. Outside transactions includes application work and waiting.",
            (
                f"sum by (phase) (rate(sampler_handoff_phase_seconds_sum{{{selector}}}[5m])) / scalar({count})",
                "{{phase}}",
            ),
            stacked=True,
        )
        result.chart(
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
            stacked=True,
        )
        boundary = (
            "From a usable model reply to the host frame write attempt for the first tool."
            if direction == "model_to_cell"
            else "From the last tool result to the first model HTTP transport attempt."
        )
        result.chart(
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
        result.chart(
            20 + offset,
            f"{label} · pairing coverage · 5 min",
            "short",
            "Estimated counts over the last five minutes. Paired outcomes contribute to request latency. "
            "Missing starts or sends, interruptions and superseded handoffs do not. "
            "A process crash can lose an unfinished pair.",
            (f"sum by (outcome) (increase(sampler_handoff_pairs_total{{{selector}}}[5m]))", "{{outcome}}"),
        )
    result.chart(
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
        result.chart(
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
            stacked=True,
        )
    result.chart(
        26,
        "Turn checkpoint lookups · 5 min",
        "short",
        "Estimated lookups by checkpoint source and outcome. Empty means no checkpoint was available. "
        "Reload counts attempts to read from PostgreSQL, including failures. A turn can have several lookups.",
        (
            f"sum by (source, outcome) (increase(sampler_turn_checkpoint_lookups_total{{{_JOB}}}[5m]))",
            "{{source}} · {{outcome}}",
        ),
        stacked=True,
    )
    completions = f"sum(increase(sampler_terminal_wire_reads_count{{{_JOB}}}[5m]))"
    result.chart(
        27,
        "Committed Responses completions · 5 min",
        "short",
        "Estimated number of successfully persisted completion events behind the read share and latency below. "
        "Failed writes are excluded.",
        (completions, "Completions"),
    )
    result.chart(
        28,
        "Completions in one read",
        "percentunit",
        "Share of committed Responses completion events received in one HTTP body read over five minutes. "
        "One read can contain several events. Gaps mean no completions were observed.",
        (f'sum(increase(sampler_terminal_wire_reads_bucket{{{_JOB},le="1"}}[5m])) / {completions}', "Single read"),
    )
    result.chart(
        29,
        "Completion · first read to commit",
        "s",
        "From the first read containing part of a Responses completion to the parsed event commit. "
        "Includes raw writes, waits for more fragments, and parsing. Measured on the sampler clock over five minutes.",
        (_quantile("terminal_first_read_to_commit", 0.5), "Median"),
        (_quantile("terminal_first_read_to_commit"), "p95"),
    )
    for offset, (direction, label) in enumerate(_DIRECTIONS):
        selector = f'{_JOB},direction="{direction}"'
        phases = "sampler_shared_handoff_phase_seconds"
        shared = f'{selector},commit_path="shared"'
        sends = f"sum(increase(sampler_handoff_to_request_seconds_count{{{shared}}}[5m]))"
        result.chart(
            30 + offset,
            f"{label} · shared commit · mean time per phase",
            "s",
            "Five-minute means from result receipt to the first matching send. The four phases cover preparation "
            "before the result mark, time between journal marks, remaining writes through commit and preparation "
            "after commit. They add up to the shared mean when every send has a breakdown.",
            (f"sum(increase(sampler_handoff_to_request_seconds_sum{{{shared}}}[5m])) / {sends}", "Shared mean"),
            (
                f"sum by (phase) (rate({phases}_sum{{{selector}}}[5m]))"
                f" / sum by (phase) (rate({phases}_count{{{selector}}}[5m]))",
                "{{phase}}",
            ),
        )
        # The sampler publishes all four phases together or none. Count each measured send once.
        measured = f'sum(increase({phases}_count{{{selector},phase="ready_to_result"}}[5m]))'
        result.chart(
            32 + offset,
            f"{label} · shared commit coverage · 5 min",
            "short",
            "Estimated shared sends and the subset missing a phase breakdown. Older replicas and out-of-order "
            "timestamps can leave a send unmeasured. Scrape timing can cause small differences during rollout.",
            (sends, "Shared sends"),
            (f"clamp_min({sends} - ({measured} or vector(0)), 0)", "Without phases"),
        )
    phase = "sampler_database_transaction_phase_seconds"
    setup = (
        "Provider evidence transactions by sampler instance over five minutes. Begin includes waiting for a "
        "connection and starting the transaction. Name is the query that sets the PostgreSQL application name. "
        "An idle replica has no timing samples."
    )
    result.chart(
        34,
        "Evidence transaction setup · mean",
        "s",
        setup,
        (
            _replica(
                f"sum by (instance, phase) (rate({phase}_sum{{{_JOB}}}[5m]))"
                f" / sum by (instance, phase) (rate({phase}_count{{{_JOB}}}[5m]))"
            ),
            "{{replica}} · {{phase}}",
        ),
    )
    result.chart(
        35,
        "Evidence transaction setup · p95",
        "s",
        setup + " Phase percentiles cannot be added.",
        (_replica(_quantile("database_transaction_phase", group="instance, phase")), "{{replica}} · {{phase}}"),
    )
    in_use = f"sampler_database_connections_in_use{{{_JOB}}}"
    limit = f"sampler_database_connections_limit{{{_JOB}}}"
    result.chart(
        36,
        "Database pool connections",
        "short",
        "Open connections include idle connections. Each sampler instance shares its pool across all operations.",
        (_replica(f"sampler_database_connections_open{{{_JOB}}}"), "{{replica}} · open"),
        (_replica(in_use), "{{replica}} · in use"),
    )
    result.chart(
        37,
        "Database pool utilization",
        "percentunit",
        "Connections in use divided by the configured limit on each sampler. Sampling can miss short spikes.",
        (_replica(f"{in_use} / ({limit} > 0)"), "{{replica}}"),
    )
    result.chart(
        38,
        "Database pool waits · 5 min",
        "short",
        "Estimated number of requests that waited for a free connection across all operations on each sampler.",
        (_replica(f"increase(sampler_database_pool_waits_total{{{_JOB}}}[5m])"), "{{replica}}"),
    )
    result.chart(
        39,
        "Database pool wait time · 5 min",
        "s",
        "Total time spent waiting for a free connection on each sampler. Concurrent waits add up. "
        "Includes all operations and excludes time executing SQL.",
        (_replica(f"increase(sampler_database_pool_wait_seconds_total{{{_JOB}}}[5m])"), "{{replica}}"),
    )

    rows = "sampler_provider_render_cache_rows_total"
    renders = f"sampler_provider_render_cache_renders_total{{{_JOB}}}"
    total = f"sum(increase({rows}{{{_JOB}}}[5m]))"
    reused = f'sum(increase({rows}{{{_JOB},source="working_set"}}[5m]))'
    result.chart(
        40,
        "Provider content rows · 5 min",
        "short",
        "Estimated verified rows used by successful renders with a matching turn checkpoint. "
        "Each distinct row counts once per render, either reused from the previous working set or fetched from PostgreSQL.",
        (f"sum by (source) (increase({rows}{{{_JOB}}}[5m]))", "{{source}}"),
        stacked=True,
    )
    result.chart(
        41,
        "Provider content · fraction of rows reused",
        "percentunit",
        "Share of verified rows served by the previous working set over five minutes. A partial hit contributes "
        "only its reused rows. Gaps mean no rows were observed.",
        (f"({reused} or vector(0)) / ({total} > 0)", "Rows reused"),
    )
    result.chart(
        42,
        "Provider renders · cache reuse · 5 min",
        "short",
        "Estimated successful renders with a matching turn checkpoint. Cold means no previous working set. "
        "With a previous set, a hit reused at least one row and a miss reused none.",
        (f"sum by (reuse) (increase({renders}[5m]))", "{{reuse}}"),
        slot=12,
        stacked=True,
    )
    result.chart(
        43,
        "Provider renders · cache retention · 5 min",
        "short",
        "The same renders grouped by whether their working set was retained for the next request. "
        "A render can reuse rows and still exceed the 1 MiB or 1,024-row limit. Oversized sets are discarded in full.",
        (f"sum by (result) (increase({renders}[5m]))", "{{result}}"),
        slot=13,
        stacked=True,
    )
    result.chart(
        44,
        "Automatic native recovery",
        "short",
        "Cumulative committed recoveries after uncertain native execution. Follow-up counts the first successful turn "
        "after one or more recoveries. Repeats are recoveries before that turn. All replicas report the same totals.",
        (f"max(sampler_native_recoveries_total{{{_JOB}}})", "Recoveries"),
        (f"max(sampler_native_recovery_repeated_total{{{_JOB}}})", "Repeat recoveries"),
        (f"max(sampler_native_recovery_successful_turns_total{{{_JOB}}})", "First successful turn"),
    )
    result.chart(
        45,
        "Abandonments during native recovery",
        "short",
        "Cumulative records retired during automatic native recovery. One operation can have an intent and a handle. "
        "The remote outcome may still be unknown.",
        (f"max by (kind) (sampler_native_recovery_abandonments_total{{{_JOB}}})", "{{kind}}"),
    )
    result.chart(
        46,
        "Blocked and recovering Sessions",
        "short",
        "Blocked includes stopped Sessions. Waiting counts Sessions without a completed turn since automatic recovery, "
        "including idle Sessions. Unknown age is the subset already waiting when age tracking began.",
        (f"max(sampler_blocked_sessions{{{_JOB}}})", "Blocked"),
        (f"max(sampler_native_recovery_waiting_sessions{{{_JOB}}})", "Waiting for success"),
        (f"max(sampler_native_recovery_waiting_unknown_age_sessions{{{_JOB}}})", "Unknown age"),
    )
    result.chart(
        47,
        "Oldest recovery awaiting a successful turn",
        "s",
        "Age since the first recovery in the oldest known pending episode. Includes time without input. "
        "Zero means no pending Sessions. A gap can mean all pending ages are unknown.",
        (f"max(sampler_native_recovery_oldest_waiting_age_seconds{{{_JOB}}})", "Oldest known age"),
    )
    failures = f"increase(sampler_recovery_operation_failures_total{{{_JOB}}}[5m])"
    result.chart(
        48,
        "Recovery failures by operation · 5 min",
        "short",
        "Estimated failed attempts across replicas. Repeated failures can stall a Session before it is marked blocked.",
        (f"sum by (operation) ({failures})", "{{operation}}"),
        stacked=True,
    )
    result.chart(
        49,
        "Recovery failures by reason · 5 min",
        "short",
        "The same failed attempts grouped by cause. Check Sampler logs for the operation and PostgreSQL backend PID.",
        (f"sum by (reason) ({failures})", "{{reason}}"),
        stacked=True,
    )
    result.chart(
        52,
        "Context and lock time · 5 min",
        "s",
        "Cumulative time across transactions, including failures. Concurrent transactions add up. "
        "Lock phases include the locking query and row scan. PostgreSQL wait logs identify actual contention.",
        (f"sum by (phase) (increase(sampler_context_transaction_phase_seconds_sum{{{_JOB}}}[5m]))", "{{phase}}"),
        stacked=True,
        slot=50,
    )
    result.chart(
        53,
        "Context and lock time per transaction · p95",
        "s",
        "Five-minute p95 among transactions reaching each phase. Repeated calls within a transaction count together. "
        "Use the slow transaction log to compare phases for one operation.",
        (_quantile("context_transaction_phase", group="phase"), "{{phase}}"),
        slot=51,
    )
    return result.build()
