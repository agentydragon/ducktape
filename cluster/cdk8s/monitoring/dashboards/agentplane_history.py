"""History append traffic, packing decisions and ordinary-row churn."""

from grafana_foundation_sdk.models import dashboard

from cluster.cdk8s.monitoring.dashboards.agentplane_panels import AgentplaneDashboard

_JOB = 'job="agentplane/history-service"'
_EXPORTER = 'job="agentplane/central-sampler"'
_SAMPLER = f'{_JOB},writer="sampler"'
_ENTRIES = "agentplane_history_append_entries"
_BYTES = "agentplane_history_append_wire_bytes"
_EVENTS = "agentplane_history_storage_events_total"


def _rate(metric: str, filters: str) -> str:
    return f"sum(rate({metric}{{{filters}}}[5m]))"


def _operation(operation: str) -> str:
    return _rate(_EVENTS, f'{_JOB},operation="{operation}"')


def build_dashboard() -> dashboard.Dashboard:
    result = AgentplaneDashboard(
        "History",
        "agentplane-history",
        "Track Sampler events through History and Thread projection. Compare packing and row churn with PostgreSQL WAL.",
        "history",
        crosshair=True,
    )
    appends = _rate(f"{_ENTRIES}_count", _SAMPLER)
    entries = _rate(f"{_ENTRIES}_sum", _SAMPLER)
    ordinary = _operation("ordinary_insert")
    deleted = _operation("packed_old_tail_delete")
    result.summary(
        1,
        "Sampler entries per append",
        f"{entries} / ({appends} > 0)",
        "Mean new cursors in a Sampler append over five minutes. Replay-only calls are excluded.",
        decimals=1,
    )
    result.summary(
        2,
        "Sampler wire bytes per append",
        f"{_rate(f'{_BYTES}_sum', _SAMPLER)} / ({appends} > 0)",
        "Mean serialized EventEntry bytes before body normalization.",
        unit="bytes",
    )
    result.summary(
        3,
        "Ordinary inserts",
        ordinary,
        "New events written as individual rows across all writers.",
        unit="suffix: rows/s",
    )
    result.summary(
        4,
        "Old rows packed",
        deleted,
        "Earlier ordinary rows deleted by packing across all writers.",
        unit="suffix: rows/s",
    )
    for index, (metric, label, unit) in enumerate(((_ENTRIES, "entries", "short"), (_BYTES, "wire bytes", "bytes"))):
        buckets = f"sum by (le) (rate({metric}_bucket{{{_SAMPLER}}}[5m]))"
        result.chart(
            index,
            f"Sampler append · {label}",
            unit,
            "Five-minute histogram estimates for appends with new cursors. The wire size is measured before HTTP body normalization.",
            (f"histogram_quantile(0.5, {buckets})", "Median"),
            (f"histogram_quantile(0.95, {buckets})", "p95"),
        )
    result.chart(
        2,
        "New cursors by writer",
        "suffix: entries/s",
        "Fresh cursors committed over five minutes, including entries settled immediately.",
        (f"sum by (writer) (rate({_ENTRIES}_sum{{{_JOB}}}[5m]))", "{{writer}}"),
        stacked=True,
    )
    result.chart(
        3,
        "Appends by flush trigger",
        "suffix: appends/s",
        "Each append with new cursors contributes once. A single wire batch can produce multiple appends.",
        (f"sum by (trigger) (rate({_ENTRIES}_count{{{_JOB}}}[5m]))", "{{trigger}}"),
        stacked=True,
    )
    result.chart(
        4,
        "Where new events went",
        "suffix: entries/s",
        "Disjoint outcomes for fresh events across writers. Rewritten survivors and earlier ordinary rows are excluded.",
        (
            f'sum by (operation) (rate({_EVENTS}{{{_JOB},operation=~"packed_fresh|ordinary_insert|settled_fresh"}}[5m]))',
            "{{operation}}",
        ),
        stacked=True,
    )
    result.chart(
        5,
        "Ordinary row churn",
        "suffix: rows/s",
        "Packing can delete rows from an earlier window. Similar rates do not establish that the same events were inserted and deleted.",
        (ordinary, "New inserts"),
        (deleted, "Deleted by packing"),
        (_operation("settlement_survivor_insert"), "Settlement rewrites"),
    )
    result.chart(
        6,
        "Packing decisions",
        "suffix: cuts/s",
        "Each packing attempt records one outcome, including the first failed partial-block check. Attempts can outlive a rolled-back transaction.",
        (f"sum by (outcome) (rate(agentplane_history_pack_cuts_total{{{_JOB}}}[5m]))", "{{outcome}}"),
        stacked=True,
    )
    result.chart(
        7,
        "Ordinary inserts by event kind",
        "suffix: entries/s",
        "New individual rows by event kind. For a quieter kind compare the input counts below with the minimum fresh count.",
        (f'sum by (kind) (rate({_EVENTS}{{{_JOB},operation="ordinary_insert"}}[5m]))', "{{kind}}"),
        stacked=True,
    )
    for index, (source, label) in enumerate((("fresh", "Fresh"), ("old", "Previously stored"))):
        metric = f"agentplane_history_pack_{source}_entries"
        result.chart(
            8 + index,
            f"{label} entries per packing attempt",
            "short",
            "Five-minute mean by event kind. Old entries were stored in an earlier transaction and can be reconsidered multiple times.",
            (
                f"sum by (kind) (rate({metric}_sum{{{_JOB}}}[5m])) / (sum by (kind) (rate({metric}_count{{{_JOB}}}[5m])) > 0)",
                "{{kind}}",
            ),
        )
    result.chart(
        10,
        "Oldest Sampler event awaiting a completed snapshot",
        "s",
        "Maximum age across Sessions and replicas of the first event past the export checkpoint. "
        "The checkpoint waits for the entire snapshot. Individual events may already be committed and visible. "
        "An empty queue reports zero. A missing timestamp suppresses the age sample.",
        (f"max(sampler_history_export_oldest_pending_age_seconds{{{_EXPORTER}}})", "Oldest pending"),
    )
    result.chart(
        11,
        "Sampler cursors awaiting snapshot or projection",
        "short",
        "Outstanding cursors at two overlapping boundaries. A partial export can already be folded. "
        "Thread lag counts committed History cursors ahead of the Thread checkpoint, including settled ranges. "
        "Max deduplicates replicas reading the same database. Do not add these series.",
        (f"max(sampler_history_export_pending_entries{{{_EXPORTER}}})", "Snapshot pending"),
        (f"max(agentplane_history_sampler_pending_fold_entries{{{_JOB}}})", "Thread pending"),
    )
    for index, (quantile, label) in enumerate(((0.5, "median"), (0.95, "p95"))):
        result.chart(
            12 + index,
            f"Sampler event age at each stage · {label}",
            "s",
            "Five-minute percentiles from the Sampler journal timestamp to each completed stage. History counts new "
            "events. Sampler observes covering data ACKs and concurrent exporters can overlap. Thread counts retained "
            "events at projection commit, before browser delivery. Clock skew affects ages. Samples differ, so do not "
            "subtract percentiles. Check pending cursors when a stage stops reporting.",
            *[
                (f"histogram_quantile({quantile}, sum by (le) (rate({buckets}[5m])))", legend)
                for buckets, legend in (
                    (f'agentplane_history_sampler_event_age_seconds_bucket{{{_JOB},stage="append"}}', "History commit"),
                    (f"sampler_history_export_ack_age_seconds_bucket{{{_EXPORTER}}}", "Sampler ACK"),
                    (f'agentplane_history_sampler_event_age_seconds_bucket{{{_JOB},stage="thread"}}', "Thread commit"),
                )
            ],
        )
    return result.build()
