"""ExternalDNS manages public Gateway and static Route 53 records."""

from __future__ import annotations

from cdk8s import ApiObjectMetadata, App, Chart, Size
from cdk8s_plus_34 import Cpu, k8s
from external_dns_crds.io.k8s.externaldns import (
    DnsEndpoint,
    DnsEndpointSpec,
    DnsEndpointSpecEndpoints,
    DnsEndpointSpecEndpointsRecordType,
)
from external_secrets_crds.io.external_secrets import ExternalSecretSpecTargetCreationPolicy

from cluster.cdk8s import namespaces, node_scheduling
from cluster.cdk8s.external_creds import app as external_creds
from cluster.cdk8s.helm import RETRY_FAILED_INSTALL, ChartPin, helm_release, https_helm_repository
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.namespaces import Vpa, VpaProfile
from cluster.cdk8s.providers.external_secrets.external_secret import ExternalSecret, remote_data
from cluster.cdk8s.route53 import HOSTED_ZONES
from cluster.cdk8s.vpa_policy import ContainerPolicy, ControlledValues
from cluster.scripts import nebula_mesh

NAME = "external-dns"
NAMESPACE = NAME
OUTPUT_DIR = f"{GENERATED_ROOT}/{NAME}"
RECORDS_OUTPUT_DIR = f"{GENERATED_ROOT}/{NAME}-records"
_CREDENTIALS_SOURCE = "aws-route53-external-dns-credentials"
_CREDENTIALS_SECRET = "aws-route53-credentials"
_CPU_REQUEST = Cpu.millis(25).amount
_MEMORY_REQUEST = Size.mebibytes(64).as_string()


_CHART = ChartPin(repository="https://kubernetes-sigs.github.io/external-dns/", chart="external-dns", version="1.24.0")


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    namespaces.namespace(
        chart,
        "namespace",
        name=NAMESPACE,
        vpa=VpaProfile(
            Vpa.INITIAL,
            (
                ContainerPolicy.cpu_and_memory_requests_only(
                    NAME, cpu_floor=_CPU_REQUEST, memory_floor=_MEMORY_REQUEST
                ),
                ContainerPolicy(controlled_values=ControlledValues.REQUESTS_ONLY, mode="Off"),
            ),
        ),
    )
    k8s.KubeServiceAccount(
        chart, external_creds.READER_NAME, metadata=k8s.ObjectMeta(name=external_creds.READER_NAME, namespace=NAMESPACE)
    )
    ExternalSecret(
        chart,
        "credentials",
        metadata=ApiObjectMetadata(name=_CREDENTIALS_SECRET, namespace=NAMESPACE),
        refresh_interval="1h",
        secret_store_ref=external_creds.STORE,
        data=[
            remote_data(_CREDENTIALS_SOURCE, key)
            for key in ("AWS_ACCESS_KEY_ID", "AWS_REGION", "AWS_SECRET_ACCESS_KEY")
        ],
        creation_policy=ExternalSecretSpecTargetCreationPolicy.OWNER,
    )
    helm_release(
        chart,
        NAME,
        NAMESPACE,
        repository=https_helm_repository(chart, NAME, NAMESPACE, url=_CHART.repository),
        chart=_CHART.chart,
        version=_CHART.version,
        interval="15m",
        install=RETRY_FAILED_INSTALL,
        values={
            "sources": ["gateway-httproute", "crd"],
            "provider": {"name": "aws"},
            "policy": "sync",
            "registry": "txt",
            "txtOwnerId": "ducktape-allegedly-works",
            "txtPrefix": "external-dns-%{record_type}.",
            "domainFilters": list(HOSTED_ZONES),
            "managedRecordTypes": ["A", "AAAA", "CNAME", "MX", "TXT"],
            "extraArgs": [
                *(f"--zone-id-filter={zone_id}" for zone_id in HOSTED_ZONES.values()),
                "--gateway-name=cluster-gateway",
                "--gateway-namespace=gateway-system",
                "--txt-wildcard-replacement=wildcard",
            ],
            "env": [
                {"name": key, "valueFrom": {"secretKeyRef": {"name": _CREDENTIALS_SECRET, "key": key}}}
                for key in ("AWS_ACCESS_KEY_ID", "AWS_REGION", "AWS_SECRET_ACCESS_KEY")
            ],
            "nodeSelector": dict(node_scheduling.HIL_OVH_NODE_SELECTOR),
            "resources": {
                "requests": {"cpu": _CPU_REQUEST, "memory": _MEMORY_REQUEST},
                "limits": {"cpu": "250m", "memory": "256Mi"},
            },
        },
    )
    return chart


def records_chart(app: App, mesh: nebula_mesh.Mesh) -> Chart:
    """The static endpoints that do not come from HTTPRoutes."""
    chart = Chart(app, f"{NAME}-records", disable_resource_name_hashes=True)
    gateway_ips = nebula_mesh.public_dns_targets(mesh.public_kubernetes_nodes())
    api_ips = nebula_mesh.public_dns_targets(mesh.control_planes())
    DnsEndpoint(
        chart,
        "static-records",
        metadata=ApiObjectMetadata(name="static-records", namespace=NAMESPACE),
        spec=DnsEndpointSpec(
            endpoints=[
                DnsEndpointSpecEndpoints(
                    dns_name="*.allegedly.works",
                    record_type=DnsEndpointSpecEndpointsRecordType.A,
                    record_ttl=300,
                    targets=gateway_ips,
                ),
                DnsEndpointSpecEndpoints(
                    dns_name="mx.allegedly.works",
                    record_type=DnsEndpointSpecEndpointsRecordType.A,
                    record_ttl=300,
                    targets=gateway_ips,
                ),
                DnsEndpointSpecEndpoints(
                    dns_name="api.allegedly.works",
                    record_type=DnsEndpointSpecEndpointsRecordType.A,
                    record_ttl=60,
                    targets=api_ips,
                ),
                DnsEndpointSpecEndpoints(
                    dns_name="allegedly.works",
                    record_type=DnsEndpointSpecEndpointsRecordType.MX,
                    record_ttl=300,
                    targets=["10 mx.allegedly.works"],
                ),
                DnsEndpointSpecEndpoints(
                    dns_name="allegedly.works",
                    record_type=DnsEndpointSpecEndpointsRecordType.TXT,
                    record_ttl=300,
                    targets=['"v=spf1 -all"'],
                ),
                DnsEndpointSpecEndpoints(
                    dns_name="_dmarc.allegedly.works",
                    record_type=DnsEndpointSpecEndpointsRecordType.TXT,
                    record_ttl=300,
                    targets=['"v=DMARC1; p=reject; adkim=s; aspf=s"'],
                ),
                # ExternalDNS creates no record at a name holding any record it does not own, so this
                # TXT must be ours for the apex-redirect HTTPRoute's agentydragon.com A record to exist.
                DnsEndpointSpecEndpoints(
                    dns_name="agentydragon.com",
                    record_type=DnsEndpointSpecEndpointsRecordType.TXT,
                    record_ttl=300,
                    targets=['"openai-domain-verification=dv-hLPhfjhb8mcMp3uqUVJDmbEV"'],
                ),
            ]
        ),
    )
    return chart
