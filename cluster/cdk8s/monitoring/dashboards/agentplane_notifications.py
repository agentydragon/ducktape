"""GitHub webhook admission, subscription routing and delivery in Agentplane staging."""

from grafana_foundation_sdk.builders import stat
from grafana_foundation_sdk.builders.common import ReduceDataOptions, VizLegendOptions
from grafana_foundation_sdk.builders.dashboard import Dashboard, FieldColor, ThresholdsConfig
from grafana_foundation_sdk.models import common, dashboard

from cluster.cdk8s.monitoring.dashboards.foundation import line_panel, mimir, mimir_query

_JOB = 'job="agentplane/notifications"'
_GITHUB = "agentplane_notifications_github"
_WEBHOOK = f"{_GITHUB}_webhook"
_RECONCILIATION = "notification_github_subscription_reconciliation"
_SHADOW = f"{_GITHUB}_shadow_pages_total"
_ATTEMPTS = f"sum(increase({_WEBHOOK}_attempts_total{{{_JOB}}}[5m]))"
_REFUSALS = f'sum(increase({_WEBHOOK}_failures_total{{{_JOB},reason=~"ingress_busy|admission_timeout"}}[5m]))'
_LIFETIME = "Totals across reporting processes since each started. Counts can fall when replicas restart or retire."


def _p95(metric: str, group: str = "") -> str:
    labels = f"le, {group}" if group else "le"
    return f"histogram_quantile(0.95, sum by ({labels}) (rate({metric}_bucket{{{_JOB}}}[5m])))"


def _pages(*, candidate: bool, matched: bool) -> str:
    # The counter for each combination starts at its first page. Keep that page visible even if it is the only one.
    selector = f'{_JOB},candidate="{str(candidate).lower()}",matched="{str(matched).lower()}"'
    return f"sum({_SHADOW}{{{selector}}}) or 0 * sum({_SHADOW}{{{_JOB}}})"


def build_dashboard() -> dashboard.Dashboard:
    result = (
        Dashboard("Agentplane • GitHub notifications")
        .uid("agentplane-notifications")
        .description(
            "Follow GitHub deliveries through webhook admission, PostgreSQL, subscription wakeups and mailbox writes in staging."
        )
        .tags(["agentplane", "staging", "github"])
        .tooltip(dashboard.DashboardCursorSync.CROSSHAIR)
        .refresh("30s")
        .time("now-1h", "now")
        .version(1)
    )

    def summary(
        number: int, title: str, expr: str, description: str, *, unit: str = "short", warn: bool = False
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
        if unit == "short":
            panel.decimals(0)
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
        result.with_panel(panel)

    summary(
        1,
        "Webhook attempts · 5 min",
        _ATTEMPTS,
        "Estimated requests reaching the handler, including rejected requests.",
    )
    summary(
        2,
        "Admission refusals · 5 min",
        f"{_REFUSALS} or 0 * {_ATTEMPTS}",
        "Estimated requests rejected because the queue filled or the wait expired. Excludes caller cancellations and failures after admission.",
        warn=True,
    )
    summary(
        3,
        "GitHub lock wait · p95",
        _p95(f"{_GITHUB}_lock_wait_seconds"),
        "Five-minute wait for the shared GitHub advisory lock across all operations, including failed attempts.",
        unit="s",
    )
    summary(
        4,
        "Unpredicted nonempty pages",
        _pages(candidate=False, matched=True),
        f"{_LIFETIME} Investigate before switching to targeted wakeups. Other triggers can also make a subscription due.",
        warn=True,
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
        "Webhook traffic",
        "reqps",
        "Five-minute request rates. Attempts include all outcomes. Accepted requests are split by the handler result.",
        (f"sum(rate({_WEBHOOK}_attempts_total{{{_JOB}}}[5m]))", "Attempts"),
        (f"sum by (outcome) (rate({_WEBHOOK}_accepted_total{{{_JOB}}}[5m]))", "Accepted · {{outcome}}"),
    )
    chart(
        1,
        "Webhook failures · 5 min",
        "short",
        "Estimated counts by reason. ingress_busy means a full queue. admission_timeout means the queue wait expired. "
        "Check body_timeout and ingest_timeout for stalls after admission.",
        (f"sum by (reason) (increase({_WEBHOOK}_failures_total{{{_JOB}}}[5m]))", "{{reason}}"),
    )
    chart(
        2,
        "Webhook concurrency per replica",
        "short",
        "Highest sampled active and waiting counts across replicas. Peaks can come from different replicas. Short bursts between exports can be missed.",
        (f"max({_WEBHOOK}_active{{{_JOB}}})", "Active"),
        (f"max({_WEBHOOK}_waiting{{{_JOB}}})", "Waiting"),
    )
    chart(
        3,
        "PostgreSQL connection pool",
        "short",
        "Highest sampled count for each gauge across replicas. Workers, webhook handlers and gRPC share the pool on each replica.",
        *[
            (f"max(agentplane_notifications_database_connections_{gauge}{{{_JOB}}})", label)
            for gauge, label in [("in_use", "In use"), ("open", "Open"), ("limit", "Limit")]
        ],
    )
    for offset, (metric, title, description) in enumerate(
        [
            ("wait", "GitHub lock wait", "Time spent acquiring the advisory lock, including failed attempts."),
            (
                "hold",
                "GitHub lock hold",
                "Time from acquisition through commit or rollback, as observed by the client.",
            ),
        ]
    ):
        chart(
            4 + offset,
            f"{title} by operation · p95",
            "s",
            f"{description} Five-minute windows.",
            (_p95(f"{_GITHUB}_lock_{metric}_seconds", "operation"), "{{operation}}"),
        )
    chart(
        6,
        "GitHub transaction phases · p95",
        "s",
        "Five-minute phase durations across operations. Wake includes publishing changes to subscriptions. Percentiles cannot be added.",
        (_p95(f"{_GITHUB}_phase_seconds", "phase"), "{{phase}}"),
    )
    chart(
        7,
        "Subscription wakeups",
        "suffix: subscriptions/s",
        "Five-minute rates of committed subscription updates. Only some writes bring a deadline forward. A subscription can be updated repeatedly.",
        (f"sum(rate({_GITHUB}_wake_subscriptions_selected_total{{{_JOB}}}[5m]))", "Rows updated"),
        (f"sum(rate({_GITHUB}_wake_subscriptions_rescheduled_total{{{_JOB}}}[5m]))", "Deadlines advanced"),
    )
    for offset, (matched, title) in enumerate([(True, "nonempty"), (False, "empty")]):
        chart(
            8 + offset,
            f"Shadow routing · {title} pages",
            "short",
            f"{_LIFETIME} A prediction covers any candidate since the last complete drain. "
            "Workers count committed pages by whether they contained eligible mailbox entries. Other triggers can also schedule a read.",
            (_pages(candidate=True, matched=matched), "Predicted wake"),
            (_pages(candidate=False, matched=matched), "No predicted wake"),
        )
    chart(
        10,
        "Matching queries",
        "suffix: queries/s",
        "Five-minute rates of raw matching queries returning zero or more deliveries, before the final mailbox checks.",
        (f"sum by (outcome) (rate({_GITHUB}_matches_total{{{_JOB}}}[5m]))", "{{outcome}}"),
    )
    chart(
        11,
        "Branch changes observed by polling",
        "short",
        f"{_LIFETIME} A matching webhook may arrive after the poll. A change without a receipt at poll time alone does not prove a lost delivery.",
        (f"sum by (webhook) ({_GITHUB}_branch_observations_total{{{_JOB}}})", "{{webhook}}"),
    )
    chart(
        12,
        "Subscription reconciliation",
        "suffix: reads/s",
        "Five-minute rates of completed GitHub subscription reads, including retries and deferred work.",
        (f"sum by (outcome) (rate({_RECONCILIATION}_completed{{{_JOB}}}[5m]))", "{{outcome}}"),
    )
    chart(
        13,
        "Worker latency · p95",
        "s",
        "Five-minute percentiles. Start delay runs from the scheduled attempt to the start of a GitHub read. "
        "Oldest overdue measures the oldest claimable subscription across sources at claim time.",
        (_p95(f"{_RECONCILIATION}_start_delay"), "Start delay"),
        (_p95(f"{_RECONCILIATION}_duration"), "Processing"),
        (_p95("agentplane_notifications_worker_oldest_overdue_seconds"), "Oldest overdue"),
    )
    chart(
        14,
        "Mailbox append results · 5 min",
        "short",
        "Estimated number of append calls by gRPC status across sources. A call can contain multiple entries.",
        (f"sum by (code) (increase(agentplane_notifications_mailbox_append_rpc_total{{{_JOB}}}[5m]))", "{{code}}"),
    )
    chart(
        15,
        "Database pool waits · 5 min",
        "short",
        "Estimated requests that waited for a free database connection. Compare with advisory lock waits and pool usage.",
        (f"sum(increase(agentplane_notifications_database_pool_waits_total{{{_JOB}}}[5m]))", "Connection waits"),
    )
    chart(
        16,
        "Mailbox retries scheduled · 5 min",
        "short",
        "Estimated retry schedules committed after a refused append, by provider and reason. "
        "Repeats count again. Other includes refusals from older Dispatchers without a specific reason. "
        "Transport failures are excluded. Counters start at the first retry.",
        (
            f"sum by (provider, reason) (increase(agentplane_notifications_mailbox_retries_total{{{_JOB}}}[5m]))",
            "{{provider}} · {{reason}}",
        ),
    )
    chart(
        17,
        "Subscriptions and sessions awaiting mailbox retry",
        "short",
        "Active subscriptions and distinct destination sessions by last refusal. A session can appear under several reasons. "
        "Counts include backoff and use the maximum across replicas reading the same database. "
        "Session closed describes the last append, so a reopened session can remain until the next attempt.",
        (
            f"max by (reason) (agentplane_notifications_mailbox_retry_subscriptions{{{_JOB}}})",
            "Subscriptions · {{reason}}",
        ),
        (f"max by (reason) (agentplane_notifications_mailbox_retry_sessions{{{_JOB}}})", "Sessions · {{reason}}"),
    )
    built = result.build()
    built.schema_version = 39
    return built
