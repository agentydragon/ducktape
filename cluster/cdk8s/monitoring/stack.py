"""kube-prometheus-stack's Operator, Alertmanager, node-exporter and kube-state-metrics.

Alloy collects metrics; Mimir stores them and evaluates the alerting/recording rules.
"""

from __future__ import annotations

from cdk8s import App, Chart, JsonPatch
from flux_helm.io.fluxcd.toolkit.helm import (
    HelmReleaseSpecInstall,
    HelmReleaseSpecInstallCrds,
    HelmReleaseSpecInstallRemediation,
    HelmReleaseSpecUpgrade,
    HelmReleaseSpecUpgradeCrds,
    HelmReleaseSpecUpgradeRemediation,
)
from flux_kustomize.io.fluxcd.toolkit.kustomize import KustomizationSpecHealthChecks

from cluster.cdk8s import goldilocks, node_scheduling, piraeus_storage
from cluster.cdk8s.api_resource import custom_resource
from cluster.cdk8s.flux import Kustomization, RenderedDirectory, flux_kustomization, flux_kustomization_depends_on_many
from cluster.cdk8s.helm import ChartPin, helm_release, https_helm_repository
from cluster.cdk8s.manifest_roots import HAND_WRITTEN_ROOT
from cluster.cdk8s.monitoring.namespace import NAMESPACE
from cluster.cdk8s.ntfy import app as ntfy

NAME = "monitoring-stack"
OUTPUT_DIR = f"{HAND_WRITTEN_ROOT}/monitoring"
GRAFANA_ADMIN_PASSWORD_FILE = "cluster/cdk8s/monitoring/grafana-admin-password.sops.yaml"
_HELM_REPOSITORY = "prometheus-community"

# The flag replaces node-exporter's list instead of adding to it. The first lines are the
# v1.13.1 default (`node_exporter --help`); the last adds IP discards and reassembly.
_NETSTAT_FIELDS = (
    "^(.*_(InErrors|InErrs)|Ip_Forwarding|Ip(6|Ext)_(InOctets|OutOctets)|Icmp6?_(InMsgs|OutMsgs)"
    "|TcpExt_(Listen.*|Syncookies.*|TCPSynRetrans|TCPTimeouts|TCPOFOQueue|TCPRcvQDrop)"
    "|Tcp_(ActiveOpens|InSegs|OutSegs|OutRsts|PassiveOpens|RetransSegs|CurrEstab)"
    "|Udp6?_(InDatagrams|OutDatagrams|NoPorts|RcvbufErrors|SndbufErrors)"
    "|Ip_(InDiscards|OutDiscards|ReasmFails|ReasmReqds))$"
)


# Only namespaced managed resources from the in-repo providers. Keep the
# metric definitions and list/watch grants in lockstep; no core Secret access.
_MANAGED_RESOURCES = (
    ("attic.m.allegedly.works", "Cache", "caches"),
    ("buildbuddy.m.allegedly.works", "APIKey", "apikeys"),
    ("buildbuddy.m.allegedly.works", "Secret", "secrets"),
    ("homeassistant.m.allegedly.works", "Installation", "installations"),
    ("homeassistant.m.allegedly.works", "User", "users"),
    ("homeassistant.m.allegedly.works", "LongLivedAccessToken", "longlivedaccesstokens"),
    ("agentplane.m.allegedly.works", "Identity", "identities"),
    ("agentplane.m.allegedly.works", "PolicySet", "policysets"),
    ("agentplane.m.allegedly.works", "PolicyBinding", "policybindings"),
    ("agentplane.m.allegedly.works", "StandingWorkloadRegistration", "standingworkloadregistrations"),
    ("agentplane.m.allegedly.works", "EgressCredential", "egresscredentials"),
)


def _managed_state_metrics(group: str, kind: str) -> dict[str, object]:
    return {
        "groupVersionKind": {"group": group, "version": "v1alpha1", "kind": kind},
        "labelsFromPath": {
            "namespace": ["metadata", "namespace"],
            "name": ["metadata", "name"],
            "paused": ["metadata", "annotations", "crossplane.io/paused"],
        },
        "metrics": [
            {
                "name": "crossplane_generation",
                "help": "Desired generation of a Crossplane managed resource.",
                "each": {"type": "Gauge", "gauge": {"path": ["metadata", "generation"]}},
            },
            {
                "name": "crossplane_synced_generation",
                "help": "Generation reported in the Crossplane Synced condition.",
                "each": {
                    "type": "Gauge",
                    "gauge": {
                        "path": ["status", "conditions", "[type=Synced]"],
                        "labelsFromPath": {"status": ["status"]},
                        "valueFrom": ["observedGeneration"],
                    },
                },
            },
        ],
    }


def _flux_state_metrics(
    group: str, version: str, kind: str, prefix: str, *extra_metrics: dict[str, object]
) -> dict[str, object]:
    """kube-state-metrics custom-resource-state metrics for one Flux kind: its Ready
    condition and `spec.suspend`."""
    return {
        "groupVersionKind": {"group": group, "version": version, "kind": kind},
        "labelsFromPath": {"namespace": ["metadata", "namespace"], "name": ["metadata", "name"]},
        "metrics": [
            {
                "name": f"flux_{prefix}_ready",
                "help": f"Flux {kind} Ready condition status.",
                "each": {
                    "type": "StateSet",
                    "stateSet": {
                        "labelName": "status",
                        "path": ["status", "conditions", "[type=Ready]", "status"],
                        "list": ["True", "False", "Unknown"],
                    },
                },
            },
            # Flux does not clear the Ready condition when a Kustomization is
            # suspended, so a deliberately-disabled service reports Ready=False
            # forever. Exposing spec.suspend lets the *NotReady alerts exclude
            # them; without it they are indistinguishable from real failures.
            {
                "name": f"flux_{prefix}_suspended",
                "help": f"Whether the Flux {kind} is suspended (spec.suspend).",
                "each": {"type": "Gauge", "gauge": {"path": ["spec", "suspend"], "nilIsZero": True}},
            },
            *extra_metrics,
        ],
    }


def _alertmanager_config() -> dict[str, object]:
    secret_dir = f"/etc/alertmanager/secrets/{ntfy.ALERTMANAGER_WEBHOOK.name}"
    return {
        "global": {"resolve_timeout": "5m"},
        "inhibit_rules": [
            {
                "source_matchers": ["severity = critical"],
                "target_matchers": ["severity =~ warning|info"],
                "equal": ["namespace", "alertname"],
            },
            {
                "source_matchers": ["severity = warning"],
                "target_matchers": ["severity = info"],
                "equal": ["namespace", "alertname"],
            },
            {
                "source_matchers": ["alertname = InfoInhibitor"],
                "target_matchers": ["severity = info"],
                "equal": ["namespace"],
            },
            {"target_matchers": ["alertname = InfoInhibitor"]},
            # Source: `rules.py`. Alerts without a `node` label are not inhibited.
            {
                "source_matchers": ["alertname = RoamingNodeOffline"],
                "target_matchers": ['node =~ ".+"'],
                "equal": ["node"],
            },
        ],
        # ntfy is the default; the denylist below names explicit suppressions. The old
        # null-default allowlist silently dropped new or renamed alerts, including a
        # 45h haku-console connector outage and `ControlPlaneLeasePutLatency`. Unknown
        # alert names now page; prune this denylist in batches only after reviewing
        # seven days of `ALERTS` history. A 3h sample missed `TanaMcpFacadeProbeStale`,
        # which fired 7286 minutes in 7d and would have consumed the daily quota.
        #   `max by (alertname) (count_over_time(ALERTS{alertstate="firing"}[7d]))`
        "route": {
            "group_wait": "30s",
            "group_interval": "5m",
            "repeat_interval": "2h",
            "receiver": "ntfy",
            # `group_by=["..."]` sends one alert per message, avoiding ntfy's ~4KB
            # cap: grouping 21+ Flux alerts exceeded it and Alertmanager dropped HTTP 400s.
            # This trades size failures for rate limits: ntfy.sh's free daily quota
            # caused the 23h 429 outage on 2026-08-05; our self-hosted ntfy has no such
            # hosted-service quota.
            "group_by": ["..."],
            "routes": [
                # PERMANENT. Watchdog fires continuously by design and is the heartbeat
                # for the external dead-man's switch (see cluster/docs/plan.md); paging
                # on it would be backwards. InfoInhibitor and RoamingNodeOffline exist
                # only to feed the inhibit_rules above.
                {"receiver": "null", "matchers": ['alertname =~ "Watchdog|InfoInhibitor|RoamingNodeOffline"']},
                # These are unresolved, continuously firing alerts: each suppression is
                # a TODO to fix its cause and remove the entry. Never add a new alert to
                # quiet it; suspended-service alerts exhausted the quota on 2026-08-05.
                # Counts below are firing minutes over the 7d ending 2026-08-06.
                {
                    "receiver": "null",
                    "matchers": [
                        # 10049 -- CDI storage profiles incomplete (info).
                        #  9926 -- version drift: iguana/rugged/wyrm2 on v1.36.2 vs v1.35.1 elsewhere.
                        #  7935 -- wyrm2's disk is genuinely nearly full.
                        #  7286 -- Tana probe stale.
                        #  4234 -- CPU throttling (info).
                        #  3231 -- a quota fully used (info).
                        #   614 -- containers stuck Waiting.
                        #   157 -- major page faults.
                        'alertname =~ "CDIStorageProfilesIncomplete|NodeFilesystemAlmostOutOfSpace'
                        "|TanaMcpFacadeProbeStale|CPUThrottlingHigh|KubeQuotaFullyUsed|KubeContainerWaiting"
                        '|NodeMemoryMajorPagesFaults"'
                    ],
                },
                # TODO: replace KubeJobFailed with a rule that fires while a CronJob's latest run
                # (or a one-off Job) has failed, then route it with the alerts below. The stock
                # rule fires for every retained failed Job: `failedJobsHistoryLimit` keeps the last
                # failure until another run fails, so a CronJob that recovered pages indefinitely
                # (2026-12-18: cdviz/retention, failed once on 2026-12-04, then 14 daily successes).
                {"receiver": "null", "matchers": ["alertname = KubeJobFailed"]},
                # One message per namespace for alerts naming a Pod: a recreated Pod is a new
                # alert, so per-alert messages would page on every replacement. A new alert in a
                # firing group re-notifies at most hourly.
                {
                    "receiver": "ntfy",
                    "matchers": ['alertname =~ "KubePodNotReady|KubePodCrashLooping"'],
                    "group_by": ["alertname", "namespace"],
                    "group_interval": "1h",
                },
                # Delivery-failure alerts cannot report a broken delivery path and add
                # quota pressure during that outage; the planned external Watchdog
                # dead-man switch is needed (`cluster/docs/plan.md`). AlertmanagerClusterDown,
                # ClusterCrashlooping, ConfigInconsistent, FailedReload and
                # MembersInconsistent still page because Alertmanager can still send.
                {
                    "receiver": "null",
                    "matchers": ['alertname =~ "AlertmanagerClusterFailedToSendAlerts|AlertmanagerFailedToSendAlerts"'],
                },
            ],
        },
        "receivers": [
            {"name": "null"},
            {
                "name": "ntfy",
                "webhook_configs": [
                    {
                        "send_resolved": True,
                        "url_file": f"{secret_dir}/{ntfy.ALERTMANAGER_WEBHOOK_ADDRESS.key}",
                        # Select ntfy's built-in alertmanager message template (firing/
                        # resolved formatting) so previews show a readable title + body
                        # instead of the raw webhook JSON. Sent as a header rather than a
                        # URL query param. The topic URL and bearer token are supplied by
                        # the ESO-managed Secret mounted below.
                        "http_config": {
                            "http_headers": {"X-Template": {"values": ["alertmanager"]}},
                            "bearer_token_file": f"{secret_dir}/{ntfy.ALERTMANAGER_WEBHOOK_TOKEN.key}",
                        },
                    }
                ],
            },
        ],
        "templates": ["/etc/alertmanager/config/*.tmpl"],
    }


def _values() -> dict[str, object]:
    return {
        # Owned by the monitoring-crds Kustomization instead, so a ServiceMonitor
        # depends on the CRD existing rather than on Prometheus being healthy.
        # These come from the subchart's crds/ directory, which is outside the Helm
        # release manifest — disabling it stops Helm applying them, it does not
        # delete them.
        "crds": {"enabled": False},
        "fullnameOverride": "monitoring",
        "cleanPrometheusOperatorObjectNames": True,
        "defaultRules": {
            "disabled": {
                # Temporary suppression for the two disabled ServiceMonitors until
                # issue #8567 restores a valid scrape path. These four rules cover
                # only their scrape health; node/pod/kubelet exclusions below are
                # separate existing policy.
                "KubeControllerManagerDown": True,
                "KubeControllerManagerInstanceUnreachable": True,
                "KubeSchedulerDown": True,
                "KubeSchedulerInstanceUnreachable": True,
                # Replaced by the filtered rules in rules.py.
                "KubeClientCertificateExpiration": True,
                # Replaced by NodeIOPressure in cluster/cdk8s/monitoring/rules.py, which measures stalled tasks
                # per node instead of queue depth per block device (a disk and each dm-* on it fired separately).
                "NodeDiskIOSaturation": True,
            },
            "rules": {
                # Static Talos etcd endpoints are scraped through cluster/cdk8s/etcd.py; keep the
                # chart's stock etcd rule bundle disabled until the scrape is verified.
                "etcd": False,
                # kube-proxy is intentionally absent: Cilium runs kube-proxy replacement,
                # so the stock KubeProxyDown rule would always be noise here.
                "kubeProxy": False,
                "prometheus": False,  # Prometheus disabled; Mimir Ruler evaluates rules
            },
        },
        "alertmanager": {
            "enabled": True,
            "config": _alertmanager_config(),
            "ingress": {"enabled": False},
            "podDisruptionBudget": {"enabled": True, "minAvailable": 1},
            "alertmanagerSpec": {
                "replicas": 2,
                "secrets": [ntfy.ALERTMANAGER_WEBHOOK.name],
                "storage": {
                    "volumeClaimTemplate": {
                        "metadata": {"name": "db"},
                        "spec": {
                            "storageClassName": piraeus_storage.HDD_LOCAL,
                            "accessModes": ["ReadWriteOnce"],
                            "resources": {"requests": {"storage": "1Gi"}},
                        },
                    }
                },
                # Chart auto-generates podAntiAffinity when replicas > 1
                "nodeSelector": node_scheduling.HIL_OVH_NODE_SELECTOR,
                # The replica with its local PVC on a control plane must survive the
                # default taint until monitoring-state migration. Prefer workers for
                # any placement not constrained by that PVC.
                "tolerations": [node_scheduling.CONTROL_PLANE_TOLERATION],
                "affinity": node_scheduling.PREFER_WORKERS,
                "resources": {
                    "requests": {"cpu": "10m", "memory": "64Mi"},
                    "limits": {"cpu": "100m", "memory": "128Mi"},
                },
                "retention": "120h",
            },
        },
        # Grafana disabled — managed by grafana-operator (grafana_instance.py).
        # Dashboards, datasources, and service accounts are GrafanaDashboard/GrafanaDatasource/
        # GrafanaServiceAccount CRs. JWT auth eliminates admin password bootstrap dependency.
        "grafana": {"enabled": False},
        "prometheusOperator": {
            "enabled": True,
            "resources": {"requests": {"cpu": "50m", "memory": "128Mi"}, "limits": {"cpu": "200m", "memory": "256Mi"}},
            "admissionWebhooks": {
                "patch": {
                    "resources": {
                        "requests": {"cpu": "10m", "memory": "32Mi"},
                        "limits": {"cpu": "100m", "memory": "64Mi"},
                    }
                }
            },
        },
        # Prometheus disabled — Alloy scrapes metrics and pushes to Mimir.
        # Mimir Ruler evaluates alerting/recording rules.
        # The Operator still manages Alertmanager; monitoring-crds owns the CRDs.
        "prometheus": {"enabled": False, "serviceAccount": {"createTokenSecret": False}},
        "prometheus-node-exporter": {
            "fullnameOverride": "prometheus-node-exporter",
            # Must match ducktape.raplMetrics.gid on Rugged. The host grants this
            # group read access only to root-owned Intel RAPL energy_uj files; the
            # exporter remains UID 65534 and has no added capabilities.
            "securityContext": {"fsGroup": 45321, "runAsGroup": 45321, "runAsNonRoot": True, "runAsUser": 65534},
            # Expose only the physical NIC counters needed to distinguish receive
            # misses from per-queue imbalance. The collector's read-only ethtool
            # requests work with the existing unprivileged security context.
            "extraArgs": [
                "--collector.ethtool",
                "--collector.ethtool.device-include=^eno1$",
                "--collector.ethtool.metrics-include=^rx_(packets|bytes|(missed|fifo)_errors|no_buffer_count|queue_[0-9]+_(packets|bytes|drops))$",
                # Packets a qdisc drops never reach the device, so the interface drop
                # counters can miss them.
                "--collector.qdisc",
                "--collector.qdisc.device-include=^(eno1|nebula1)$",
                f"--collector.netstat.fields={_NETSTAT_FIELDS}",
            ],
        },
        "nodeExporter": {"enabled": True},
        "kube-state-metrics": {
            "fullnameOverride": "kube-state-metrics",
            # Rules join on its series (kube_node_info), so it must keep reporting while home is
            # offline; on a home node it would go dark with the home WAN.
            "nodeSelector": node_scheduling.HIL_OVH_NODE_SELECTOR,
            # Export the node media tier used by the local-path storage classes and the
            # Sandbox label naming each agentplane sandbox Pod. The default
            # kube-state-metrics configuration intentionally omits arbitrary Kubernetes
            # labels; this narrow allowlist lets dashboards join node device/cAdvisor
            # metrics to the authoritative hdd/ssd classification, and cAdvisor container
            # metrics to their sandbox Pod, without maintaining name regexes. The Sandbox
            # label value is the controller-assigned sandbox name, one per Pod, so it adds
            # no series cardinality beyond the Pod it labels.
            "metricLabelsAllowlist": [
                "nodes=[storage.allegedly.works/tier]",
                "pods=[agentplane.allegedly.works/environment-uid]",
            ],
            "rbac": {
                "extraRules": [
                    {"apiGroups": [group], "resources": [resource], "verbs": ["list", "watch"]}
                    for group, resource in (
                        ("apiextensions.k8s.io", "customresourcedefinitions"),
                        ("kustomize.toolkit.fluxcd.io", "kustomizations"),
                        ("helm.toolkit.fluxcd.io", "helmreleases"),
                        ("source.toolkit.fluxcd.io", "gitrepositories"),
                        ("volsync.backube", "replicationsources"),
                        ("pool.kubevirt.io", "virtualmachinepools"),
                        *((group, plural) for group, _, plural in _MANAGED_RESOURCES),
                    )
                ]
            },
            "customResourceState": {
                "enabled": True,
                "config": {
                    "kind": "CustomResourceStateMetrics",
                    "spec": {
                        "resources": [
                            {
                                "groupVersionKind": {
                                    "group": "pool.kubevirt.io",
                                    "version": "v1beta1",
                                    "kind": "VirtualMachinePool",
                                },
                                "labelsFromPath": {
                                    "namespace": ["metadata", "namespace"],
                                    "name": ["metadata", "name"],
                                },
                                "metrics": [
                                    {
                                        "name": "kubevirt_vmpool_desired_replicas",
                                        "help": "Desired number of virtual machines in the pool.",
                                        "each": {"type": "Gauge", "gauge": {"path": ["spec", "replicas"]}},
                                    }
                                ],
                            },
                            *(_managed_state_metrics(group, kind) for group, kind, _ in _MANAGED_RESOURCES),
                            _flux_state_metrics("kustomize.toolkit.fluxcd.io", "v1", "Kustomization", "kustomization"),
                            _flux_state_metrics("helm.toolkit.fluxcd.io", "v2", "HelmRelease", "helmrelease"),
                            _flux_state_metrics(
                                "source.toolkit.fluxcd.io",
                                "v1",
                                "GitRepository",
                                "gitrepository",
                                {
                                    "name": "flux_gitrepository_artifact_size_bytes",
                                    "help": "Flux GitRepository artifact size in bytes.",
                                    "each": {
                                        "type": "Gauge",
                                        "gauge": {"path": ["status", "artifact"], "valueFrom": ["size"]},
                                    },
                                },
                            ),
                            # VolSync keeps reporting a paused source out of sync; the
                            # VolSyncVolumeOutOfSync alert (volsync.py) joins on these labels to
                            # skip it.
                            {
                                "groupVersionKind": {
                                    "group": "volsync.backube",
                                    "version": "v1alpha1",
                                    "kind": "ReplicationSource",
                                },
                                "commonLabels": {"role": "source"},
                                "labelsFromPath": {
                                    "obj_namespace": ["metadata", "namespace"],
                                    "obj_name": ["metadata", "name"],
                                },
                                "metrics": [
                                    {
                                        "name": "volsync_replicationsource_paused",
                                        "help": "Whether the VolSync ReplicationSource is paused (spec.paused).",
                                        "each": {
                                            "type": "Gauge",
                                            "gauge": {"path": ["spec", "paused"], "nilIsZero": True},
                                        },
                                    }
                                ],
                            },
                        ]
                    },
                },
            },
            "resources": {"requests": {"cpu": "10m", "memory": "128Mi"}, "limits": {"cpu": "100m", "memory": "512Mi"}},
        },
        "kubeApiServer": {
            # Scraped natively from cluster/cdk8s/monitoring/config.alloy instead,
            # preserving the explicit auth and rule labels used by that configuration.
            "enabled": False
        },
        # Same as kubeApiServer: scraped natively in cluster/cdk8s/monitoring/config.alloy.
        "kubelet": {"enabled": False},
        # Talos binds these endpoints to loopback, which central Alloy cannot reach.
        # Issue #8567 tracks choosing and implementing a scrape topology.
        "kubeControllerManager": {"enabled": True, "serviceMonitor": {"enabled": False}},
        "coreDns": {"enabled": True, "serviceMonitor": {}},
        # Static Talos etcd endpoints are managed in cluster/cdk8s/etcd.py.
        "kubeEtcd": {"enabled": False},
        "kubeScheduler": {"enabled": True, "serviceMonitor": {"enabled": False}},
        # kube-proxy is intentionally absent: Cilium runs kube-proxy replacement,
        # so do not create the stock kube-proxy Service/ServiceMonitor.
        "kubeProxy": {"enabled": False},
    }


_CHART = ChartPin(
    repository="https://prometheus-community.github.io/helm-charts", chart="kube-prometheus-stack", version="94.4.1"
)


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    release = helm_release(
        chart,
        "kube-prometheus-stack",
        NAMESPACE,
        repository=https_helm_repository(chart, _HELM_REPOSITORY, "flux-system", url=_CHART.repository, interval="12h"),
        chart=_CHART.chart,
        version=_CHART.version,
        interval="30m",
        chart_interval="12h",
        timeout="10m",  # Prometheus stack upgrades can be slow
        install=HelmReleaseSpecInstall(
            # The `crds` subchart is disabled below; monitoring-crds owns them instead.
            # Kept as CreateReplace so any chart that does ship a crds/ directory is
            # updated rather than skipped.
            crds=HelmReleaseSpecInstallCrds.CREATE_REPLACE,
            remediation=HelmReleaseSpecInstallRemediation(retries=3),
        ),
        upgrade=HelmReleaseSpecUpgrade(
            crds=HelmReleaseSpecUpgradeCrds.CREATE_REPLACE, remediation=HelmReleaseSpecUpgradeRemediation(retries=3)
        ),
        values=_values(),
    )
    # CoreDNS serves metrics over plain HTTP on 9153 and requires no
    # authentication. Explicitly clear the chart's v91 default authorization
    # because this endpoint is scraped by Alloy without a bearer token. A patch,
    # because synthesis drops a None inside `values`.
    release.add_json_patch(JsonPatch.add("/spec/values/coreDns/serviceMonitor/authorization", None))
    # VPA rejects the operator-owned StatefulSet because its Alertmanager parent exposes /scale.
    goldilocks.grant_owner_discovery(chart, NAMESPACE, [custom_resource("monitoring.coreos.com", "alertmanagers")])
    return chart


def monitoring_stack(
    chart: Chart,
    directory: RenderedDirectory,
    monitoring_namespace: Kustomization,
    monitoring_crds: Kustomization,
    kyverno: Kustomization,
    *,
    health_checks: list[KustomizationSpecHealthChecks],
) -> Kustomization:
    return flux_kustomization(
        chart,
        "monitoring-stack",
        directory,
        wait=None,
        health_checks=health_checks,
        timeout="10m",
        depends_on=flux_kustomization_depends_on_many(
            monitoring_namespace,
            # The chart's Prometheus/Alertmanager CRs are rejected at admission until
            # the CRDs exist, and the chart no longer installs them itself.
            monitoring_crds,
            # Kyverno's failurePolicy: Fail webhooks admit the chart's Deployments and DaemonSet.
            kyverno,
        ),
    )
