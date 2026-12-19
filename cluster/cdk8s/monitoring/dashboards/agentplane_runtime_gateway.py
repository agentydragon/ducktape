"""Runtime Gateway assignment health and route admission in staging."""

from grafana_foundation_sdk.models import dashboard

from cluster.cdk8s.monitoring.dashboards.agentplane_panels import AgentplaneDashboard

_NS = '{namespace="agentplane-staging"}'
_AGE = "agentplane_runtime_gateway_snapshot_age_seconds" + _NS
_CONNECTIONS = "agentplane_runtime_gateway_authenticated_connections" + _NS
_RECONNECTS = "agentplane_runtime_gateway_watch_reconnects_total" + _NS
_REJECTED = "agentplane_runtime_gateway_admission_rejections_total" + _NS
_POD = "{{pod}}"


def build_dashboard() -> dashboard.Dashboard:
    page = AgentplaneDashboard(
        "Runtime Gateway",
        "agentplane-runtime-gateway",
        "Assignment freshness, authenticated Runtime connections and rejected routes by staging gateway replica.",
        "runtime-gateway",
        crosshair=True,
    )
    page.summary(1, "Reporting replicas", f"count({_CONNECTIONS})", "Pods reporting connection counts, including zero.")
    page.summary(
        2, "Oldest snapshot", f"max({_AGE})", "Maximum age among replicas with a completed snapshot.", unit="s"
    )
    page.summary(
        3,
        "Connection spread",
        f"max({_CONNECTIONS}) - min({_CONNECTIONS})",
        "Difference between the busiest and least connected replica. Persistent skew can indicate a broken Runtime stream.",
        decimals=0,
    )
    # Reason counters appear only after the first rejection. Report zero only while a gateway is reporting.
    page.summary(
        4,
        "Rejected routes · 5 min",
        f"sum(increase({_REJECTED}[5m])) or (0 * count({_CONNECTIONS}))",
        "Estimated increase across all reasons. Check assignment freshness and the affected Pod below.",
        warn=True,
    )
    page.chart(
        0,
        "Assignment snapshot age",
        "s",
        "Only complete snapshots refresh the deadline. A replica without a first snapshot has no age. The staging default expires at 30 seconds.",
        (_AGE, _POD),
        ("vector(30)", "Expiry · 30 s"),
    )
    page.chart(
        1,
        "Authenticated Runtime connections",
        "short",
        "Each replica watches the same inventory. Compare counts across Pods; do not sum them as distinct Environments.",
        (_CONNECTIONS, _POD),
    )
    page.chart(
        2,
        "Assignment watch reconnects · 5 min",
        "short",
        "Retries after the Environments watch disconnects. Check Environments availability if age also rises.",
        (f"increase({_RECONNECTS}[5m])", _POD),
    )
    page.chart(
        3,
        "Rejected routes by reason · 5 min",
        "short",
        "Expired indicates a stale snapshot. Disconnected indicates no authenticated connection. Check the assignment for identity, incarnation or admission mismatches.",
        (f"sum by (reason) (increase({_REJECTED}[5m]))", "{{reason}}"),
        stacked=True,
    )
    return page.build()
