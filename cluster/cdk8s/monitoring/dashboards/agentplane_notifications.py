"""GitHub webhook admission, subscription routing and delivery in Agentplane staging."""

from grafana_foundation_sdk.models import dashboard

from cluster.cdk8s.monitoring.dashboards.agentplane_panels import AgentplaneDashboard

_JOB = 'job="agentplane/github-observer"'
_GITHUB = "agentplane_notifications_github"
_WEBHOOK = f"{_GITHUB}_webhook"
_QUEUE = f"{_GITHUB}_receipt_queue"
_PUBLICATION = f"{_QUEUE}_publication_seconds"
_RECONCILIATION = "notification_github_subscription_reconciliation"
_PR_API = f"{_GITHUB}_pr_"
_PR_API_REQUESTS = f"{_PR_API}api_requests_total"
_PR_API_RATE_LIMITS = f"{_PR_API}api_rate_limits_total"
_PR_API_WAIT = f"{_PR_API}api_wait_seconds"
_PR_REFRESH_OUTSTANDING = f"{_PR_API}refresh_outstanding"
_PR_REFRESH_OLDEST_SUCCESS = f"{_PR_API}refresh_oldest_success_seconds"
_PR_REFRESH_WITHOUT_SUCCESS = f"{_PR_API}refresh_without_success"
_SHADOW = f"{_GITHUB}_shadow_pages_total"
_ATTEMPTS = f"sum(increase({_WEBHOOK}_attempts_total{{{_JOB}}}[5m]))"
_REFUSALS = f'sum(increase({_WEBHOOK}_failures_total{{{_JOB},reason=~"ingress_busy|admission_timeout"}}[5m]))'
_LIFETIME = "Totals across reporting processes since each started. Counts can fall when replicas restart or retire."


def _quantile(metric: str, group: str = "", *, percentile: int = 95, window: str = "5m") -> str:
    labels = f"le, {group}" if group else "le"
    return f"histogram_quantile({percentile / 100}, sum by ({labels}) (rate({metric}_bucket{{{_JOB}}}[{window}])))"


def _slower_than(seconds: int) -> str:
    # Prometheus normalizes integer bucket labels to floats in newer versions.
    bucket = f'{_JOB},le=~"{seconds}([.]0)?"'
    return f"sum(increase({_PUBLICATION}_count{{{_JOB}}}[5m])) - sum(increase({_PUBLICATION}_bucket{{{bucket}}}[5m]))"


def _pages(*, candidate: bool, matched: bool) -> str:
    # The counter for each combination starts at its first page. Keep that page visible even if it is the only one.
    selector = f'{_JOB},candidate="{str(candidate).lower()}",matched="{str(matched).lower()}"'
    return f"sum({_SHADOW}{{{selector}}}) or 0 * sum({_SHADOW}{{{_JOB}}})"


def build_dashboard() -> dashboard.Dashboard:
    result = AgentplaneDashboard(
        "Notifications",
        "agentplane-notifications",
        "Follow provider watches, Action delivery, GitHub API budget decisions, refresh age, webhook admission, PostgreSQL, subscription wakeups and mailbox writes in staging.",
        "github",
        crosshair=True,
    )

    result.summary(
        1,
        "Webhook attempts · 5 min",
        _ATTEMPTS,
        "Estimated requests reaching the handler, including rejected requests.",
        decimals=0,
    )
    result.summary(
        2,
        "Admission refusals · 5 min",
        f"{_REFUSALS} or 0 * {_ATTEMPTS}",
        "Estimated requests rejected because the queue filled or the wait expired. Excludes caller cancellations and failures after admission.",
        decimals=0,
        warn=True,
    )
    result.summary(
        3,
        "GitHub lock wait · p95",
        _quantile(f"{_GITHUB}_lock_wait_seconds"),
        "Five-minute wait for the shared GitHub advisory lock across all operations, including failed attempts.",
        unit="s",
    )
    result.summary(
        4,
        "Unpredicted nonempty pages",
        _pages(candidate=False, matched=True),
        f"{_LIFETIME} Investigate before switching to targeted wakeups. Other triggers can also make a subscription due.",
        decimals=0,
        warn=True,
    )

    result.chart(
        0,
        "Webhook traffic",
        "reqps",
        "Five-minute request rates. Attempts include all outcomes. Accepted requests are split by the handler result.",
        (f"sum(rate({_WEBHOOK}_attempts_total{{{_JOB}}}[5m]))", "Attempts"),
        (f"sum by (outcome) (rate({_WEBHOOK}_accepted_total{{{_JOB}}}[5m]))", "Accepted · {{outcome}}"),
    )
    result.chart(
        1,
        "Webhook failures · 5 min",
        "short",
        "Estimated counts by reason. ingress_busy means a full queue. admission_timeout means the queue wait expired. "
        "Check body_timeout and ingest_timeout for stalls after admission.",
        (f"sum by (reason) (increase({_WEBHOOK}_failures_total{{{_JOB}}}[5m]))", "{{reason}}"),
        stacked=True,
    )
    result.chart(
        2,
        "Webhook concurrency per replica",
        "short",
        "Highest sampled active and waiting counts across replicas. Peaks can come from different replicas. Short bursts between exports can be missed.",
        (f"max({_WEBHOOK}_active{{{_JOB}}})", "Active"),
        (f"max({_WEBHOOK}_waiting{{{_JOB}}})", "Waiting"),
    )
    result.chart(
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
        result.chart(
            4 + offset,
            f"{title} by operation · p95",
            "s",
            f"{description} Five-minute windows.",
            (_quantile(f"{_GITHUB}_lock_{metric}_seconds", "operation"), "{{operation}}"),
        )
    result.chart(
        6,
        "GitHub transaction phases · p95",
        "s",
        "Five-minute phase durations across operations. Wake includes publishing changes to subscriptions. Percentiles cannot be added.",
        (_quantile(f"{_GITHUB}_phase_seconds", "phase"), "{{phase}}"),
    )
    result.chart(
        7,
        "Subscription wakeups",
        "suffix: subscriptions/s",
        "Five-minute rates of committed subscription updates. Only some writes bring a deadline forward. A subscription can be updated repeatedly.",
        (f"sum(rate({_GITHUB}_wake_subscriptions_selected_total{{{_JOB}}}[5m]))", "Rows updated"),
        (f"sum(rate({_GITHUB}_wake_subscriptions_rescheduled_total{{{_JOB}}}[5m]))", "Deadlines advanced"),
    )
    for offset, (matched, title) in enumerate([(True, "nonempty"), (False, "empty")]):
        result.chart(
            8 + offset,
            f"Shadow routing · {title} pages",
            "short",
            f"{_LIFETIME} A prediction covers any candidate since the last complete drain. "
            "Workers count committed pages by whether they contained eligible mailbox entries. Other triggers can also schedule a read.",
            (_pages(candidate=True, matched=matched), "Predicted wake"),
            (_pages(candidate=False, matched=matched), "No predicted wake"),
        )
    result.chart(
        10,
        "Matching queries",
        "suffix: queries/s",
        "Five-minute rates of raw matching queries returning zero or more deliveries, before the final mailbox checks.",
        (f"sum by (outcome) (rate({_GITHUB}_matches_total{{{_JOB}}}[5m]))", "{{outcome}}"),
        stacked=True,
    )
    result.chart(
        11,
        "Branch changes observed by polling",
        "short",
        f"{_LIFETIME} A matching webhook may arrive after the poll. A change without a receipt at poll time alone does not prove a lost delivery.",
        (f"sum by (webhook) ({_GITHUB}_branch_observations_total{{{_JOB}}})", "{{webhook}}"),
        stacked=True,
    )
    result.chart(
        12,
        "Subscription reconciliation",
        "suffix: reads/s",
        "Five-minute rates of completed GitHub subscription reads, including retries and deferred work.",
        (f"sum by (outcome) (rate({_RECONCILIATION}_completed{{{_JOB}}}[5m]))", "{{outcome}}"),
        stacked=True,
    )
    result.chart(
        13,
        "Worker latency · p95",
        "s",
        "Five-minute percentiles. Start delay runs from the scheduled attempt to the start of a GitHub read. "
        "Oldest overdue measures the oldest claimable subscription across sources at claim time.",
        (_quantile(f"{_RECONCILIATION}_start_delay"), "Start delay"),
        (_quantile(f"{_RECONCILIATION}_duration"), "Processing"),
        (_quantile("agentplane_notifications_worker_oldest_overdue_seconds"), "Oldest overdue"),
    )
    result.chart(
        14,
        "Mailbox append results · 5 min",
        "short",
        "Estimated number of append calls by gRPC status across sources. A call can contain multiple entries.",
        (f"sum by (code) (increase(agentplane_notifications_mailbox_append_rpc_total{{{_JOB}}}[5m]))", "{{code}}"),
        stacked=True,
    )
    result.chart(
        15,
        "Database pool waits · 5 min",
        "short",
        "Estimated requests that waited for a free database connection. Compare with advisory lock waits and pool usage.",
        (f"sum(increase(agentplane_notifications_database_pool_waits_total{{{_JOB}}}[5m]))", "Connection waits"),
    )
    result.chart(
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
        stacked=True,
    )
    result.chart(
        17,
        "Subscriptions awaiting mailbox retry",
        "short",
        "Active subscriptions by last refusal. "
        "Counts include backoff and use the maximum across replicas reading the same database. "
        "Session closed describes the last append, so a reopened session can remain until the next attempt.",
        (f"max by (reason) (agentplane_notifications_mailbox_retry_subscriptions{{{_JOB}}})", "{{reason}}"),
    )
    result.chart(
        18,
        "Queued GitHub receipts",
        "short",
        "Durable receipts waiting for publication. Each replica samples the same queue, so the chart takes the maximum. "
        "An empty queue is normal during inline processing.",
        (f"max({_QUEUE}_depth{{{_JOB}}})", "Pending receipts"),
    )
    result.chart(
        19,
        "Age of the first queued receipt",
        "s",
        "Time since the receipt at the lowest pending delivery position arrived. A failure here blocks later receipts. "
        "The maximum across replicas falls to zero when the queue drains.",
        (f"max({_QUEUE}_oldest_seconds{{{_JOB}}})", "Queue head age"),
    )
    result.chart(
        20,
        "GitHub receipt queue throughput",
        "suffix: receipts/s",
        "Five-minute rates across replicas. Counts committed queue inserts and completed publications. "
        "Excludes duplicates, empty polls and receipts processed inline.",
        (f"sum(rate({_QUEUE}_enqueued_total{{{_JOB}}}[5m]))", "Enqueued"),
        (f"sum(rate({_QUEUE}_applied_total{{{_JOB}}}[5m]))", "Applied"),
    )
    result.chart(
        21,
        "Receipt processing failures · 5 min",
        "short",
        "Estimated failed worker attempts across replicas. Repeated failures can refer to the same receipt. "
        "Check the Notification Service logs for 'GitHub receipt processing failed'.",
        (f"sum(increase({_QUEUE}_failures_total{{{_JOB}}}[5m]))", "Failed attempts"),
    )
    result.chart(
        22,
        "Receipt to publication",
        "s",
        "Five-minute percentiles from the stored receipt timestamp through successful queued publication, including retries. "
        "Excludes subsequent mailbox delivery. Check queue head age for work still pending.",
        *[(_quantile(_PUBLICATION, percentile=p), f"p{p}") for p in (50, 95, 99)],
    )
    result.chart(
        23,
        "Slow receipt publications · 5 min",
        "short",
        "Estimated counts of completed queued receipts above each threshold. A receipt over 30 seconds counts in all three lines.",
        *[(_slower_than(seconds), f"Over {seconds} s") for seconds in (1, 10, 30)],
    )
    for decision_index, (outcome, label) in enumerate(
        (
            ("admitted", "Admitted requests"),
            ("local_pacing", "Local pacing deferrals"),
            ("github_backoff", "GitHub backoff deferrals"),
        )
    ):
        for scope_index, (scope, scope_label) in enumerate((("app", "App"), ("installation", "Installation"))):
            number = 24 + 2 * decision_index + scope_index
            result.chart(
                number,
                f"Pull request API · {label} · {scope_label}",
                "reqps",
                f"Five-minute {label.lower()} rates for the {scope_label.lower()} scope, summed across replicas by resource.",
                (
                    f'sum by (resource) (rate({_PR_API_REQUESTS}{{{_JOB},scope="{scope}",outcome="{outcome}"}}[5m]))',
                    "{{resource}}",
                ),
                stacked=True,
            )
    result.chart(
        30,
        "GitHub rate-limit responses · 5 min",
        "short",
        "Actual GitHub responses that start or extend a provider block, summed across replicas by resource and scope. Includes responses with zero remaining quota. Local pacing decisions are not counted here.",
        (f"sum by (resource, scope) (increase({_PR_API_RATE_LIMITS}{{{_JOB}}}[5m]))", "{{resource}} · {{scope}}"),
        stacked=True,
    )
    for offset, percentile in enumerate((50, 95, 99)):
        result.chart(
            31 + offset,
            f"Pull request API budget wait · p{percentile}",
            "s",
            f"Five-minute p{percentile} of elapsed time from the first deferred request until a later admission for the shared refresh, including retries. Histogram bucket rates are summed across replicas before computing each percentile.",
            (_quantile(_PR_API_WAIT, "resource", percentile=percentile), "{{resource}}"),
        )
    result.chart(
        34,
        "Pull request refresh work outstanding",
        "short",
        "Active selected refresh resources that are due, in flight or stale, grouped by resource. Replicas sample the same database, so the dashboard takes their maximum.",
        (f"max by (resource) ({_PR_REFRESH_OUTSTANDING}{{{_JOB}}})", "{{resource}}"),
    )
    result.chart(
        35,
        "Age of oldest successful pull request refresh",
        "s",
        "Age of the oldest retained successful refresh across active selected resources, by resource. Replicas sample the same database, so the dashboard takes their maximum.",
        (f"max by (resource) ({_PR_REFRESH_OLDEST_SUCCESS}{{{_JOB}}})", "{{resource}}"),
    )
    result.chart(
        36,
        "Pull request refreshes without a success",
        "short",
        "Active selected refresh resources with no retained successful refresh or with their last success invalidated, by resource. Replicas sample the same database, so the dashboard takes their maximum.",
        (f"max by (resource) ({_PR_REFRESH_WITHOUT_SUCCESS}{{{_JOB}}})", "{{resource}}"),
    )
    provider = "agentplane_notification_provider"
    jobs = 'job=~"agentplane/(actions|github-observer)"'
    ready = f"{provider}_watch_ready{{{jobs}}}"
    result.chart(
        37,
        "Ready provider watches",
        "short",
        "Replicas with a complete Dispatcher snapshot. A missing series can also indicate telemetry loss.",
        (f"sum by (provider) ({ready})", "{{provider}}"),
    )
    for number, metric, title, unit in (
        (38, "pending", "Pending subscription decisions", "short"),
        (39, "oldest_pending_seconds", "Oldest pending decision", "s"),
    ):
        result.chart(
            number,
            title,
            unit,
            "Maximum across ready replicas. Each replica sees the same subscriptions.",
            (f"max by (provider) ({provider}_{metric}{{{jobs}}} and ({ready} == 1))", "{{provider}}"),
        )
    for number, metric, title in (
        (40, "disconnects", "Provider disconnects"),
        (41, "retries", "Subscription reconciliation retries"),
    ):
        result.chart(
            number,
            f"{title} · 5 min",
            "short",
            "Estimated attempts across replicas. Counters start on the first occurrence.",
            (
                f"sum by (provider) (increase({provider}_{metric}_total{{{jobs}}}[5m])) or 0 * sum by (provider) ({ready})",
                "{{provider}}",
            ),
        )
    result.chart(
        42,
        "Action checkpoint writes · 5 min",
        "short",
        "Confirmed writes across replicas, including concurrent writes and terminal exclusions.",
        (
            'sum(increase(agentplane_actions_subscription_checkpoint_writes_total{job="agentplane/actions"}[5m]))',
            "Writes",
        ),
    )
    result.chart(
        43,
        "Delivery lag · p95",
        "s",
        "Five-minute p95 from Action event to checkpoint (including historical replay), or from GitHub webhook receipt to queued publication.",
        (
            'histogram_quantile(0.95, sum by (le) (rate(agentplane_actions_subscription_delivery_lag_seconds_bucket{job="agentplane/actions"}[5m])))',
            "Action replay and delivery",
        ),
        (_quantile(_PUBLICATION), "GitHub queued publication"),
    )
    result.chart(
        44,
        "Repair reads finding changes no webhook recorded",
        "suffix: changes/h",
        "Hourly rates of repair reads by resource and PR state that found a change while no receipt was queued. "
        "A webhook delivered seconds later still counts; compare the change-age panel.",
        (
            f'sum by (resource, pr_state) (rate({_GITHUB}_repair_observations_total{{{_JOB},outcome="changed_not_seen_at_poll"}}[1h])) * 3600',
            "{{resource}} · {{pr_state}}",
        ),
    )
    result.chart(
        45,
        "Repair read outcomes",
        "suffix: reads/s",
        "Five-minute rates of repair reads by outcome. Unchanged reads found what a webhook or an earlier read already stored.",
        (f"sum by (outcome) (rate({_GITHUB}_repair_observations_total{{{_JOB}}}[5m]))", "{{outcome}}"),
        stacked=True,
    )
    result.chart(
        46,
        "Age of changes only repair found",
        "s",
        "One-hour percentiles of how old, by GitHub's timestamp, a change was when a repair read found it without a webhook. "
        "Ages well beyond the repair interval mean a longer interval would lose little.",
        (_quantile(f"{_GITHUB}_repair_change_age_seconds", percentile=50, window="1h"), "p50 age"),
        (_quantile(f"{_GITHUB}_repair_change_age_seconds", window="1h"), "p95 age"),
    )
    result.chart(
        47,
        "Worker passes by reason",
        "suffix: passes/s",
        "Five-minute rates of reads of due GitHub subscriptions by why they were due. "
        "Unknown covers deadlines an older replica moved during a roll.",
        (f"sum by (reason) (rate({_GITHUB}_passes_total{{{_JOB}}}[5m]))", "{{reason}}"),
        stacked=True,
    )
    result.chart(
        48,
        "Empty worker passes by reason",
        "percentunit",
        "Share of each reason's five-minute passes that delivered nothing.",
        (
            f'sum by (reason) (rate({_GITHUB}_passes_total{{{_JOB},outcome="empty"}}[5m])) / sum by (reason) (rate({_GITHUB}_passes_total{{{_JOB}}}[5m]))',
            "{{reason}}",
        ),
    )
    result.chart(
        49,
        "GitHub delivery latency",
        "s",
        "Five-minute percentiles from a GitHub event to its mailbox append. Received starts when the webhook was stored; "
        "provider_update starts at the updated_at GitHub sent, for event types that carry one.",
        (_quantile(f"{_GITHUB}_delivery_latency_seconds", "clock", percentile=50), "p50 · {{clock}}"),
        (_quantile(f"{_GITHUB}_delivery_latency_seconds", "clock"), "p95 · {{clock}}"),
    )
    result.chart(
        50,
        "PR API budget lag",
        "s",
        "How far the furthest App budget clock runs ahead of now: seconds of PR API requests already queued. "
        "Replicas sample the same row, so this takes the maximum.",
        (f"max({_PR_API}api_budget_lag_seconds{{{_JOB}}})", "Lag"),
    )
    result.chart(
        51,
        "Live watches",
        "short",
        "Unexpired subscriptions by PR state, and expired rows still stored. Replicas sample the same table, so this takes the maximum.",
        (f'max by (pr_state) (agentplane_notifications_subscriptions{{{_JOB},provider="github"}})', "{{pr_state}}"),
        (f"max(agentplane_notifications_expired_subscriptions{{{_JOB}}})", "Expired, still stored"),
    )
    return result.build()
