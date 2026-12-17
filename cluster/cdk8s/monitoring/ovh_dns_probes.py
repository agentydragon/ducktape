"""Independent UDP and TCP DNS probes from each OVH node to kube-dns and CoreDNS backends."""

from __future__ import annotations

import json

from cdk8s import ApiObjectMetadata, App, Chart
from cdk8s_plus_34 import k8s
from prometheus_operator_podmonitor_crds.com.coreos.monitoring import (
    PodMonitor,
    PodMonitorSpec,
    PodMonitorSpecPodMetricsEndpoints,
    PodMonitorSpecPodMetricsEndpointsRelabelings,
    PodMonitorSpecSelector,
)
from prometheus_operator_prometheusrule_crds.com.coreos.monitoring import (
    PrometheusRule,
    PrometheusRuleSpec,
    PrometheusRuleSpecGroupsRules,
)
from python.runfiles import Runfiles

from cluster.cdk8s import cilium, node_scheduling, pod_policy
from cluster.cdk8s.container_resources import container_resources
from cluster.cdk8s.flux import ConfigMapArgs
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.monitoring import alloy_endpoints
from cluster.cdk8s.monitoring.namespace import NAMESPACE
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, Entity, NetworkPolicy
from cluster.cdk8s.providers.prometheus_operator.prometheus_rule import Rule, group
from cluster.cdk8s.seaweedfs import (
    cluster as seaweedfs_cluster,
    endpoints as seaweedfs_endpoints,
    namespace as seaweedfs_namespace,
)
from cluster.scripts.nebula_mesh import Mesh

NAME = "ovh-dns-probes"
OUTPUT_DIR = f"{GENERATED_ROOT}/monitoring/{NAME}"
_LABELS = {"app.kubernetes.io/name": NAME}
_JOB = f"{NAMESPACE}/{NAME}"
_IMAGE = "python:3.15-alpine@sha256:0f9552bb28711333da16915ec146f5e6bb44a7fdac9ced15dc17c2e0206346dd"
_DNS_API_NAME = "kubernetes.default.svc.cluster.local"
_METRICS_PORT = 9407
_METRICS_PORT_NAME = "metrics"
_CONFIG_DIR = "/etc/dns-probe"
_RUNTIME_SCRIPT = "dns_probe.py"
_NAMES_FILE = "names.json"


def _seaweedfs_peer_name(group_name: str) -> str:
    """The one volume Pod's FQDN through the peer Service emitted by the operator."""
    pod_name = seaweedfs_endpoints.volume_service_fqdn(group_name).split(".", 1)[0]
    statefulset_name = pod_name.removesuffix("-0")
    return f"{pod_name}.{statefulset_name}-peer.{seaweedfs_namespace.NAME}.svc.cluster.local"


DNS_NAMES = (
    _DNS_API_NAME,
    *(_seaweedfs_peer_name(group_name) for group_name in sorted(seaweedfs_cluster.VOLUME_TOPOLOGY)),
)
_CONFIG_MAP_SCRIPT = Runfiles.CreateOrRaise().root() / "ducktape/cluster/cdk8s/monitoring/dns_probe.py"
CONFIG_MAP = ConfigMapArgs(
    name=f"{NAME}-config",
    namespace=NAMESPACE,
    data={_RUNTIME_SCRIPT: _CONFIG_MAP_SCRIPT.read_text(), _NAMES_FILE: json.dumps(DNS_NAMES, indent=2)},
)


def _node_names(mesh: Mesh) -> list[str]:
    """Kubernetes nodes provisioned as OVH control planes or workers."""
    return sorted(
        name
        for name, host in mesh.hosts.items()
        if host.managed_by == "tofu-ovh" and host.role in ("control-plane", "worker")
    )


def _role(chart: Chart) -> None:
    """Grant only named-object get access needed for VIP and dynamic backend discovery."""
    k8s.KubeServiceAccount(
        chart,
        "service-account",
        metadata=k8s.ObjectMeta(name=NAME, namespace=NAMESPACE),
        automount_service_account_token=True,
    )
    k8s.KubeRole(
        chart,
        "kube-dns-reader-role",
        metadata=k8s.ObjectMeta(
            name=NAME,
            namespace="kube-system",
            annotations={"description": "Read the kube-dns VIP and ready DNS backends for node-local probes."},
        ),
        rules=[
            k8s.PolicyRule(
                api_groups=[""], resources=["services", "endpoints"], resource_names=["kube-dns"], verbs=["get"]
            )
        ],
    )
    k8s.KubeRoleBinding(
        chart,
        "kube-dns-reader-binding",
        metadata=k8s.ObjectMeta(name=NAME, namespace="kube-system"),
        role_ref=k8s.RoleRef(api_group="rbac.authorization.k8s.io", kind="Role", name=NAME),
        subjects=[k8s.Subject(kind="ServiceAccount", name=NAME, namespace=NAMESPACE)],
    )


def _daemon_set(chart: Chart, nodes: list[str]) -> k8s.KubeDaemonSet:
    labels = {**_LABELS, "app.kubernetes.io/part-of": NAME}
    health_probe = k8s.Probe(
        http_get=k8s.HttpGetAction(path="/healthz", port=k8s.IntOrString.from_string(_METRICS_PORT_NAME)),
        period_seconds=30,
    )
    daemon_set = k8s.KubeDaemonSet(
        chart,
        "daemonset",
        metadata=k8s.ObjectMeta(
            name=NAME,
            namespace=NAMESPACE,
            labels=labels,
            annotations={
                "description": "Continuously probes UDP and TCP DNS from each OVH node to kube-dns and its ready backends."
            },
        ),
        spec=k8s.DaemonSetSpec(
            selector=k8s.LabelSelector(match_labels=_LABELS),
            template=k8s.PodTemplateSpec(
                metadata=k8s.ObjectMeta(labels=labels),
                spec=k8s.PodSpec(
                    affinity=k8s.Affinity(
                        node_affinity=k8s.NodeAffinity(
                            required_during_scheduling_ignored_during_execution=k8s.NodeSelector(
                                node_selector_terms=[
                                    k8s.NodeSelectorTerm(
                                        match_expressions=[
                                            k8s.NodeSelectorRequirement(
                                                key="kubernetes.io/hostname", operator="In", values=nodes
                                            )
                                        ]
                                    )
                                ]
                            )
                        )
                    ),
                    tolerations=[node_scheduling.CONTROL_PLANE_TOLERATION],
                    service_account_name=NAME,
                    automount_service_account_token=True,
                    security_context=k8s.PodSecurityContext(
                        run_as_user=65532, run_as_group=65532, run_as_non_root=True
                    ),
                    containers=[
                        k8s.Container(
                            name="probe",
                            image=_IMAGE,
                            image_pull_policy="IfNotPresent",
                            command=["python3", "-u", f"{_CONFIG_DIR}/{_RUNTIME_SCRIPT}"],
                            env=[
                                k8s.EnvVar(name="PYTHONDONTWRITEBYTECODE", value="1"),
                                k8s.EnvVar(name="PYTHONUNBUFFERED", value="1"),
                            ],
                            ports=[k8s.ContainerPort(name=_METRICS_PORT_NAME, container_port=_METRICS_PORT)],
                            liveness_probe=health_probe,
                            readiness_probe=health_probe,
                            security_context=k8s.SecurityContext(read_only_root_filesystem=True),
                            resources=container_resources(
                                cpu="10m", memory="32Mi", cpu_limit="100m", memory_limit="64Mi"
                            ),
                            volume_mounts=[k8s.VolumeMount(name="config", mount_path=_CONFIG_DIR, read_only=True)],
                        )
                    ],
                    volumes=[
                        k8s.Volume(
                            name="config",
                            config_map=k8s.ConfigMapVolumeSource(name=CONFIG_MAP.name, default_mode=0o444),
                        )
                    ],
                ),
            ),
        ),
    )
    pod_policy.harden(daemon_set)
    return daemon_set


def _rules(nodes: list[str]) -> list[PrometheusRuleSpecGroupsRules]:
    node_regex = "|".join(nodes)
    expected = f'group by (node) (kube_node_info{{job="kube-state-metrics",node=~"{node_regex}"}})'
    present = f'group by (node) (up{{job="{_JOB}"}} == 1)'
    failures = f'sum by (node,server,server_type,protocol) (increase(dns_probe_failures_total{{job="{_JOB}",'
    failures += (
        'result=~"timeout|transport_error|servfail|rcode_error|invalid_response|truncated|invalid_target"}[5m]))'
    )
    return [
        Rule.alert(
            "OVHDNSProbeFailures",
            f"{failures} >= 3",
            for_="1m",
            labels={"severity": "warning"},
            summary="DNS probes from {{ $labels.node }} to {{ $labels.server }} have failed",
            description=(
                "{{ $value }} DNS transport or server errors were recorded in the last five minutes over "
                "{{ $labels.protocol }} to the {{ $labels.server_type }} endpoint. The `name` label on "
                "dns_probe_failures_total identifies the queried Kubernetes or SeaweedFS peer name. "
                "NXDOMAIN and empty answers remain visible in metrics but do not page during peer maintenance."
            ),
        ),
        Rule.alert(
            "OVHDNSProbeDiscoveryFailed",
            f'dns_probe_discovery_success{{job="{_JOB}"}} == 0',
            for_="2m",
            labels={"severity": "warning"},
            summary="DNS target discovery failed on {{ $labels.node }}",
            description=(
                "The node-local probe could not read the named kube-dns Service or Endpoints object from the "
                "Kubernetes API; it continues probing the last discovered targets when available."
            ),
        ),
        Rule.alert(
            "OVHDNSProbeHasNoBackends",
            f'dns_probe_backend_count{{job="{_JOB}"}} == 0',
            for_="5m",
            labels={"severity": "warning"},
            summary="No ready CoreDNS backend is visible to {{ $labels.node }}",
            description="The kube-dns Endpoints object has no ready addresses for direct DNS probes.",
        ),
        Rule.alert(
            "OVHDNSProbeMissing",
            f"{expected} unless on (node) ({present})",
            for_="5m",
            labels={"severity": "warning"},
            summary="No DNS probe metrics from OVH node {{ $labels.node }}",
            description=(
                "The OVH node is missing from the DNS probe PodMonitor scrape. Check the DaemonSet Pod and "
                "the node-local Alloy scrape."
            ),
        ),
    ]


def chart(app: App, mesh: Mesh) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    nodes = _node_names(mesh)
    _role(chart)
    _daemon_set(chart, nodes)
    NetworkPolicy(
        chart,
        "network-policy",
        metadata=ApiObjectMetadata(name=NAME, namespace=NAMESPACE),
        endpoint_selector=_LABELS,
        ingress=[alloy_endpoints.NODE.admit(_METRICS_PORT)],
        egress=[
            # Keep DNS as ordinary L4 traffic so the probe takes the same path as SeaweedFS clients.
            cilium.dns_egress(),
            EgressRule.to_entities(Entity.KUBE_APISERVER, ports=[443, 6443]),
        ],
    )
    PodMonitor(
        chart,
        "pod-monitor",
        metadata=ApiObjectMetadata(name=NAME, namespace=NAMESPACE),
        spec=PodMonitorSpec(
            selector=PodMonitorSpecSelector(match_labels=_LABELS),
            pod_metrics_endpoints=[
                PodMonitorSpecPodMetricsEndpoints(
                    port=_METRICS_PORT_NAME,
                    path="/metrics",
                    interval="30s",
                    scrape_timeout="10s",
                    relabelings=[
                        PodMonitorSpecPodMetricsEndpointsRelabelings(
                            source_labels=["__meta_kubernetes_pod_node_name"], target_label="node"
                        ),
                        PodMonitorSpecPodMetricsEndpointsRelabelings(
                            source_labels=["__meta_kubernetes_pod_ip"], target_label="instance"
                        ),
                    ],
                )
            ],
        ),
    )
    PrometheusRule(
        chart,
        "prometheus-rule",
        metadata=ApiObjectMetadata(name=NAME, namespace=NAMESPACE),
        spec=PrometheusRuleSpec(groups=[group(NAME, _rules(nodes))]),
    )
    return chart
