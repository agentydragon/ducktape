"""Independent UDP and TCP DNS probes from each OVH node to kube-dns and CoreDNS backends."""

from __future__ import annotations

import json

from cdk8s import ApiObjectMetadata, App, Chart
from prometheus_operator_prometheusrule_crds.com.coreos.monitoring import (
    PrometheusRule,
    PrometheusRuleSpec,
    PrometheusRuleSpecGroupsRules,
)
from python.runfiles import Runfiles

from cluster.cdk8s.monitoring.namespace import NAMESPACE
from cluster.cdk8s.providers.prometheus_operator.prometheus_rule import Rule, group
from cluster.cdk8s.seaweedfs import (
    cluster as seaweedfs_cluster,
    endpoints as seaweedfs_endpoints,
    namespace as seaweedfs_namespace,
)
from cluster.scripts.nebula_mesh import Mesh

NAME = "ovh-dns-probes"
_JOB = f"{NAMESPACE}/{NAME}"
_DNS_API_NAME = "kubernetes.default.svc.cluster.local"


def _seaweedfs_peer_name(group_name: str) -> str:
    """The one volume Pod's FQDN through the peer Service emitted by the operator."""
    pod_name = seaweedfs_endpoints.volume_service_fqdn(group_name).split(".", 1)[0]
    statefulset_name = pod_name.removesuffix("-0")
    return f"{pod_name}.{statefulset_name}-peer.{seaweedfs_namespace.NAME}.svc.cluster.local"


DNS_NAMES = (
    _DNS_API_NAME,
    *(_seaweedfs_peer_name(group_name) for group_name in sorted(seaweedfs_cluster.VOLUME_TOPOLOGY)),
)


def alloy_config() -> str:
    """Use the node Alloy's embedded Blackbox Exporter for the same names on every DNS server."""
    discovery = Runfiles.CreateOrRaise().root() / "ducktape/cluster/cdk8s/monitoring/dns-probes.alloy"
    modules = {
        f"{protocol}_{name}": {
            "prober": "dns",
            "timeout": "2s",
            "dns": {
                "preferred_ip_protocol": "ip4",
                "transport_protocol": protocol,
                "query_name": name,
                "query_type": "A",
                "valid_rcodes": ["NOERROR"],
                "validate_answer_rrs": {"fail_if_none_matches_regexp": [r"\sIN\s+A\s"]},
            },
        }
        for name in DNS_NAMES
        for protocol in ("udp", "tcp")
    }
    config = json.dumps({"modules": modules}, indent=2)
    exporter = f"""
prometheus.exporter.blackbox "ovh_dns" {{
  config  = `{config}`
  targets = discovery.relabel.dns_servers.output
}}
"""
    lookups = "".join(
        f"""
dns_lookup "query_{index}" {{
  targets  = prometheus.exporter.blackbox.ovh_dns.targets
  module   = "{module}"
  receiver = prometheus.relabel.dns_probes.receiver
}}
"""
        for index, module in enumerate(modules)
    )
    return discovery.read_text() + exporter + lookups


def _node_names(mesh: Mesh) -> list[str]:
    """Kubernetes nodes provisioned as OVH control planes or workers."""
    return sorted(
        name
        for name, host in mesh.hosts.items()
        if host.managed_by == "tofu-ovh" and host.role in ("control-plane", "worker")
    )


def _rules(nodes: list[str]) -> list[PrometheusRuleSpecGroupsRules]:
    node_regex = "|".join(nodes)
    expected = f'group by (node) (kube_node_info{{job="kube-state-metrics",node=~"{node_regex}"}})'
    # Keep peer maintenance (NXDOMAIN or no answer) separate from transport loss.
    # The Kubernetes Service is always expected to resolve, so check its answer too.
    exchange = f'probe_dns_query_succeeded{{job="{_JOB}",name!="{_DNS_API_NAME}"}}[5m]'
    control = f'probe_success{{job="{_JOB}",name="{_DNS_API_NAME}"}}[5m]'
    failures = f"sum by (node,server,server_type,protocol) ((count_over_time({exchange}) - sum_over_time({exchange})) or (count_over_time({control}) - sum_over_time({control})))"
    return [
        Rule.alert(
            "OVHDNSProbeFailures",
            f"{failures} >= 3",
            for_="1m",
            labels={"severity": "warning"},
            summary="DNS probes from {{ $labels.node }} to {{ $labels.server }} have failed",
            description=(
                "At least three DNS exchanges or Kubernetes Service lookups failed in five minutes over "
                "{{ $labels.protocol }}. Compare Blackbox probe_success with probe_dns_query_succeeded "
                "to distinguish a rejected answer from a failed exchange."
            ),
        ),
        *[
            Rule.alert(
                alert,
                f'{expected} unless on (node) (probe_success{{job="{_JOB}",server_type="{kind}"}})',
                for_="5m",
                labels={"severity": "warning"},
                summary="No " + kind + " DNS probe results from {{ $labels.node }}",
                description="Check node-local Alloy, kube-dns Service and ready EndpointSlice discovery.",
            )
            for kind, alert in (("vip", "OVHDNSProbeMissing"), ("backend", "OVHDNSProbeHasNoBackends"))
        ],
    ]


def chart(app: App, mesh: Mesh) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    PrometheusRule(
        chart,
        "prometheus-rule",
        metadata=ApiObjectMetadata(name=NAME, namespace=NAMESPACE),
        spec=PrometheusRuleSpec(groups=[group(NAME, _rules(_node_names(mesh)))]),
    )
    return chart
