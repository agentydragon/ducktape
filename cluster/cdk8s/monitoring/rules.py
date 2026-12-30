"""The cluster-wide alert and recording PrometheusRules in the monitoring namespace."""

from __future__ import annotations

from textwrap import dedent

from cdk8s import ApiObjectMetadata, App, Chart
from prometheus_operator_prometheusrule_crds.com.coreos.monitoring import PrometheusRule, PrometheusRuleSpec
from python.runfiles import Runfiles

from cluster.cdk8s.monitoring import alloy_node_collectors
from cluster.cdk8s.monitoring.namespace import NAMESPACE
from cluster.cdk8s.monitoring.pod_nodes import NODE_EXPORTER_JOIN
from cluster.cdk8s.providers.prometheus_operator.prometheus_rule import Rule, group

NAME = "monitoring-rules"
_PROMQL_DIR = Runfiles.CreateOrRaise().root() / "ducktape/cluster/cdk8s/monitoring"

# TODO(https://github.com/agentydragon/ducktape/issues/17964): cover clients that
# are first observed with <=30 minutes remaining and low-volume clients.
_CLIENT_CERT_QUANTILE = (_PROMQL_DIR / "apiserver-client-certificate-quantile.promql").read_text().strip()
_CLIENT_CERTIFICATE_EXPIRY = [
    Rule.alert(
        "KubeClientCertificateExpiration",
        f"{_CLIENT_CERT_QUANTILE} < {threshold} "
        'and on (job, cluster, instance) apiserver_client_certificate_expiration_seconds_count{job="apiserver"} > 0',
        for_="5m",
        labels={"severity": severity},
        summary="Client certificate is about to expire.",
        description=(
            f"The first percentile of API client certificate remaining lifetimes is below {duration}. "
            "Observations with 30 minutes or less remaining are excluded."
        ),
        annotations={
            "runbook_url": "https://runbooks.prometheus-operator.dev/runbooks/kubernetes/kubeclientcertificateexpiration"
        },
    )
    for severity, threshold, duration in (("warning", 604800, "7 days"), ("critical", 86400, "24 hours"))
]

_WATCH = "agentplane_notification_provider_watch_ready"
_PROVIDER_JOBS = (("github", "github-observer"), ("actions", "actions"))
_PROVIDER_ALERTS = [
    *[
        Rule.alert(
            "AgentplaneNotificationProviderUnavailable",
            f'max({_WATCH}{{provider="{provider}",job="agentplane/{job}"}}) == 0',
            for_="5m",
            labels={"severity": "warning", "provider": provider},
            summary=f"No ready {provider} subscription watch",
            description="No provider replica reports a complete Dispatcher snapshot. Check replicas and Dispatcher connectivity.",
        )
        for provider, job in _PROVIDER_JOBS
    ],
    *[
        Rule.alert(
            "AgentplaneNotificationProviderTelemetryMissing",
            f'absent({_WATCH}{{provider="{provider}",job="agentplane/{job}"}})',
            for_="5m",
            labels={"severity": "warning", "provider": provider},
            summary=f"Missing {provider} subscription watch metrics",
            description="No readiness samples from any replica. Check the provider deployment, OTLP export and metrics ingestion.",
        )
        for provider, job in _PROVIDER_JOBS
    ],
    Rule.alert(
        "AgentplaneNotificationDecisionStalled",
        'max by (provider) (agentplane_notification_provider_oldest_pending_seconds{job=~"agentplane/(actions|github-observer)"} '
        f"and ({_WATCH} == 1)) > 300",
        for_="5m",
        labels={"severity": "warning"},
        summary="Subscription decisions stalled for {{ $labels.provider }}",
        description="A ready watch has reported decisions older than five minutes for five minutes. Check reconciliation retries and Dispatcher receipts.",
    ),
]

_CONTROL_PLANE_IO = [
    # Worker nodes have no explicit `worker` role label. Include every node exporter
    # /var filesystem here and keep control-plane-only consumers filtered below.
    Rule.record(
        "cluster:talos_system_disk_device_info", (_PROMQL_DIR / "talos-system-disk-device-info.promql").read_text()
    ),
    Rule.alert(
        "ControlPlaneSystemDiskBusy",
        (_PROMQL_DIR / "control-plane-system-disk-busy-warning.promql").read_text(),
        for_="15m",
        labels={"severity": "warning"},
        summary="Control-plane system disk {{ $labels.device_path }} is busy on {{ $labels.node }}",
        description=(
            "Device {{ $labels.device_path }} backing Talos /var on control-plane node {{ $labels.node }} has been "
            "busy for more than 50% of wall time over 15 minutes. Talos EPHEMERAL and etcd use this system disk."
        ),
    ),
    Rule.alert(
        "WorkerSystemDiskBusy",
        (_PROMQL_DIR / "worker-system-disk-busy-warning.promql").read_text(),
        for_="15m",
        labels={"severity": "warning"},
        summary="Worker system disk {{ $labels.device_path }} is heavily used on {{ $labels.node }}",
        description=(
            "Device {{ $labels.device_path }} backing Talos /var on worker node {{ $labels.node }} has been busy for "
            "more than 80% of wall time over 15 minutes, measured over rolling 10-minute windows. Sustained system "
            "disk use can delay kubelet image and container operations."
        ),
    ),
    Rule.alert(
        "ControlPlanePodSystemDiskWriterHigh",
        (_PROMQL_DIR / "control-plane-pod-system-disk-writer-high-warning.promql").read_text(),
        for_="10m",
        labels={"severity": "warning"},
        summary="Pod {{ $labels.namespace }}/{{ $labels.pod }} is writing heavily to {{ $labels.device_path }}",
        description=(
            "Pod {{ $labels.namespace }}/{{ $labels.pod }} on {{ $labels.node }} is writing "
            "{{ $value | humanize1024 }}B/s to {{ $labels.device_path }}, the device backing Talos /var, for more "
            "than 10 minutes, which can contend with etcd."
        ),
    ),
    # Both tiers share one alertname and are separated by severity alone. The cluster's stock
    # inhibit rule is `source severity=critical, target severity=~warning|info, equal:
    # [namespace, alertname]` -- distinct names (…High/…Critical) never satisfy that `equal`,
    # so critical could not suppress warning and a single slow apiserver notified twice.
    # Keep these two `alert:` values identical or the suppression silently stops working.
    #
    # These series carry no `namespace` (the expr aggregates `by (instance, le)`), so the
    # `equal` matches on absent-equals-absent. That also means the suppression is cluster-wide
    # rather than per-instance: while any apiserver is critical, the warning is suppressed for
    # all of them. Accepted — a critical here already means you're looking at the whole control
    # plane, and `instance` cannot be added to `equal` without diverging from the stock rule.
    Rule.alert(
        "ControlPlaneLeasePutLatency",
        (_PROMQL_DIR / "control-plane-lease-put-latency-warning.promql").read_text(),
        for_="10m",
        labels={"severity": "warning"},
        summary="Apiserver lease PUT latency is high on {{ $labels.instance }}",
        description=(
            "p99 apiserver lease PUT latency on {{ $labels.instance }} has exceeded 500ms for 10 minutes. This is an "
            "early signal for leader-election and node-lease write path contention."
        ),
    ),
    Rule.alert(
        "ControlPlaneLeasePutLatency",
        (_PROMQL_DIR / "control-plane-lease-put-latency-critical.promql").read_text(),
        for_="5m",
        labels={"severity": "critical"},
        summary="Apiserver lease PUT latency is critical on {{ $labels.instance }}",
        description=(
            "p99 apiserver lease PUT latency on {{ $labels.instance }} has exceeded 2s for 5 minutes. Leader election "
            "and node heartbeats may time out."
        ),
    ),
]

_KUBELET_RUNTIME = [
    Rule.alert(
        "KubeletRuntimeOperationErrors",
        (_PROMQL_DIR / "kubelet-runtime-operation-errors-warning.promql").read_text(),
        for_="5m",
        labels={"severity": "warning"},
        summary="Kubelet {{ $labels.operation_type }} failures are recurring on {{ $labels.node }}",
        description=(
            "Kubelet on {{ $labels.node }} recorded at least 20 additional {{ $labels.operation_type }} runtime "
            "operation failures in the last 15 minutes. Check kubelet and container runtime logs; retries can hide "
            "failed pod or container operations.\n"
        ),
    )
]

_CROSSPLANE = [
    Rule.alert(
        "CrossplaneReconciliationStalled",
        (_PROMQL_DIR / "crossplane-reconciliation-stalled.promql").read_text(),
        for_="15m",
        labels={"severity": "warning"},
        summary="Crossplane has not synced {{ $labels.customresource_kind }} {{ $labels.namespace }}/{{ $labels.name }}",
        description="Check the resource's Synced condition and provider logs. The desired generation has not reconciled successfully for 15 minutes.",
    )
]

_EXTERNAL_SECRETS = [
    Rule.alert(
        "ExternalSecretNotReady",
        'externalsecret_status_condition{condition="Ready",status="False"} == 1',
        for_="10m",
        labels={"severity": "warning"},
        summary="ExternalSecret {{ $labels.namespace }}/{{ $labels.name }} is not Ready",
        description=(
            "ExternalSecret {{ $labels.namespace }}/{{ $labels.name }} has reported Ready=False for more than 10 "
            "minutes. For Kubernetes-provider mirrors, this usually means the source Secret/key is missing or "
            "unreadable.\n"
        ),
    ),
    Rule.alert(
        "ClusterExternalSecretNotReady",
        'clusterexternalsecret_status_condition{condition="Ready",status="False"} == 1',
        for_="10m",
        labels={"severity": "warning"},
        summary="ClusterExternalSecret {{ $labels.name }} is not Ready",
        description=(
            "ClusterExternalSecret {{ $labels.name }} has reported Ready=False for more than 10 minutes. Check failed "
            "namespaces and generated ExternalSecret children.\n"
        ),
    ),
    Rule.alert(
        "ExternalSecretsControllerBacklogged",
        (_PROMQL_DIR / "external-secrets-controller-backlogged-warning.promql").read_text(),
        for_="15m",
        labels={"severity": "warning"},
        summary="External Secrets {{ $labels.controller }} controller is saturated with queued work",
        description=(
            "External Secrets {{ $labels.controller }} has queued work while all workers are busy for more than 15 "
            "minutes. Short-refresh mirrors may stop propagating source Secret updates even while Ready=True remains "
            "stale.\n"
        ),
    ),
    Rule.alert(
        "ExternalSecretsControllerLongRunningWorker",
        'workqueue_longest_running_processor_seconds{controller=~"externalsecret|clusterexternalsecret|secretstore|clustersecretstore"} > 120',
        for_="5m",
        labels={"severity": "warning"},
        summary=(
            "External Secrets {{ $labels.controller }} worker has been running for {{ $value | humanizeDuration }}"
        ),
        description=(
            "A single External Secrets {{ $labels.controller }} worker has been processing one item for more than two "
            "minutes. With low concurrency, this can starve unrelated mirrors and leave target Secrets stale.\n"
        ),
    ),
]

_FLUX = [
    # Suspension leaves an existing `Ready=False` condition in place. Before this
    # exclusion, 13/18 firing `FluxKustomizationNotReady` alerts came from suspended
    # services, exhausting ntfy's quota in the 2026-08-05 outage.
    # `unless` matches label sets, not values: require `== 1`. Unset suspend has no
    # series; explicit `suspend: false` yields 0 and must not suppress a broken service.
    *(
        Rule.alert(
            f"Flux{kind}NotReady",
            (
                f'kube_customresource_flux_{kind.lower()}_ready{{status!="True"}} == 1\n'
                f"unless on (namespace, name) (kube_customresource_flux_{kind.lower()}_suspended == 1)\n"
            ),
            for_="15m",
            labels={"severity": "warning"},
            summary=f"Flux {kind} " + "{{ $labels.namespace }}/{{ $labels.name }} is not Ready",
            description=(
                f"Flux {kind} "
                "{{ $labels.namespace }}/{{ $labels.name }} has reported Ready={{ $labels.status }} "
                "for more than 15 minutes."
            ),
        )
        for kind in ("Kustomization", "HelmRelease", "GitRepository")
    ),
    Rule.alert(
        "FluxMainGitRepositoryArtifactLarge",
        'kube_customresource_flux_gitrepository_artifact_size_bytes{namespace="flux-system",name="flux-system"} > 16777216',
        for_="30m",
        labels={"severity": "warning"},
        summary="Flux main GitRepository artifact is large",
        description=(
            "GitRepository flux-system/flux-system artifact is {{ $value | humanize1024 }}B, increasing source "
            "unpack/write pressure for every dependent Kustomization."
        ),
    ),
]

# Alerts on the GitHub GraphQL bucket, read from real response headers by
# `github-graphql-rate-exporter` (REST `/rate_limit` reports this bucket as
# permanently full, so it cannot be used for this).
#
# The burn-rate alert is the one that matters. The account's GraphQL consumption
# is intermittent and unattributed, and every diagnostic for it needs the burn to
# be *happening* — once the hour resets, there is nothing left to observe but a
# counter. Firing on rate rather than on exhaustion is what makes the window
# actionable instead of forensic.
_GITHUB_QUOTA = [
    Rule.alert(
        "GitHubGraphQLQuotaBurnRateHigh",
        # 5000 points/hour is 1.389/s; `used` resets hourly, and `deriv` on the
        # reset goes sharply negative rather than spiking, so it does not fire.
        "deriv(github_graphql_rate_used[5m]) > 1.4",
        for_="2m",
        labels={"severity": "warning"},
        summary="GitHub GraphQL points for {{ $labels.github_account }} burning at {{ $value | humanize }}/s",
        description=(
            "Sustained above the 5000/hour budget, so this hour's bucket will exhaust before it resets. Attribution "
            "is only possible while this is firing: sample the bucket at 5s resolution to get the shape, and check "
            "pod flow metrics against the same window. Check Claude Desktop too: on 2026-09-05 (#5213), blocking its "
            "`claude.ai/v1/code/github/batch-branch-status` polling stopped the burn until it was unblocked. Claude's "
            "backend spends that quota, so no local request to `api.github.com` shows it.\n"
        ),
    ),
    Rule.alert(
        "GitHubGraphQLQuotaExhausted",
        # Latch a sampled zero across the hourly reset and Alertmanager's 30s
        # group_wait. Aggregate replacement/overlapping targets by account.
        # A zero entirely between the unchanged 1m scrapes is not observable.
        "min by (github_account) (min_over_time(github_graphql_rate_remaining[5m])) == 0",
        labels={"severity": "warning"},
        summary="GitHub GraphQL quota for {{ $labels.github_account }} was exhausted in the last 5 minutes",
        description=(
            "A retained observation reported zero remaining points. Ordinary GraphQL operations can fail until reset; "
            "rate-only probes may still work, and HTTP status varies. This alert remains active briefly after reset. "
            "Exhaustion entirely between the one-minute scrapes cannot be detected. REST `/rate_limit` can disagree "
            "with this bucket.\n"
        ),
    ),
    Rule.alert(
        "GitHubGraphQLQuotaObservationsMissing",
        # up has no github_account label. Keep the two expected account/job
        # mappings explicit so disappearance of discovery itself is detected.
        # TargetDown owns explicit scrape failures (including upstream fetch
        # errors, which the exporter exposes as HTTP 502). Only suppress when
        # ALL current targets are down: a failed old pod must not hide a healthy
        # replacement that returns no quota gauge.
        (_PROMQL_DIR / "github-graphql-quota-observations-missing-warning.promql").read_text(),
        labels={"severity": "warning"},
        summary="GitHub GraphQL quota observations for {{ $labels.github_account }} are missing",
        description=(
            "No remaining-quota sample has been retained for five minutes. Check discovery, Alloy collection/remote "
            "write, and the exporter for this account. Missing observations cannot establish that quota stayed "
            "nonzero. Explicitly failed scrapes are covered separately by TargetDown after ten minutes.\n"
        ),
    ),
]

# Flux deploys from the rendered branch, so a render that never arrives stops deploys
# without any Flux object failing (cluster/rendered/README.md § Lag).
_RENDERED_BRANCH = [
    Rule.alert(
        "RenderedBranchStale",
        # A deploy takes about 3 minutes, and about 6 behind a burst of merges, where
        # only the newest pending render runs.
        "max by (repository, source_branch, rendered_branch) (rendered_branch_lag_seconds) > 15 * 60",
        for_="5m",
        labels={"severity": "warning"},
        summary=(
            "{{ $labels.rendered_branch }} is {{ $value | humanizeDuration }} behind {{ $labels.source_branch }}"
        ),
        description=(
            "The oldest {{ $labels.source_branch }} commit has had no render for that long, so nothing merged since "
            "is deployed. Check the newest `Rendered manifests` run on {{ $labels.source_branch }}: a failed render, "
            "a publisher that stopped on a hand edit of {{ $labels.rendered_branch }}, or a run that never started. "
            "A commit that skipped CI stays unrendered until the next push.\n"
        ),
    ),
    Rule.alert(
        "RenderedBranchLagMissing",
        # The exporter answers 502 when GitHub fails or no recent rendered commit names a
        # source, so a missing sample covers a dead exporter and a branch it cannot read.
        "absent_over_time(rendered_branch_lag_seconds[15m])",
        labels={"severity": "warning"},
        summary="No rendered-branch lag sample for 15 minutes",
        description=(
            "`RenderedBranchStale` cannot fire without it. Check the `rendered-branch-lag-exporter` Deployment in "
            "`monitoring` and its logs; it fails a scrape when GitHub refuses it or when none of the newest commits "
            "on the rendered branch carries a `Rendered-From` trailer.\n"
        ),
    ),
]

_GROCY_MCP = [
    Rule.alert(
        "GrocyMcpNoTools",
        'grocy_mcp_tools{namespace=~"grocy-.+"} == 0',
        for_="5m",
        labels={"severity": "warning"},
        summary="Grocy MCP {{ $labels.namespace }}/{{ $labels.pod }} is advertising zero tools",
        description=(
            "The Grocy MCP server is reachable on its metrics port, but its local FastMCP registry reports zero "
            "advertised tools. Clients can authenticate successfully and still see an empty tool list. Check the pod "
            "logs for OpenAPI generation, TOOL_OVERRIDES, or batch tool registration failures.\n"
        ),
    )
]

_IO_PRESSURE = [
    # PSI `full` (every non-idle task stalled at once), not `some`: one I/O-bound job keeps `some` high while
    # the rest of the node runs fine.
    Rule.alert(
        "NodeIOPressure",
        (_PROMQL_DIR / "node-io-pressure-warning.promql").read_text(),
        for_="1h",
        labels={"severity": "warning"},
        summary="{{ $labels.node }} is stalled on disk I/O",
        description=(
            "All non-idle tasks on {{ $labels.node }} were stalled on I/O at once for "
            "{{ $value | humanizePercentage }} of the time, sustained for an hour. Image pulls and Pod starts there "
            "slow down with it. container_pressure_io_stalled_seconds_total on that node shows who is waiting; "
            "ContainerPageCacheThrash names the container when the reads are its own evicted files."
        ),
    ),
    # Major faults are the discriminator: a container reading files with read() stalls on I/O too but takes
    # none.
    Rule.alert(
        "ContainerPageCacheThrash",
        (_PROMQL_DIR / "container-page-cache-thrash-warning.promql").read_text(),
        for_="15m",
        labels={"severity": "warning"},
        summary="{{ $labels.namespace }}/{{ $labels.pod }} {{ $labels.container }} is thrashing its page cache",
        description=(
            "Container {{ $labels.container }} of {{ $labels.namespace }}/{{ $labels.pod }} on {{ $labels.node }} "
            "is stalled on I/O {{ $value | humanizePercentage }} of the time while taking more than 5 major page "
            "faults/s: the kernel keeps evicting its mapped files, usually its own binary, and it reads them back "
            "from disk. It stays Ready and is never OOM-killed; the node's disk saturates instead. Raise its memory "
            "limit above heap plus mapped files (cluster/docs/lessons_learned/2026_09_07_eso_memory_limit_thrash.md)."
        ),
    ),
]

_MCP_AUTH = [
    # Even transient 503 refresh failures may leave the claude.ai connector needing
    # manual reconnect; see cluster/debug/2026_06_claude_ai_connector_deauth.md.
    Rule.alert(
        "McpUpstreamTokenRefreshFailed",
        "increase(mcp_auth_upstream_refresh_failures_total[1h]) > 0",
        labels={"severity": "warning"},
        summary=(
            "MCP server {{ $labels.namespace }}/{{ $labels.pod }} failed a token refresh (outcome: "
            "{{ $labels.outcome }})"
        ),
        description=(
            '{{ $value | printf "%.0f" }} token refresh failure(s) in the last hour on '
            "{{ $labels.namespace }}/{{ $labels.pod }} (outcome={{ $labels.outcome }}). outcome=transient means "
            "Authentik was unreachable/5xx (client got 503 and may recover on its own); outcome=oauth means Authentik "
            "genuinely rejected a grant — the claude.ai connector is likely dead until manually reconnected; "
            "outcome=storage means the MCP server could not persist OAuth state to its local store such as Valkey "
            "(client got 503 and may retry). Check Settings → Connectors in claude.ai, authentik-server health, and "
            "the MCP namespace's state-store pods.\n"
        ),
    )
]

# Source of the `RoamingNodeOffline` inhibition in `stack.py`: while the roaming node
# controller marks a laptop out of service, every alert carrying its `node` label is
# inhibited, so stock node and kubelet rules need no fork. The taint lands 5 minutes
# after the kubelet goes silent, inside those rules' 15m `for`. A roaming node that is
# online, or offline without the taint, alerts like any node.
_ROAMING_NODE = [
    Rule.alert(
        "RoamingNodeOffline",
        dedent("""\
            max by (node) (kube_node_spec_taint{job="kube-state-metrics",key="node.kubernetes.io/out-of-service"} == 1)
            and on (node)
            max by (node) (kube_node_spec_taint{job="kube-state-metrics",key="node-role.kubernetes.io/roaming"} == 1)
        """).strip(),
        labels={"severity": "none"},
        summary="Roaming node {{ $labels.node }} is offline",
        description="Inhibits alerts about {{ $labels.node }} while it is marked out of service.",
    )
]

# Physical disk attribution for the cluster-disk-usage dashboard: which component holds how many bytes on
# each scraped filesystem, keyed by (node, device). Component bytes are what the component itself reports
# (SeaweedFS volume files, ClickHouse MergeTree parts, Postgres database files, kubelet volume stats), so
# `disk_usage:unattributed_bytes` is everything else on the filesystem: container images, emptyDirs, logs,
# etcd, node-local PVCs whose owner exports no size, and collector skew.
_FILESYSTEMS = 'fstype=~"ext4|xfs",device!="",device!~"/dev/drbd.*"'


def _filesystem_bytes(metric: str) -> str:
    return f"max by (node, device) ({metric}{{{_FILESYSTEMS}}} * {NODE_EXPORTER_JOIN})"


_DISK_USAGE = [
    Rule.record(
        "disk_usage:mount:info",
        f"group by (node, device, mountpoint) (node_filesystem_size_bytes{{{_FILESYSTEMS}}} * {NODE_EXPORTER_JOIN})",
    ),
    Rule.record("disk_usage:filesystem_size_bytes", _filesystem_bytes("node_filesystem_size_bytes")),
    # Free counts root-reserved blocks (ext4 reserves 5% by default); avail does not. Used is size - free.
    Rule.record("disk_usage:filesystem_free_bytes", _filesystem_bytes("node_filesystem_free_bytes")),
    Rule.record("disk_usage:filesystem_avail_bytes", _filesystem_bytes("node_filesystem_avail_bytes")),
    # `media` from the kernel's rotational flag on the filesystem's whole disk. Virtual disks report
    # rotational=1 whatever backs them on the hypervisor, so they are `virtual` instead.
    Rule.record(
        "disk_usage:filesystem:info",
        dedent(
            f"""\
            max by (node, device, media) (
              label_replace(
                group by (node, device) (disk_usage:mount:info),
                "disk", "$1", "device", "/dev/(nvme[0-9]+n[0-9]+|mmcblk[0-9]+|[a-z]+)(p?[0-9]+)?"
              )
              * on (node, disk) group_left (media)
                max by (node, disk, media) (
                  label_replace(label_replace(label_replace(label_replace(label_replace(
                    node_disk_info * {NODE_EXPORTER_JOIN},
                    "disk", "$1", "device", "(.+)"),
                    "media", "HDD", "rotational", "1"),
                    "media", "SSD", "rotational", "0"),
                    "media", "virtual", "model", "QEMU_.*"),
                    "media", "virtual", "device", "vd[a-z]+")
                )
              or on (node, device)
              label_replace(group by (node, device) (disk_usage:mount:info), "media", "unknown", "", "")
            )
            """
        ),
    ),
    # The host path behind each pod's PVC: `host_path` for local-path-provisioner volumes, `local_path`
    # for static local PVs. CSI volumes have neither and drop out.
    Rule.record("disk_usage:pvc_path:info", (_PROMQL_DIR / "disk-usage-pvc-path-info.promql").read_text()),
    # Longest mountpoint prefix of the PVC path wins; mountpoints deeper than three components are not
    # matched and fall through to a shorter enclosing mount.
    Rule.record("disk_usage:pvc_filesystem:info", (_PROMQL_DIR / "disk-usage-pvc-filesystem-info.promql").read_text()),
    # Workload-scoped pod-to-PVC joins avoid duplicate matches from unrelated pods; Seaweed volume-server
    # replicas are separate physical copies and are counted once on each backing filesystem.
    Rule.record(
        "disk_usage:seaweedfs_volume_server_used_bytes",
        (_PROMQL_DIR / "seaweedfs-disk-usage.promql").read_text(),
        labels={"category": "SeaweedFS"},
    ),
    Rule.record(
        "disk_usage:seaweedfs_deleted_volume_server_used_bytes",
        (_PROMQL_DIR / "seaweedfs-deleted-disk-usage.promql").read_text(),
        labels={"category": "SeaweedFS deleted, awaiting vacuum", "component": "SeaweedFS deleted, awaiting vacuum"},
    ),
    # MergeTree parts only. ClickHouse's DiskUsed is the whole filesystem's used bytes, shared
    # with everything else on the disk.
    Rule.record(
        "disk_usage:clickhouse_merge_tree_used_bytes",
        (_PROMQL_DIR / "clickhouse-disk-usage.promql").read_text(),
        labels={"category": "ClickHouse", "component": "ClickHouse"},
    ),
    # Database files on each instance's PGDATA volume; WAL and other PostgreSQL files are not counted.
    Rule.record(
        "disk_usage:cnpg_database_used_bytes",
        (_PROMQL_DIR / "postgres-disk-usage.promql").read_text(),
        labels={"category": "Postgres (CNPG)"},
    ),
    Rule.record(
        "disk_usage:application_used_bytes", (_PROMQL_DIR / "disk-usage-application-used-bytes.promql").read_text()
    ),
    # The filesystem total and application detail overlap. Use kubelet only as a fallback for a PVC
    # without application attribution; otherwise adding CSI joins would count its bytes twice.
    Rule.record(
        "disk_usage:kubelet_pvc_fallback_used_bytes",
        (_PROMQL_DIR / "pvc-disk-usage.promql").read_text(),
        labels={"category": "Kubelet-measured PVCs"},
    ),
    Rule.record(
        "disk_usage:component_used_bytes", (_PROMQL_DIR / "disk-usage-component-used-bytes.promql").read_text()
    ),
    Rule.record("disk_usage:unattributed_bytes", (_PROMQL_DIR / "disk-usage-unattributed-bytes.promql").read_text()),
]

# Piraeus copies belong to storage nodes, regardless of where a PVC is mounted. Native LINSTOR
# allocation, thin-pool physical use, and kubelet filesystem use are separate measurements. In
# particular, a DRBD mount must never become another physical disk in the filesystem totals above.
_PIRAEUS = [
    Rule.record(
        "disk_usage:pool_capacity_bytes",
        'max by (node, storage_pool) (linstor_storage_pool_capacity_total_bytes{driver="LVM_THIN"} > 0)',
    ),
    Rule.record(
        "disk_usage:pool_free_bytes",
        'max by (node, storage_pool) (linstor_storage_pool_capacity_free_bytes{driver="LVM_THIN"} >= 0)',
    ),
    Rule.record("disk_usage:pool_used_bytes", "disk_usage:pool_capacity_bytes - disk_usage:pool_free_bytes"),
    Rule.record(
        "disk_usage:volume_definition_size_bytes", (_PROMQL_DIR / "piraeus-volume-definition-size.promql").read_text()
    ),
    # PV claim references survive release; retain their resource/PV identity and phase rather than
    # silently attributing an old retained resource to a newly created PVC with the same name.
    Rule.record("disk_usage:piraeus_volume:info", (_PROMQL_DIR / "piraeus-volume-info.promql").read_text()),
    Rule.record(
        "disk_usage:diskful_volume:info", (_PROMQL_DIR / "piraeus-diskful-volume-state-info.promql").read_text()
    ),
    Rule.record("disk_usage:volume:info", (_PROMQL_DIR / "piraeus-diskful-volume-info.promql").read_text()),
    Rule.record("disk_usage:volume_allocated_bytes", (_PROMQL_DIR / "piraeus-volume-allocated.promql").read_text()),
    Rule.record("disk_usage:volume_capacity_bytes", (_PROMQL_DIR / "piraeus-volume-capacity.promql").read_text()),
    Rule.record(
        "disk_usage:pool_committed_bytes",
        "sum by (node, storage_pool) (disk_usage:volume_capacity_bytes)\n"
        "or on (node, storage_pool) (\n"
        "  (0 * disk_usage:pool_capacity_bytes) unless on (node, storage_pool) disk_usage:volume:info\n)",
    ),
    Rule.record(
        "disk_usage:pvc_used_bytes", "max by (namespace, persistentvolumeclaim, node) (kubelet_volume_stats_used_bytes)"
    ),
    Rule.alert(
        "PiraeusPoolExhaustionPredicted",
        "(predict_linear(disk_usage:pool_free_bytes[6h], 24 * 3600) < 0)\n"
        "and (disk_usage:pool_free_bytes / disk_usage:pool_capacity_bytes < 0.25)\n"
        "and (count_over_time(disk_usage:pool_free_bytes[6h]) >= 100)\n"
        "and (disk_usage:pool_free_bytes offset 6h)",
        for_="1h",
        labels={"severity": "warning"},
        summary="Piraeus pool {{ $labels.node }}/{{ $labels.storage_pool }} may fill within 24 hours",
        description=(
            "The pool has less than 25% physical free space and its six-hour linear trend predicts "
            "exhaustion within 24 hours. Check actual free space, recent migrations, snapshots and "
            "growth before acting. PVC commitments may exceed physical capacity by design."
        ),
    ),
]

_ROAMING_NODE_WORKLOAD = [
    # Keep this in an existing group: a full tenant rejects new groups.
    Rule.alert(
        "AlloyRuleSyncFailing",
        'sum(increase(mimir_rules_events_failed_total{job="alloy",type="sync-mimir"}[10m])) > 0',
        for_="15m",
        labels={"severity": "warning"},
        summary="Alloy repeatedly failed to synchronize rules to Mimir",
        description="PrometheusRules may be missing from the ruler. Check Alloy mimir.rules.kubernetes errors and Mimir tenant limits.",
    ),
    Rule.alert(
        "AlloyNodeUnavailable",
        dedent(f"""\
            max by (node) (kube_node_status_condition{{condition="Ready",status="true"}} == 1)
            unless on (node)
            max by (node) (
              kube_pod_info{{namespace="{NAMESPACE}",created_by_kind="DaemonSet",created_by_name=~"{alloy_node_collectors.NAMES_PATTERN}"}}
              * on (namespace, pod) group_left
                max by (namespace, pod) (kube_pod_status_ready{{namespace="{NAMESPACE}",condition="true"}} == 1)
              * on (namespace, pod) group_left
                max by (namespace, pod) (up{{namespace="{NAMESPACE}",service=~"{alloy_node_collectors.NAMES_PATTERN}"}} == 1)
            )
        """).strip(),
        for_="10m",
        labels={"severity": "warning"},
        summary="Node-local Alloy is unavailable on {{ $labels.node }}",
        description=(
            "This Ready node has no Ready node-local Alloy pod (alloy-talos or alloy-nixos) successfully "
            "scraping and forwarding its own metrics. "
            "Offline nodes are excluded."
        ),
    ),
]


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    for name, groups in (
        ("agentplane-notification-alerts", [group("agentplane-notifications", _PROVIDER_ALERTS)]),
        ("client-certificate-expiry-alerts", [group("client-certificate-expiry", _CLIENT_CERTIFICATE_EXPIRY)]),
        (
            "control-plane-io-alerts",
            [group("control-plane-io", _CONTROL_PLANE_IO), group("kubelet-runtime", _KUBELET_RUNTIME)],
        ),
        ("disk-usage-rules", [group("disk-usage", _DISK_USAGE), group("piraeus-storage", _PIRAEUS)]),
        ("crossplane-alerts", [group("crossplane", _CROSSPLANE)]),
        ("external-secrets-alerts", [group("external-secrets", _EXTERNAL_SECRETS)]),
        ("flux-alerts", [group("flux", _FLUX)]),
        ("github-quota-alerts", [group("github-quota", _GITHUB_QUOTA)]),
        ("grocy-mcp-alerts", [group("grocy-mcp", _GROCY_MCP)]),
        ("io-pressure-alerts", [group("io-pressure", _IO_PRESSURE)]),
        ("mcp-auth-alerts", [group("mcp-auth", _MCP_AUTH)]),
        ("rendered-branch-alerts", [group("rendered-branch", _RENDERED_BRANCH)]),
        (
            "roaming-node-alerts",
            [
                group("roaming-node-alerts", _ROAMING_NODE),
                group("roaming-node-workload-alerts", _ROAMING_NODE_WORKLOAD),
            ],
        ),
    ):
        PrometheusRule(
            chart,
            name,
            metadata=ApiObjectMetadata(name=name, namespace=NAMESPACE),
            spec=PrometheusRuleSpec(groups=groups),
        )
    return chart
