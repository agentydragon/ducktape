"""Assignment-driven Runtime gateway. Sessions and Central Sampler use its mTLS listener."""

from dataclasses import replace

from cdk8s import ApiObjectMetadata, Size
from cdk8s_plus_34 import ContainerResources, Cpu, CpuResources, MemoryResources
from constructs import Construct
from google.protobuf.duration_pb2 import Duration
from prometheus_operator_crds.com.coreos.monitoring import ServiceMonitor

from agentplane.controlplane.environments import config_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2
from agentplane.net.peertls.config import RUNTIME_PROXY_URI
from cluster.cdk8s import cilium, node_scheduling
from cluster.cdk8s.agentplane import (
    central_sampler,
    environment_pod,
    environment_service,
    session_dispatcher,
    workload_tls,
)
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.service_workload import add_service_workload
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.probes import http_probe
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, NetworkPolicy
from cluster.cdk8s.service_ref import Port, ServiceRef
from cluster.cdk8s.settings_file import SettingsFile

NAME = "runtime-gateway"
CONFIG_FILE_ENV = "AGENTPLANE_RUNTIME_GATEWAY_CONFIG_FILE"
_METRICS = Port(name="metrics", number=8080)
_HEALTH = 8081


def service(namespace: str) -> ServiceRef:
    return ServiceRef.for_app(namespace=namespace, name=NAME, port=Port(name="grpc", number=8082))


class RuntimeGateway(Construct):
    def __init__(
        self,
        scope: Construct,
        construct_id: str,
        env: Environment,
        *,
        placement: node_scheduling.Placement | None = node_scheduling.HIL_OVH,
        registry_secret_name: str | None = image_automation.GITLAB_PULL_SECRET,
    ) -> None:
        super().__init__(scope, construct_id)
        namespace = env.namespace
        gateway = service(namespace)
        metrics = replace(gateway, port=_METRICS)
        environments = environment_service.peer(namespace)
        workload = add_service_workload(
            self,
            env,
            serves=[gateway, metrics],
            container=NAME,
            image=f"{image_automation.GITLAB_REGISTRY}/agentplane-runtime-gateway:unset",
            registry_secret_name=registry_secret_name,
            placement=placement,
            telemetry_enabled=True,
            automount_service_account_token=False,
            read_only_root_filesystem=True,
            extra_ports=[Port(name="health", number=_HEALTH).container_port()],
            readiness=http_probe("/readyz", port=_HEALTH, initial_delay_seconds=3),
            liveness=http_probe("/healthz", port=_HEALTH, initial_delay_seconds=10, period_seconds=30),
            resources=ContainerResources(
                cpu=CpuResources(request=Cpu.millis(10)),
                memory=MemoryResources(request=Size.mebibytes(64), limit=Size.mebibytes(256)),
            ),
            go_memory_limit=True,
        )
        certificate = workload_tls.service_certificate(
            self, env, container=workload.container, name=NAME, uri=RUNTIME_PROXY_URI
        )
        settings = config_pb2.RuntimeGatewaySettings(
            rpc=certificate.spiffe_listener(gateway.pod_port),
            environments_target=environments.authority,
            environments_min_connect_timeout=Duration(seconds=20),
            http_read_header_timeout=Duration(seconds=10),
            shutdown_timeout=Duration(seconds=5),
            max_reconnect_delay=Duration(seconds=5),
            assignment_timeout=Duration(seconds=30),
            runtime_heartbeat_timeout=Duration(seconds=30),
            environments_tls=certificate.client_tls(environment_service.server_uri(), client_uri=RUNTIME_PROXY_URI),
            runner_security=peertls_config_pb2.Security(
                mtls=peertls_config_pb2.TLS(
                    cert_file=certificate.cert_file, key_file=certificate.key_file, ca_file=certificate.ca_file
                )
            ),
            metrics_bind_address=f":{_METRICS.number}",
            health_probe_bind_address=f":{_HEALTH}",
        )
        SettingsFile(
            self,
            "settings",
            metadata=ApiObjectMetadata(name=f"{NAME}-settings", namespace=namespace),
            content=yaml_config(settings),
            path="/etc/agentplane-runtime-gateway/config.yaml",
        ).mount_into(workload.container, env=CONFIG_FILE_ENV)

        runtimes = environment_pod.pods(namespace)
        clients = [session_dispatcher.sessions_service(namespace).pods]
        if env.central_sampler is not None:
            clients.append(central_sampler.pods(namespace))
        for client in clients:
            name = f"{NAME}-client-{client.selector['app.kubernetes.io/name']}"
            NetworkPolicy(
                self,
                name,
                metadata=ApiObjectMetadata(name=name, namespace=namespace),
                endpoint_selector=client.selector,
                egress=[gateway.egress()],
            )
        runtime_port = environment_pod.ENVIRONMENT_RUNTIME_SERVICE_PORT
        NetworkPolicy(
            self,
            "network",
            metadata=ApiObjectMetadata(name=NAME, namespace=namespace),
            endpoint_selector=gateway.pods.selector,
            ingress=[cilium.SCRAPERS.admit(_METRICS.number), *(client.admit(gateway.pod_port) for client in clients)],
            egress=[cilium.dns_egress(), environments.egress(), EgressRule.to_endpoints(runtimes.cilium, runtime_port)],
        )
        for target, pods, port in [("runtime", runtimes, runtime_port)]:
            NetworkPolicy(
                self,
                target,
                metadata=ApiObjectMetadata(name=f"{NAME}-{target}", namespace=namespace),
                endpoint_selector=pods.selector,
                ingress=[gateway.pods.admit(port)],
            )
        ServiceMonitor(
            self,
            "service-monitor",
            metadata=ApiObjectMetadata(name=NAME, namespace=namespace),
            spec=metrics.service_monitor_spec(),
        )
