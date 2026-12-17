"""SeaweedFS maintenance, replication and S3 gateway PrometheusRules.

The seaweedfs-operator generates and owns ServiceMonitors for the Seaweed CR's components
(including its internal S3 gateway) from `metricsPort` fields. Change those ports in
`cluster.py`; the operator names them `<component>-metrics` (e.g. `master-metrics`). The
independent public S3 gateway and its ServiceMonitor belong to `public_s3.py`.
"""

from __future__ import annotations

from cdk8s import ApiObjectMetadata, App, Chart
from prometheus_operator_prometheusrule_crds.com.coreos.monitoring import PrometheusRule, PrometheusRuleSpec
from python.runfiles import Runfiles

from cluster.cdk8s.providers.prometheus_operator.prometheus_rule import Rule, group
from cluster.cdk8s.seaweedfs import health_promql, namespace, public_s3
from cluster.cdk8s.seaweedfs.endpoints import FILER_LOG_PURGE, S3

NAME = "seaweedfs-monitoring"
_PROMQL_DIR = Runfiles.CreateOrRaise().root() / "ducktape/cluster/cdk8s/seaweedfs"
_S3_GATEWAY_SERVICES = (S3.name, public_s3.NAME)
_S3_GATEWAY_SERVICE_MATCHER = "|".join(_S3_GATEWAY_SERVICES)


def _s3_promql(filename: str, *, service: str = _S3_GATEWAY_SERVICE_MATCHER) -> str:
    return (
        (_PROMQL_DIR / filename)
        .read_text()
        .replace("@NAMESPACE@", namespace.NAME)
        .replace("@GATEWAY_SERVICES@", _S3_GATEWAY_SERVICE_MATCHER)
        .replace("@SERVICE@", service)
    )


_S3_GATEWAY_REQUEST_ERRORS = [
    Rule.alert(
        "SeaweedS3RequestErrorsHigh",
        _s3_promql("s3-request-errors-high.promql"),
        for_="10m",
        labels={"severity": "warning"},
        summary="SeaweedFS S3 {{ $labels.service }} {{ $labels.type }} requests are returning 5xx",
        description=(
            "For {{ $labels.service }} {{ $labels.type }}, either at least 5% of at least 20 requests in each trailing "
            "5-minute window returned 5xx for 10 minutes, or at least 4 requests returned 5xx in the trailing 15 "
            "minutes while fewer than 60 requests of that type were made. Either condition must remain true for 10 "
            "minutes. A compact burst of four failures can satisfy the low-volume branch while those errors remain "
            "inside the rolling 15-minute window; failures spread near the window boundary may not. Request types are "
            "evaluated separately, so read traffic cannot dilute write errors. Expected S3 4xx responses and client "
            "cancellations (499) are excluded."
        ),
    )
]

# Full request duration includes payload transfer time. Use GET time-to-first-byte so a
# large healthy download does not look like a slow gateway; keep full-duration thresholds
# for the size-independent metadata operations. Each p95 needs at least 20 requests in its
# trailing 5m window, and the threshold must persist for 15m. These are warning tripwires,
# not SLOs; payload-bearing PUT/POST/COPY requests are excluded from this latency alert.
_S3_GATEWAY_LATENCY = [
    Rule.alert(
        "SeaweedS3GatewayLatencyHigh",
        _s3_promql("s3-gateway-latency-high.promql"),
        for_="15m",
        labels={"severity": "warning"},
        summary="SeaweedFS S3 {{ $labels.service }} {{ $labels.type }} latency is high",
        description=(
            "The 95th percentile of GET time-to-first-byte exceeded 30s, or the 95th percentile of DELETE/LIST request "
            "duration exceeded 5s, with at least 20 requests of that type in each trailing 5-minute window for 15 "
            "minutes. GET uses time-to-first-byte because download size affects total duration. PUT, POST, and COPY "
            "full duration is excluded because payload size can explain it."
        ),
    )
]

_S3_GATEWAY_TARGETS_MISSING = [
    Rule.alert(
        "SeaweedS3GatewayTargetMissing",
        f'absent_over_time(up{{namespace="{namespace.NAME}",service="{service}"}}[10m])',
        for_="5m",
        labels={"severity": "warning"},
        summary="SeaweedFS S3 metrics target {{ $labels.service }} is missing",
        description=(
            "No `up` samples have been discovered for the expected {{ $labels.service }} metrics service in "
            f"{namespace.NAME} for 15 minutes. This indicates missing target discovery or ServiceMonitor wiring. "
            "A discovered target whose scrape returns `up=0` is handled by TargetDown."
        ),
    )
    for service in _S3_GATEWAY_SERVICES
]

_S3_GATEWAY_TARGET_COUNT_LOW = [
    Rule.alert(
        "SeaweedS3GatewayTargetCountLow",
        _s3_promql("s3-gateway-target-count-low.promql", service=service),
        for_="10m",
        labels={"severity": "warning"},
        summary="SeaweedFS S3 metrics targets for {{ $labels.service }} are below desired replicas",
        description=(
            "The number of discovered `up` targets for {{ $labels.service }} is below the Kubernetes Deployment's "
            "desired replica count for 10 minutes. This detects a missing pod target even while another replica is "
            "healthy. A target that is discovered but returns `up=0` is handled by TargetDown."
        ),
    )
    for service in _S3_GATEWAY_SERVICES
]

_S3_GATEWAY_METRICS_MISSING = [
    Rule.alert(
        "SeaweedS3GatewayMetricsMissing",
        _s3_promql("s3-gateway-metrics-missing.promql", service=service),
        for_="5m",
        labels={"severity": "warning"},
        summary="SeaweedFS S3 gauge metrics are missing from {{ $labels.service }} pod {{ $labels.pod }}",
        description=(
            "This pod has had successful metric scrapes but the always-exported "
            "SeaweedFS_s3_in_flight_requests gauge has been absent for 10 minutes. The expression is per pod, so a "
            "healthy sibling does not mask a malformed exporter. If the target itself is absent, "
            "SeaweedS3GatewayTargetCountLow or SeaweedS3GatewayTargetMissing covers it; if the scrape returns `up=0`, "
            "TargetDown covers it."
        ),
    )
    for service in _S3_GATEWAY_SERVICES
]


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    purge_job = f'namespace="{namespace.NAME}",cronjob="{FILER_LOG_PURGE}"'
    PrometheusRule(
        chart,
        "seaweedfs-replication",
        metadata=ApiObjectMetadata(name="replication", namespace=namespace.NAME),
        spec=PrometheusRuleSpec(
            groups=[
                group(
                    "seaweedfs-maintenance",
                    [
                        Rule.record(
                            health_promql.VOLUME_SERVER_OOM_AGE_SECONDS_24H_RECORDING,
                            health_promql.VOLUME_SERVER_OOM_AGE_SECONDS_24H,
                        ),
                        # The CronJob keeps three failed Jobs even after a success. Count only
                        # terminal failures created since that success. A single run can take
                        # six hours, so elapsed time alone cannot identify two failed runs.
                        Rule.alert(
                            "SeaweedFSReplicationRepairFailed",
                            (_PROMQL_DIR / "repair-failures.promql").read_text(),
                            for_="5m",
                            labels={"severity": "warning"},
                            summary="SeaweedFS replication repair or balancing failed repeatedly",
                            description=(
                                "At least two scheduled replication-repair Jobs failed since the last success. "
                                "Check Job logs for volume copy or tail DNS timeouts (ducktape#25665), "
                                "then check replica placement separately. Balancing can fail after repair succeeds."
                            ),
                        ),
                        Rule.alert(
                            "SeaweedFSFilerLogPurgeOverdue",
                            # Allow a new CronJob its first scheduled run. A missing CronJob
                            # must still alert even when neither metric exists.
                            f"time() - (max(kube_cronjob_status_last_successful_time{{{purge_job}}}) "
                            f"or max(kube_cronjob_created{{{purge_job}}}) or vector(0)) > 36 * 3600",
                            for_="1h",
                            labels={"severity": "warning"},
                            summary="SeaweedFS filer log retention is overdue",
                            description=(
                                f"Check the {FILER_LOG_PURGE} AdminScript, CronJob and Job logs in {namespace.NAME}. "
                                "Verify filer connectivity and inspect /topics/.system/log before retrying. "
                                "See cluster/docs/runbooks/seaweedfs_filer_logs.md."
                            ),
                        ),
                    ],
                ),
                group(
                    "seaweedfs-volume-density",
                    [
                        # At most floor(bytes / MiB) replicas can each hold >= 1 MiB. Bound each
                        # pod separately so one full disk cannot mask tiny replicas on another.
                        Rule.record(
                            "seaweedfs:small_volume_replicas:lower_bound",
                            (_PROMQL_DIR / "sparse-replicas.promql").read_text(),
                        ),
                        # Replication 001 grows by six IDs (12 physical replicas) at a time.
                        Rule.alert(
                            "SeaweedFSSparseVolumes",
                            "seaweedfs:small_volume_replicas:lower_bound >= 36",
                            for_="1h",
                            labels={"severity": "warning"},
                            summary="SeaweedFS {{ $labels.collection }} has at least {{ $value }} replicas under 1 MiB",
                            description=(
                                "At least 36 tiny replicas persisted for an hour. Check volume.list "
                                "and volume-server outages before planning consolidation. Small replicas can contain "
                                "live data. See Storage workload and collector details."
                            ),
                        ),
                    ],
                ),
                group(
                    "seaweedfs-replication",
                    [
                        # SeaweedFS master does not self-heal under-replicated volumes. The operator's
                        # replication-repair AdminScript attempts hourly, copy-only repair; this alert
                        # still exposes stalled jobs, missing destination slots, and any excess or
                        # misplaced replicas, which the script deliberately does not delete.
                        #
                        # `SeaweedFS_master_replica_placement_mismatch` is a leader-only, per-volume
                        # gauge (labels: collection, id) = 1 when a volume's replica count/placement
                        # does not match its target (under- or over-replicated), else 0. Only the
                        # leader emits it, so `sum()` counts mismatched volumes cluster-wide.
                        Rule.alert(
                            "SeaweedFSReplicaPlacementMismatch",
                            "sum(SeaweedFS_master_replica_placement_mismatch) > 0",
                            for_="15m",
                            labels={"severity": "warning"},
                            summary="SeaweedFS has {{ $value }} volume(s) off their replica count",
                            description=(
                                "{{ $value }} SeaweedFS volume(s) have not matched their target replica "
                                "placement for 15m (replication 001 = 2 copies). The replication-repair "
                                "AdminScript attempts copy-only repair hourly; check its CronJob/Job status and "
                                "available volume slots if the mismatch persists. It never trims excess or "
                                "misplaced replicas, so review those deliberately. Suspend the AdminScript and "
                                "wait for any active Job before planned volume-server maintenance. For an "
                                "immediate manual repair, inspect `volume.list` and run "
                                "`volume.fix.replication -apply -doDelete=false` under `lock` from a master pod "
                                "(`weed shell` reads commands on stdin)."
                            ),
                        )
                    ],
                ),
                group(
                    "seaweedfs-volume-health",
                    [
                        Rule.alert(
                            "SeaweedFSMasterHeartbeatStreamErrorsHigh",
                            f"{health_promql.MASTER_HEARTBEAT_STREAM_ERRORS_5M} > 10",
                            for_="2m",
                            labels={"severity": "warning"},
                            summary="SeaweedFS master heartbeat stream errors are elevated",
                            description=(
                                "The SeaweedFS master heartbeat error counter increased by more than 10 in the "
                                "trailing 5 minutes for 2 minutes. This records heartbeat stream errors; it does "
                                "not prove that a volume server missed the master's 15-second timeout or left the "
                                "topology. Check the master and volume-server logs, heartbeat traffic, and replica "
                                "placement."
                            ),
                        ),
                        Rule.alert(
                            "SeaweedFSVolumeServerOOMKilled",
                            f"{health_promql.VOLUME_SERVER_OOM_AGE_SECONDS_24H_RECORDING} < 15 * 60",
                            labels={"severity": "warning"},
                            summary="SeaweedFS volume server {{ $labels.pod }} was OOMKilled recently",
                            description=(
                                "kube-state-metrics reports the latest volume-container termination for this pod "
                                "as OOMKilled within the past 15 minutes. Check previous pod logs, events, memory "
                                "usage and replica placement."
                            ),
                        ),
                    ],
                ),
            ]
        ),
    )
    PrometheusRule(
        chart,
        "seaweedfs-s3-gateway-alerts",
        metadata=ApiObjectMetadata(name="s3-gateway-alerts", namespace=namespace.NAME),
        spec=PrometheusRuleSpec(
            groups=[
                group("seaweedfs-s3-gateway", _S3_GATEWAY_REQUEST_ERRORS),
                group("seaweedfs-s3-gateway-latency", _S3_GATEWAY_LATENCY),
                group(
                    "seaweedfs-s3-gateway-metrics",
                    _S3_GATEWAY_TARGETS_MISSING + _S3_GATEWAY_TARGET_COUNT_LOW + _S3_GATEWAY_METRICS_MISSING,
                ),
            ]
        ),
    )
    return chart
