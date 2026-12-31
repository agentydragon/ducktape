"""Opt-in authored Thread store and notification provider."""

from cdk8s import ApiObjectMetadata, Size
from cdk8s_plus_34 import ContainerResources, Cpu, CpuResources, MemoryResources
from constructs import Construct
from google.protobuf.duration_pb2 import Duration

from agentplane.identity.auth import delegation_pb2
from agentplane.net.peertls import config_pb2 as tls_pb2
from agentplane.net.peertls.config import ACTIONS_URI, POLICY_CONTROLLER_URI, SESSION_DISPATCHER_URI, THREADS_URI
from agentplane.thread_service import config_pb2
from cluster.cdk8s import cilium, node_scheduling
from cluster.cdk8s.agentplane import database, policy_controller, session_dispatcher, workload_tls
from cluster.cdk8s.agentplane.environment import Environment, ExposedServiceKey
from cluster.cdk8s.agentplane.service_database import Database
from cluster.cdk8s.agentplane.service_workload import add_service_workload
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.probes import TlsGrpcHealth
from cluster.cdk8s.providers.cilium.network_policy import NetworkPolicy
from cluster.cdk8s.service_ref import Pods, Port, ServiceRef
from cluster.cdk8s.settings_file import SettingsFile

NAME = "threads"
CONFIG_FILE_ENV = "AGENTPLANE_THREAD_SERVICE_CONFIG_FILE"


def service(namespace: str) -> ServiceRef:
    return ServiceRef.for_app(namespace=namespace, name=NAME, port=Port(name="grpc", number=8080))


class Threads(Construct):
    def __init__(self, scope: Construct, id: str, env: Environment, *, callers: list[Pods]) -> None:
        super().__init__(scope, id)
        namespace = env.namespace
        endpoint = service(namespace)
        policy = policy_controller.tls_service(namespace)
        sessions = session_dispatcher.sessions_service(namespace)
        health = TlsGrpcHealth(port=endpoint.pod_port, ca_file=workload_tls.TRUST_BUNDLE_FILE, server_uri=THREADS_URI)
        workload = add_service_workload(
            self,
            env,
            serves=[endpoint],
            container=NAME,
            image=f"{image_automation.GITLAB_REGISTRY}/agentplane-thread-service:unset",
            env_variables={"AGENTPLANE_THREAD_SERVICE_DATABASE_URL": Database.THREADS.url(self, namespace=namespace)},
            readiness=health.readiness(),
            liveness=health.liveness(),
            startup=health.startup(failure_threshold=180),
            resources=ContainerResources(
                cpu=CpuResources(request=Cpu.millis(20)),
                memory=MemoryResources(request=Size.mebibytes(128), limit=Size.mebibytes(512)),
            ),
            automount_service_account_token=False,
            placement=node_scheduling.HIL_OVH,
            registry_secret_name=image_automation.GITLAB_PULL_SECRET,
            go_memory_limit=True,
        )
        tls = workload_tls.service_certificate(self, env, container=workload.container, name=NAME, uri=THREADS_URI)
        settings = config_pb2.Settings(
            policy_service=tls_pb2.PolicyServicePeer(
                target=policy.authority, tls=tls.client_tls(POLICY_CONTROLLER_URI, client_uri=THREADS_URI)
            ),
            dispatcher=config_pb2.Dispatcher(
                target=sessions.authority,
                tls=tls.client_tls(SESSION_DISPATCHER_URI, client_uri=THREADS_URI),
                reconcile_timeout=Duration(seconds=30),
            ),
            rpc=tls.spiffe_listener(endpoint.pod_port),
            namespaces=[namespace],
            policy_namespace=namespace,
            connections=12,
            request_timeout=Duration(seconds=15),
            watch_lease=Duration(seconds=300),
            # MCP Edge and the Sampler call Threads as the agent; the Action Service may call as the requesting Identity.
            service_delegation=delegation_pb2.ServiceDelegation(
                tool_hosts=True, actors=(delegation_pb2.ServiceDelegator(spiffe_id=ACTIONS_URI),)
            )
            if ExposedServiceKey.THREADS in env.actions.exposed_services
            else None,
        )
        SettingsFile(
            self,
            "config",
            metadata=ApiObjectMetadata(name="threads-config", namespace=namespace),
            content=yaml_config(settings),
            path="/etc/agentplane-threads/config.yaml",
        ).mount_into(workload.container, env=CONFIG_FILE_ENV)
        NetworkPolicy(
            self,
            "network",
            metadata=ApiObjectMetadata(name=NAME, namespace=namespace),
            endpoint_selector=endpoint.pods.selector,
            ingress=[caller.admit(endpoint.pod_port) for caller in callers],
            egress=[cilium.dns_egress(), database.egress(env), policy.egress()],
        )
        for caller in callers:
            name = f"threads-client-{caller.selector['app.kubernetes.io/name']}"
            NetworkPolicy(
                self,
                name,
                metadata=ApiObjectMetadata(name=name, namespace=namespace),
                endpoint_selector=caller.selector,
                egress=[endpoint.egress()],
            )
