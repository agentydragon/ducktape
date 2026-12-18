"""Central, node-local and syslog Alloy releases.

Each node runs one node-local Alloy, configured for its OS: `alloy-talos` also receives Talos
host logs, `alloy-nixos` also reads the systemd journal. Design, state preservation and
verification are documented in docs/alloy.md.
"""

from __future__ import annotations

from cdk8s import ApiObjectMetadata, App, Chart
from cdk8s_plus_34 import ConfigMap, k8s
from flux_kustomize.io.fluxcd.toolkit.kustomize import KustomizationSpecHealthChecks
from prometheus_operator_prometheusrule_crds.com.coreos.monitoring import PrometheusRule, PrometheusRuleSpec
from python.runfiles import Runfiles

from cluster.cdk8s import node_scheduling
from cluster.cdk8s.agentplane import telemetry
from cluster.cdk8s.agentplane.namespaces import STAGING_NAMESPACE
from cluster.cdk8s.flux import Kustomization, RenderedDirectory, flux_kustomization, flux_kustomization_depends_on_many
from cluster.cdk8s.helm import helm_release
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.monitoring import (
    alloy_endpoints as endpoints,
    alloy_node_collectors,
    grafana_helmrepository,
    loki_endpoints,
    mimir,
    ovh_dns_probes,
    tempo,
)
from cluster.cdk8s.monitoring.namespace import NAMESPACE
from cluster.cdk8s.providers.prometheus_operator.prometheus_rule import Rule, group

OUTPUT_DIR = f"{GENERATED_ROOT}/monitoring/alloy"
# One Alloy for every release. Chart 1.17.0's appVersion; keep `alloy_config` in
# devinfra/bazel/oci.MODULE.bazel on the same digest so the config tests run the deployed image.
_CHART_VERSION = "1.17.0"
_IMAGE_DIGEST = "sha256:b209f37fad4426ba7ce4bc9911a5b4db3d369502543558845c7d3699fd48fb74"  # v1.23.0
_CONFIG_KEY = "config.alloy"
_NODE_CONFIG_KEY = "node.alloy"
# Node-local disk for the per-node WAL and log positions, so a buffered outage survives a pod
# restart. Both OS collectors keep the path their predecessor `alloy-node` used.
_NODE_STORAGE_PATH = "/var/lib/alloy-node"
_SYSLOG_CONFIG_KEY = "syslog.alloy"
# Talos's `machine.logging.destinations` (cluster/terraform/main/logging.tf) streams service and
# kernel logs here. Host loopback keeps the receiver off the node's Nebula, LAN and public addresses.
_TALOS_LOG_LISTEN_ADDRESS = "127.0.0.1:13333"
# The sum of the two collectors each node-local Alloy replaced. Keep the metrics working set and
# Promtail's measured page-cache headroom; never reinstate its etcd-starving 128Mi cap
# (2026_06_19 incident).
_NODE_RESOURCES = {"requests": {"cpu": "120m", "memory": "768Mi"}, "limits": {"memory": "2304Mi"}}
# Both releases roll one node at a time; the shared rollout after #25793 took 13 minutes.
_NODE_ROLLOUT_TIMEOUT = "15m"
# CLEANUP(added 2026-12-17): Remove `_REPLACED`, `_after_replaced` and their uses once no Pod of
#   alloy-node, alloy-journal or vector-talos-logs remains (`kubectl get pods -A -l
#   'app.kubernetes.io/name in (alloy-node,alloy-journal)'` and `-n vector-talos-logs` are empty).
# The collectors these releases replaced. A new node-local Pod waits for them to leave its node:
# they share its WAL, log positions and (on Talos) the log receiver's port.
_REPLACED = (
    ("monitoring", {"app.kubernetes.io/name": "alloy-node"}),
    ("monitoring", {"app.kubernetes.io/name": "alloy-journal"}),
    ("vector-talos-logs", {"app": "vector-talos-logs"}),
)
# Bound on all of optiplex's addresses, its fixed LAN address (`HOME_LAN.optiplex`) among them.
# The home switch sends here (`home_switch.py`).
SYSLOG_HOST_PORT = 514
_SYSLOG_LISTEN_PORT = 5514
# The AT&T gateway sends its firewall log here (`cluster/cdk8s/att_gateway_exporter`); its own
# port, so its lines get their own job.
GATEWAY_SYSLOG_HOST_PORT = 1514
_GATEWAY_SYSLOG_LISTEN_PORT = 5515
# What config.alloy's `sys.env` calls read.
_CONFIG_ENV = {
    "MIMIR_PUSH_URL": mimir.PUSH_URL,
    "MIMIR_GATEWAY_URL": mimir.GATEWAY_URL,
    "LOKI_PUSH_URL": loki_endpoints.PUSH_URL,
    "TEMPO_OTLP_GRPC_ENDPOINT": tempo.OTLP_GRPC_ENDPOINT,
    "OTLP_GRPC_LISTEN_ADDRESS": f"0.0.0.0:{endpoints.OTLP_GRPC.pod_port}",
    "OTLP_HTTP_LISTEN_ADDRESS": f"0.0.0.0:{endpoints.OTLP_HTTP.pod_port}",
}


def _after_replaced() -> k8s.Affinity:
    """Keep a node-local Pod Pending until no replaced collector runs on its node."""
    return k8s.Affinity(
        pod_anti_affinity=k8s.PodAntiAffinity(
            required_during_scheduling_ignored_during_execution=[
                k8s.PodAffinityTerm(
                    label_selector=k8s.LabelSelector(match_labels=labels),
                    namespaces=[namespace],
                    topology_key="kubernetes.io/hostname",
                )
                for namespace, labels in _REPLACED
            ]
        )
    )


def chart(app: App) -> Chart:
    chart = Chart(app, endpoints.CENTRAL_NAME, disable_resource_name_hashes=True)
    config_dir = Runfiles.CreateOrRaise().root() / "ducktape/cluster/cdk8s/monitoring"

    def fragment(name: str) -> str:
        return (config_dir / name).read_text()

    def make_config_map(release_name: str, key: str, *fragments: str) -> ConfigMap:
        name = f"{release_name}-config"
        config = fragment(key) + "".join(fragments)
        return ConfigMap(chart, name, metadata=ApiObjectMetadata(name=name, namespace=NAMESPACE), data={key: config})

    config_map = make_config_map(endpoints.CENTRAL_NAME, _CONFIG_KEY)
    node_fragments = (fragment("pod-logs.alloy"), "\n" + ovh_dns_probes.alloy_config())
    talos_config_map = make_config_map(
        alloy_node_collectors.TALOS_NAME,
        _NODE_CONFIG_KEY,
        *node_fragments,
        "\n" + fragment("talos-runtime.alloy"),
        "\n" + fragment("talos.alloy"),
    )
    nixos_config_map = make_config_map(
        alloy_node_collectors.NIXOS_NAME, _NODE_CONFIG_KEY, *node_fragments, "\n" + fragment("journal.alloy")
    )
    syslog_config_map = make_config_map(endpoints.SYSLOG_NAME, _SYSLOG_CONFIG_KEY)

    def release(name: str, *, values: dict[str, object], timeout: str | None = None) -> None:
        # All four collectors run the same chart and image and publish their own scrape target.
        helm_release(
            chart,
            name,
            NAMESPACE,
            repository=grafana_helmrepository.SOURCE_REF,
            chart="alloy",
            version=_CHART_VERSION,
            interval="30m",
            chart_interval="12h",
            timeout=timeout,
            values={**values, "image": {"digest": _IMAGE_DIGEST}, "serviceMonitor": {"enabled": True}},
        )

    def node_values(
        name: str,
        config_map: ConfigMap,
        *,
        alloy_values: dict[str, object],
        controller_values: dict[str, object],
        host_mounts: tuple[tuple[str, str, str, str | None], ...],
        env: list[dict[str, object]],
    ) -> dict[str, object]:
        """Values for a node-local collector: pod logs, kubelet and node-local monitors, WAL.

        `host_mounts` are (volume, host path, hostPath type, Alloy mount path or None).
        """
        mounts = (
            ("wal", _NODE_STORAGE_PATH, "DirectoryOrCreate", _NODE_STORAGE_PATH),
            ("pod-logs", "/var/log/pods", "Directory", "/var/log/pods"),
            *host_mounts,
        )
        return {
            # Its own name label, so neither the central release's selectors nor the OTLP
            # NetworkPolicy below match these pods.
            "nameOverride": name,
            "alloy": {
                "configMap": {"name": config_map.name, "key": _NODE_CONFIG_KEY, "create": False},
                "storagePath": _NODE_STORAGE_PATH,
                "mounts": {
                    "extra": [
                        {"name": volume, "mountPath": mount_path, "readOnly": volume != "wal"}
                        for volume, _, _, mount_path in mounts
                        if mount_path is not None
                    ]
                },
                # Root reads every pod's log files and, on NixOS, the journal.
                "securityContext": {
                    "runAsUser": 0,
                    "allowPrivilegeEscalation": False,
                    "readOnlyRootFilesystem": True,
                    "capabilities": {"drop": ["ALL"]},
                },
                "extraEnv": [
                    {"name": "MIMIR_PUSH_URL", "value": mimir.PUSH_URL},
                    {"name": "LOKI_PUSH_URL", "value": loki_endpoints.PUSH_URL},
                    {"name": "NODE_NAME", "valueFrom": {"fieldRef": {"fieldPath": "spec.nodeName"}}},
                    *env,
                ],
                "resources": _NODE_RESOURCES,
                **alloy_values,
            },
            "controller": {
                "type": "daemonset",
                "volumes": {
                    "extra": [
                        {"name": volume, "hostPath": {"path": host_path, "type": kind}}
                        for volume, host_path, kind, _ in mounts
                    ]
                },
                **controller_values,
            },
        }

    release(
        endpoints.CENTRAL_NAME,
        values={
            "alloy": {
                "configMap": {"name": config_map.name, "key": _CONFIG_KEY, "create": False},
                "extraEnv": [{"name": name, "value": value} for name, value in _CONFIG_ENV.items()],
                # The Grafana Alloy chart reads extraPorts from .Values.alloy and reuses
                # them for both the Service and the container port list.
                "extraPorts": [
                    {"name": ref.port.name, "port": ref.port.number, "targetPort": ref.pod_port, "protocol": "TCP"}
                    for ref in (endpoints.OTLP_GRPC, endpoints.OTLP_HTTP)
                ],
            },
            "controller": {
                "type": "deployment",
                # Single replica is load-bearing, not just sizing: config.alloy's
                # `loki.source.kubernetes_events` watches events cluster-wide, so a second
                # replica ingests every event a second time. Scaling this up means scoping
                # or removing that component first.
                "replicas": 1,
                # Every cluster-wide metric reaches Mimir through this one pod, so it runs beside
                # Mimir: on a home node, a home WAN outage would cut off the whole cluster's metrics.
                "nodeSelector": node_scheduling.HIL_OVH_NODE_SELECTOR,
            },
        },
    )
    # Talos: the host network, because Talos streams its logs to host loopback. Pods on this node
    # stay reachable despite their NetworkPolicies (Cilium admits the local host by default,
    # `allow-localhost`; never set it to `policy`). Every address this Alloy serves must therefore
    # be loopback or the node's Nebula address, never 0.0.0.0: Talos's host firewall admits `world`.
    release(
        alloy_node_collectors.TALOS_NAME,
        timeout=_NODE_ROLLOUT_TIMEOUT,
        values={
            **node_values(
                alloy_node_collectors.TALOS_NAME,
                talos_config_map,
                # Only the `talos-runtime` exporter sees the host cgroups.
                host_mounts=(("cgroup", "/sys/fs/cgroup", "Directory", None),),
                env=[
                    {"name": "HOST_IP", "valueFrom": {"fieldRef": {"fieldPath": "status.hostIP"}}},
                    {"name": "TALOS_LISTEN_ADDRESS", "value": _TALOS_LOG_LISTEN_ADDRESS},
                ],
                alloy_values={
                    # Kubelet expands `$(HOST_IP)`: the Nebula address, where kubelet probes and
                    # the chart's ServiceMonitor reach this Alloy.
                    "listenAddr": "$(HOST_IP)",
                    # `otelcol.receiver.tcplog` in talos.alloy is still experimental (Alloy 1.23).
                    "stabilityLevel": "experimental",
                },
                controller_values={
                    "hostNetwork": True,
                    "dnsPolicy": "ClusterFirstWithHostNet",
                    "nodeSelector": node_scheduling.TALOS_NODE_SELECTOR,
                    "tolerations": [node_scheduling.CONTROL_PLANE_TOLERATION],
                    "affinity": _after_replaced(),
                    "extraContainers": [
                        {
                            "name": "talos-runtime",
                            "image": "ghcr.io/arianvp/cgroup-exporter:0.3.3-amd64@sha256:05d2f08a9eb409b8c569a6049744e478f6e00ec05209a4bfe1104d9b750d1944",
                            "args": ["-listen-address=127.0.0.1:13232", "-cgroup=podruntime/runtime"],
                            "volumeMounts": [{"name": "cgroup", "mountPath": "/sys/fs/cgroup", "readOnly": True}],
                            "securityContext": {
                                "runAsUser": 65534,
                                "runAsNonRoot": True,
                                "allowPrivilegeEscalation": False,
                                "readOnlyRootFilesystem": True,
                                "capabilities": {"drop": ["ALL"]},
                            },
                            "resources": {"requests": {"cpu": "2m", "memory": "16Mi"}, "limits": {"memory": "48Mi"}},
                        }
                    ],
                },
            ),
            # The reloader reloads through localhost and serves its metrics on every address.
            # Reloader's `autoReloadAll` still rolls the DaemonSet when the ConfigMap changes.
            "configReloader": {"enabled": False},
        },
    )
    # NixOS, including the roaming laptops: the pod network, reading the host journal. It
    # tolerates the laptops' taint but not the out-of-service taint the roaming node controller
    # sets on an offline laptop, so an offline laptop leaves the DaemonSet's desired count.
    release(
        alloy_node_collectors.NIXOS_NAME,
        timeout=_NODE_ROLLOUT_TIMEOUT,
        values=node_values(
            alloy_node_collectors.NIXOS_NAME,
            nixos_config_map,
            host_mounts=(
                ("journal", "/var/log/journal", "Directory", "/var/log/journal"),
                ("machine-id", "/etc/machine-id", "File", "/etc/machine-id"),
            ),
            env=[],
            alloy_values={},
            controller_values={
                "nodeSelector": node_scheduling.NIXOS_NODE_SELECTOR,
                "tolerations": [node_scheduling.ROAMING_TOLERATION],
                "affinity": _after_replaced(),
            },
        ),
    )
    release(
        endpoints.SYSLOG_NAME,
        values={
            "nameOverride": endpoints.SYSLOG_NAME,
            "alloy": {
                "configMap": {"name": syslog_config_map.name, "key": _SYSLOG_CONFIG_KEY, "create": False},
                "extraEnv": [
                    {"name": "LOKI_PUSH_URL", "value": loki_endpoints.PUSH_URL},
                    {"name": "SYSLOG_LISTEN_ADDRESS", "value": f"0.0.0.0:{_SYSLOG_LISTEN_PORT}"},
                    {"name": "GATEWAY_SYSLOG_LISTEN_ADDRESS", "value": f"0.0.0.0:{_GATEWAY_SYSLOG_LISTEN_PORT}"},
                ],
                "extraPorts": [
                    {
                        "name": "syslog",
                        "port": SYSLOG_HOST_PORT,
                        "targetPort": _SYSLOG_LISTEN_PORT,
                        "hostPort": SYSLOG_HOST_PORT,
                        "protocol": "UDP",
                    },
                    {
                        "name": "gateway-syslog",
                        "port": GATEWAY_SYSLOG_HOST_PORT,
                        "targetPort": _GATEWAY_SYSLOG_LISTEN_PORT,
                        "hostPort": GATEWAY_SYSLOG_HOST_PORT,
                        "protocol": "UDP",
                    },
                ],
                "resources": {"requests": {"cpu": "10m", "memory": "128Mi"}},
                # The gateway listener's `raw` syslog format is experimental.
                "stabilityLevel": "experimental",
            },
            "controller": {
                "type": "deployment",
                "replicas": 1,
                "nodeSelector": node_scheduling.OPTIPLEX.node_selector,
                # A surge pod could never schedule beside the old one holding the hostPort.
                "updateStrategy": {"type": "Recreate"},
            },
        },
    )
    k8s.KubeNetworkPolicy(
        chart,
        "otlp-ingress",
        metadata=k8s.ObjectMeta(name="alloy-otlp-ingress", namespace=NAMESPACE),
        spec=k8s.NetworkPolicySpec(
            pod_selector=k8s.LabelSelector(match_labels=endpoints.CENTRAL.selector),
            policy_types=["Ingress"],
            ingress=[
                # Allow OTLP/HTTP from Authentik embedded outpost (proxies external clients).
                k8s.NetworkPolicyIngressRule(
                    from_=[
                        k8s.NetworkPolicyPeer(
                            namespace_selector=k8s.LabelSelector(
                                match_labels={"kubernetes.io/metadata.name": "authentik"}
                            ),
                            pod_selector=k8s.LabelSelector(
                                match_labels={
                                    "app.kubernetes.io/component": "server",
                                    "app.kubernetes.io/instance": "authentik",
                                }
                            ),
                        )
                    ],
                    ports=[
                        k8s.NetworkPolicyPort(
                            port=k8s.IntOrString.from_number(endpoints.OTLP_HTTP.pod_port), protocol="TCP"
                        )
                    ],
                ),
                # Agentplane services, runners, and their egress sidecars emit from labelled Pods
                # in the staging namespace.
                k8s.NetworkPolicyIngressRule(
                    from_=[
                        k8s.NetworkPolicyPeer(
                            namespace_selector=k8s.LabelSelector(
                                match_labels={"kubernetes.io/metadata.name": STAGING_NAMESPACE}
                            ),
                            pod_selector=k8s.LabelSelector(match_labels=telemetry.EMITTER_LABELS),
                        )
                    ],
                    ports=[
                        k8s.NetworkPolicyPort(port=k8s.IntOrString.from_number(port), protocol="TCP")
                        for port in (endpoints.OTLP_GRPC.pod_port, endpoints.OTLP_HTTP.pod_port)
                    ],
                ),
                # No rule for the chart's ServiceMonitor: this pod runs on a Talos node
                # (HIL_OVH_NODE_SELECTOR), where alloy-talos scrapes it as the local host.
            ],
        ),
    )
    # A successful scrape can be empty if the Talos cgroup path or hierarchy changes.
    missing = Rule.alert(
        "TalosRuntimeMetricsMissing",
        'group by (node) (kube_node_info{job="kube-state-metrics",os_image=~"Talos.*"}) unless on (node) '
        'cgroup_memory_pgmajfault{job="talos-runtime",cgroup="podruntime/runtime"}',
        for_="15m",
        labels={"severity": "warning"},
        summary="Missing containerd cgroup metrics on {{ $labels.node }}",
        description="Check the alloy-talos talos-runtime sidecar and whether /podruntime/runtime is still a leaf cgroup.",
    )
    PrometheusRule(
        chart,
        "talos-runtime-metrics",
        metadata=ApiObjectMetadata(name="talos-runtime-metrics", namespace=NAMESPACE),
        spec=PrometheusRuleSpec(groups=[group("talos-runtime", [missing])]),
    )
    return chart


def alloy(
    chart: Chart,
    directory: RenderedDirectory,
    monitoring_crds: Kustomization,
    *,
    health_checks: list[KustomizationSpecHealthChecks],
) -> Kustomization:
    return flux_kustomization(
        chart,
        endpoints.CENTRAL_NAME,
        directory,
        wait=None,
        health_checks=health_checks,
        # Outlasts the node-local releases' rollout timeout.
        timeout="17m",
        # the chart's serviceMonitor
        depends_on=flux_kustomization_depends_on_many(monitoring_crds),
    )
