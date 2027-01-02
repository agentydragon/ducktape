"""The PostgreSQL Code Mode pool and its supervisors in staging."""

from grafana_foundation_sdk.models import dashboard

from cluster.cdk8s.monitoring.dashboards.agentplane_panels import AgentplaneDashboard

_SUPERVISOR = 'job="agentplane/code-mode-supervisor"'
_POOL = 'job=~"agentplane/(central-sampler|code-mode-supervisor)"'


def build_dashboard() -> dashboard.Dashboard:
    page = AgentplaneDashboard(
        "Code Mode",
        "agentplane-code-mode",
        "Staging Code Mode: PostgreSQL transactions, claimed cells, and supervisor capacity.",
        "code-mode",
    )
    page.summary(
        1,
        "Pending cells",
        f"max(code_mode_pending_cells{{{_SUPERVISOR}}})",
        "Unclaimed cells, including those waiting for a Session slot.",
    )
    page.summary(
        2,
        "Oldest pending cell",
        f"max(code_mode_oldest_pending_cell_seconds{{{_SUPERVISOR}}})",
        "Age of the oldest unclaimed cell in PostgreSQL. Each supervisor sees the same queue.",
        unit="s",
    )
    page.summary(
        3,
        "Active claims",
        f"sum(code_mode_supervisor_active_cells{{{_SUPERVISOR}}})",
        "Claims currently occupying a local slot, including worker startup and retirement.",
    )
    page.summary(
        4,
        "Supervisor cell capacity",
        f"sum(code_mode_supervisor_cell_limit{{{_SUPERVISOR}}})",
        "Sum of configured slots across reporting supervisors. Session concurrency can reduce available capacity.",
    )
    page.chart(
        0,
        "Transaction failures",
        "ops",
        "Five-minute rate by named pool transaction and result. SQLSTATE 40P01 is deadlock; 40001 is serialization failure.",
        (
            f'sum by (operation, outcome) (rate(code_mode_transactions_total{{{_POOL},outcome!="ok"}}[5m]))',
            "{{operation}} · {{outcome}}",
        ),
    )
    page.chart(
        1,
        "Transaction latency · p95",
        "s",
        "Five-minute percentiles, from transaction entry to return, including commit.",
        (
            f"histogram_quantile(0.95, sum by (le, operation) (rate(code_mode_transaction_duration_seconds_bucket{{{_POOL}}}[5m])))",
            "{{operation}}",
        ),
    )
    page.chart(
        2,
        "Cells by outcome",
        "ops",
        "Five-minute rate at the end of a local claim. Lease and commit failures may lack a durable terminal event.",
        (
            f'sum by (outcome) (rate(code_mode_cells_finished_total{{{_SUPERVISOR},outcome!="limit"}}[5m]))',
            "{{outcome}}",
        ),
        (
            f'sum by (limit_reason) (rate(code_mode_cells_finished_total{{{_SUPERVISOR},outcome="limit"}}[5m]))',
            "limit · {{limit_reason}}",
        ),
        stacked=True,
    )
    page.chart(
        3,
        "Cell claim duration · p95",
        "s",
        "Local claim processing through retirement. Covers startup and settlement; excludes queue wait.",
        (
            f'histogram_quantile(0.95, sum by (le, outcome) (rate(code_mode_cell_claim_duration_seconds_bucket{{{_SUPERVISOR},outcome!="limit"}}[5m])))',
            "{{outcome}}",
        ),
        (
            f'histogram_quantile(0.95, sum by (le, limit_reason) (rate(code_mode_cell_claim_duration_seconds_bucket{{{_SUPERVISOR},outcome="limit"}}[5m])))',
            "limit · {{limit_reason}}",
        ),
    )
    page.chart(
        4,
        "Claims by scan trigger",
        "ops",
        "Five-minute rates. A rescan can win a race with NOTIFY; a rescan claim does not prove a notification was lost.",
        (f"sum by (trigger) (rate(code_mode_cells_claimed_total{{{_SUPERVISOR}}}[5m]))", "{{trigger}}"),
    )
    page.chart(
        18,
        "Tool calls by scan trigger",
        "ops",
        "Rescans include startup and newly freed slots in the Sampler, plus listener reconnects and timer scans. They do not prove a NOTIFY was lost.",
        (f"sum by (stage, trigger) (rate(code_mode_call_discoveries_total{{{_POOL}}}[5m]))", "{{stage}} · {{trigger}}"),
        slot=5,
    )
    page.chart(
        6,
        "Queue snapshot availability",
        "short",
        "A zero means the database query failed; a missing series means no exporter reported.",
        (f"min(code_mode_queue_snapshot_up{{{_SUPERVISOR}}})", "Queue snapshot"),
    )
    page.chart(
        7,
        "Draining supervisors",
        "short",
        "Supervisors that stopped claiming and are waiting for active workers to retire.",
        (f"sum(code_mode_supervisor_draining{{{_SUPERVISOR}}})", "Draining"),
    )
    page.chart(
        8,
        "Worker process exits",
        "ops",
        "Five-minute exit rate. SIGKILL does not establish OOM; SIGSYS is recorded as the signal received.",
        (f"sum by (reason) (rate(code_mode_worker_exits_total{{{_SUPERVISOR}}}[5m]))", "{{reason}}"),
    )
    page.chart(
        9,
        "Sampled worker peak PSS · p95",
        "bytes",
        "Maximum observed proportional set size per process. Short peaks can be missed. PSS is not the V8 heap budget.",
        (
            f"histogram_quantile(0.95, sum by (le) (rate(code_mode_worker_sampled_peak_pss_bytes_bucket{{{_SUPERVISOR}}}[5m])))",
            "p95",
        ),
    )
    page.chart(
        19,
        "Callbacks by outcome",
        "ops",
        "Five-minute rate by callback operation and outcome, excluding successes and loads with no saved value. Limit refusals are broken out by reason.",
        (
            f'sum by (operation, outcome) (rate(code_mode_callbacks_total{{{_POOL},outcome!~"ok|no_saved_value|limit"}}[5m]))',
            "{{operation}} · {{outcome}}",
        ),
        (
            f'sum by (operation, limit_reason) (rate(code_mode_callbacks_total{{{_POOL},outcome="limit"}}[5m]))',
            "{{operation}} · limit · {{limit_reason}}",
        ),
        stacked=True,
        slot=10,
    )
    page.chart(
        11,
        "Callback latency · p95",
        "s",
        "Store/load/notify completion and worker wait for tool call results.",
        (
            f"histogram_quantile(0.95, sum by (le, operation) (rate(code_mode_callback_duration_seconds_bucket{{{_POOL}}}[5m])))",
            "{{operation}}",
        ),
    )
    page.chart(
        12,
        "Callback payload bytes",
        "Bps",
        "Successful reads and committed writes. Counts logical payload bytes.",
        (f"sum by (operation) (rate(code_mode_callback_bytes_total{{{_POOL}}}[5m]))", "{{operation}}"),
    )
    page.chart(
        13,
        "Saved value budget use · p95",
        "percentunit",
        "Fractions observed after successful writes, per Session budget. Idle Sessions are not sampled.",
        (
            f"histogram_quantile(0.95, sum by (le, budget) (rate(code_mode_saved_value_budget_fraction_bucket{{{_SUPERVISOR}}}[5m])))",
            "{{budget}}",
        ),
    )
    page.chart(
        14,
        "Output backpressure",
        "ops",
        "Refused batch attempts. A retry can count more than once.",
        (f"sum(rate(code_mode_output_backpressure_total{{{_SUPERVISOR}}}[5m]))", "Refused batches"),
    )
    page.chart(
        15,
        "Recovery and expiry",
        "ops",
        "Committed recoveries, abandoned calls, and waits that returned an expired result.",
        (f"sum(rate(code_mode_cells_recovered_total{{{_POOL}}}[5m]))", "Recovered cells"),
        (f"sum(rate(code_mode_calls_abandoned_total{{{_POOL}}}[5m]))", "Abandoned calls"),
        (f"sum(rate(code_mode_expired_waits_total{{{_POOL}}}[5m]))", "Expired waits"),
    )
    page.chart(
        16,
        "Evicted uncollected results",
        "ops",
        "Results discarded by committed sweeps, excluding delivered results.",
        (f"sum by (reason) (rate(code_mode_evicted_results_total{{{_POOL}}}[5m]))", "{{reason}}"),
    )
    page.chart(
        17,
        "Evicted payload bytes",
        "Bps",
        "Logical start, event, and result bytes discarded in committed sweeps.",
        (f"sum by (reason) (rate(code_mode_evicted_payload_bytes_total{{{_POOL}}}[5m]))", "{{reason}}"),
    )
    page.chart(
        5,
        "Worker launch · p95",
        "s",
        "Launch attempt until worker handshake or failure. Early exits do not identify a sandbox failure cause.",
        (
            f"histogram_quantile(0.95, sum by (le, outcome) (rate(code_mode_worker_launch_duration_seconds_bucket{{{_SUPERVISOR}}}[5m])))",
            "{{outcome}}",
        ),
        slot=18,
    )
    page.chart(
        10,
        "Queue wait · p95",
        "s",
        "Database schedule timestamp to committed claim, across supervisors.",
        (
            f"histogram_quantile(0.95, sum by (le) (rate(code_mode_queue_wait_seconds_bucket{{{_SUPERVISOR}}}[5m])))",
            "p95",
        ),
        slot=19,
    )
    return page.build()
