"""The Sessions and Environments control plane.

The public API and stable Service address are defined in `session_dispatcher.py`; this module wires
the shared listener, controller, and sampler client."""

from __future__ import annotations

from collections.abc import Mapping
from dataclasses import replace

from cdk8s import ApiObjectMetadata, App, Chart, Duration, Size
from cdk8s_plus_34 import (
    ContainerResources,
    Cpu,
    CpuResources,
    DeploymentStrategy,
    EnvValue,
    MemoryResources,
    PercentOrAbsolute,
    ServiceAccount,
    k8s,
)
from constructs import Construct
from google.protobuf import duration_pb2

from agentplane.controlplane.session_dispatcher import config_pb2
from agentplane.identity.auth import delegation_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this service's config_pb2
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    APP_URI,
    CENTRAL_SAMPLER_URI,
    GITHUB_OBSERVER_URI,
    HISTORY_SERVICE_URI,
    POLICY_CONTROLLER_URI,
    RUNTIME_PROXY_URI,
    SESSION_DISPATCHER_URI,
    SESSIONS_URI,
)
from agentplane.proto import database_pool_pb2
from agentplane.subjects import ServiceAccountRef
from cluster.cdk8s import cilium, node_scheduling
from cluster.cdk8s.agentplane import (
    actions,
    app as app_component,
    central_sampler,
    database,
    egress,
    environment_controller,
    github_observer,
    history_service,
    policy_controller,
    runtime_gateway,
    session_dispatcher,
    threads,
    workload_tls,
)
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.service_database import Database
from cluster.cdk8s.agentplane.service_workload import ServiceWorkload, add_service_workload
from cluster.cdk8s.config_format import yaml_config
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.monitoring import mimir
from cluster.cdk8s.probes import TlsGrpcHealth
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, Entity, NetworkPolicy
from cluster.cdk8s.service_ref import Pods, ServiceRef
from cluster.cdk8s.settings_file import SettingsFile

SESSIONS_IMAGE = f"{image_automation.GITLAB_REGISTRY}/agentplane-control-plane:unset"

CONFIG_FILE_ENV = "AGENTPLANE_SESSIONS_CONFIG_FILE"
DATABASE_URL_ENV = "AGENTPLANE_SESSIONS_DISPATCHER_DATABASE_URL"

_DEFAULT_MEMORY_REQUEST = Size.mebibytes(256)
_DEFAULT_MEMORY_LIMIT = Size.gibibytes(1)


def add_service(scope: Construct, env: Environment) -> None:
    """Keep the control plane in the root Flux owner."""
    sessions = session_dispatcher.sessions_service(env.namespace)
    k8s.KubeService(
        scope,
        "controlplane-service",
        metadata=k8s.ObjectMeta(name=sessions.name, namespace=env.namespace, labels=sessions.labels),
        spec=k8s.ServiceSpec(selector=sessions.pods.selector, ports=[sessions.k8s_service_port()]),
    )

    # Existing Environment images may still have the former Service DNS address.
    k8s.KubeService(
        scope,
        "legacy-dispatcher-address",
        metadata=k8s.ObjectMeta(name="sessions", namespace=env.namespace),
        spec=k8s.ServiceSpec(selector=sessions.pods.selector, ports=[sessions.k8s_service_port()]),
    )


def _add_dispatcher_workload(
    scope: Construct,
    env: Environment,
    *,
    endpoint: ServiceRef,
    image: str,
    database_env: str,
    database_url: EnvValue,
    container_env: Mapping[str, EnvValue] | None,
    registry_secret_name: str | None,
    placement: node_scheduling.Placement | None,
    memory_request: Size,
    memory_limit: Size | None,
    service_account: ServiceAccount,
) -> ServiceWorkload:
    health = TlsGrpcHealth(
        port=endpoint.pod_port, ca_file=workload_tls.TRUST_BUNDLE_FILE, server_uri=SESSION_DISPATCHER_URI
    )
    workload = add_service_workload(
        scope,
        env,
        serves=[endpoint],
        container=endpoint.name,
        image=image,
        env_variables={database_env: database_url, **(container_env or {})},
        readiness=health.readiness(),
        liveness=health.liveness(),
        startup=health.startup(),
        resources=ContainerResources(
            cpu=CpuResources(request=Cpu.millis(100)),
            memory=MemoryResources(request=memory_request, limit=memory_limit),
        ),
        termination_grace=Duration.seconds(60),
        # A Recreate drops Dispatcher admission and delivery, so the Gateway rolls
        # (a surged replica is Ready before the old one goes) even where the environment recreates.
        replica_profile=replace(
            env.replicas,
            strategy=DeploymentStrategy.rolling_update(
                max_surge=PercentOrAbsolute.absolute(1), max_unavailable=PercentOrAbsolute.absolute(0)
            ),
        ),
        create_service=False,
        telemetry_enabled=True,
        metrics_enabled=True,
        service_account=service_account,
        automount_service_account_token=True,
        registry_secret_name=registry_secret_name,
        placement=placement,
        go_memory_limit=True,
    )
    # Preserve the OpenTelemetry service identity across the deployment rename.
    workload.container.env.add_variable("OTEL_SERVICE_NAME", EnvValue.from_value("runner-gateway"))
    return workload


class ControlPlane(Construct):
    """The Dispatcher listener and its narrow Sessions client SVID."""

    def __init__(
        self,
        scope: Construct,
        id: str,
        env: Environment,
        *,
        database_url: EnvValue,
        sessions_image: str,
        session_claim_sync_interval: duration_pb2.Duration,
        runtime_proxy_readers: tuple[str, ...] = (),
        dispatcher_callers: Mapping[ServiceAccountRef, Pods],
        delegation_actor: ServiceAccountRef | None,
        registry_secret_name: str | None = image_automation.GITLAB_PULL_SECRET,
        placement: node_scheduling.Placement | None = node_scheduling.HIL_OVH,
        container_env: Mapping[str, EnvValue] | None = None,
        memory_request: Size = _DEFAULT_MEMORY_REQUEST,
        handoff_history_target: str | None = None,
        memory_limit: Size | None = _DEFAULT_MEMORY_LIMIT,
    ) -> None:
        super().__init__(scope, id)
        if not dispatcher_callers:
            raise ValueError("Control Plane needs explicit Dispatcher caller grants")

        namespace = env.namespace
        self.env = env
        self.dispatcher_callers = dispatcher_callers
        endpoint = session_dispatcher.sessions_service(namespace)
        prerequisites = Construct(self, "controlplane-prerequisites")
        account = ServiceAccount(
            prerequisites,
            "account",
            metadata=ApiObjectMetadata(name=endpoint.name, namespace=namespace),
            automount_token=False,
        )
        workload_tls.certificate(
            prerequisites,
            "serving",
            env,
            name="controlplane-workload",
            secret_name="controlplane-workload-tls",
            uri=SESSION_DISPATCHER_URI,
        )
        workload_tls.certificate(
            prerequisites,
            "client",
            env,
            name="controlplane-client-workload",
            secret_name="controlplane-client-workload-tls",
            uri=SESSIONS_URI,
        )

        sessions = Construct(self, "controlplane")
        sessions_workload = _add_dispatcher_workload(
            sessions,
            env,
            endpoint=endpoint,
            image=sessions_image,
            database_env=DATABASE_URL_ENV,
            database_url=database_url,
            container_env=container_env,
            registry_secret_name=registry_secret_name,
            placement=placement,
            memory_request=memory_request,
            memory_limit=memory_limit,
            service_account=account,
        )
        api = Construct(sessions, "environment-api")
        environment_controller.add_rbac(api, account, namespace, role_name="controlplane-controller")
        environment_controller.mount_settings(
            api, env, sessions_workload, environment_controller.platform_authority(env), runtime_proxy_readers
        )
        serving_tls = workload_tls.mount_service_certificate(
            sessions, container=sessions_workload.container, name="controlplane"
        )
        client = workload_tls.mount_client_certificate(
            sessions, container=sessions_workload.container, name="controlplane"
        )
        central_sampler_target = (
            config_pb2.CentralSampler(
                target=central_sampler.service(namespace).authority,
                tls=client.client_tls(CENTRAL_SAMPLER_URI, client_uri=SESSIONS_URI),
            )
            if env.central_sampler is not None
            else None
        )
        dispatcher_service_delegation = None
        if delegation_actor is not None:
            dispatcher_service_delegation = delegation_pb2.ServiceDelegation(
                actors=(delegation_pb2.ServiceDelegator(spiffe_id=ACTIONS_URI),),
                methods=(
                    "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/SubmitInput",
                    "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/ChangeModel",
                    "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/ChangeReasoningEffort",
                    "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/InterruptTurn",
                    "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/CreateSession",
                    *(
                        ("/agentplane.runner_gateway.dispatcher.SessionDispatcherService/AttachSession",)
                        if handoff_history_target
                        else ()
                    ),
                    "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/GetSession",
                    "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/ListSessions",
                    "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/GetDispatch",
                    "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/ReadMailbox",
                    "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/GetMailboxStatus",
                    "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/AcknowledgeMailbox",
                    "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/AppendMailboxMessage",
                    "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/GetMailboxMessage",
                    "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/CreateSubscription",
                    "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/ListSubscriptions",
                    "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/GetSubscription",
                    "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/RenewSubscription",
                    "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/CancelSubscription",
                    "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/WatchDispatches",
                    "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/ListDispatches",
                    "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/CancelDispatch",
                ),
            )
        sessions_settings = config_pb2.Settings(
            database_pool=database_pool_pb2.DatabasePool(max_open=8, max_idle=4),
            background_migrations=database.background_migrations(),
            subscription_limits=config_pb2.SubscriptionLimits(active_per_session=64, sessions_per_identity=64),
            policy_namespace=namespace,
            # The gateway Sessions SVID maps to the `session` claim kind in claim_owner_kinds (policy_controller.py).
            identity_claims="enabled",
            identity_claim_sync_interval=session_claim_sync_interval,
            identity_claim_timeout=duration_pb2.Duration(seconds=5),
            policy_service=peertls_config_pb2.PolicyServicePeer(
                target=policy_controller.tls_service(namespace).authority,
                tls=client.client_tls(POLICY_CONTROLLER_URI, client_uri=SESSIONS_URI),
            ),
            rpc=serving_tls.spiffe_listener(endpoint.pod_port),
            gateway_tls=client.client_tls(RUNTIME_PROXY_URI, client_uri=SESSIONS_URI),
            gateway_target=runtime_gateway.service(namespace).authority,
            dispatcher_service_callers=sorted({APP_URI, GITHUB_OBSERVER_URI, ACTIONS_URI}),
            dispatcher_service_delegation=dispatcher_service_delegation,
            # The defaults the file has always spelled out.
            max_queued_per_session=1000,
            dispatch_limits=config_pb2.DispatchLimits(active=1024, recent_per_category=20, filter_commands=1000),
            wake_budget=config_pb2.WakeBudget(
                attempts_per_caller=10,
                window=duration_pb2.Duration(seconds=60),
                deadline=duration_pb2.Duration(seconds=600),
            ),
            dispatcher_watch_lease=duration_pb2.Duration(seconds=300),
            watch_write_timeout=duration_pb2.Duration(seconds=5),
            mailbox_message_body_limit_bytes=32 * 1024,
            mailbox_notice_quiet=duration_pb2.Duration(seconds=2),
            mailbox_notice_max_wait=duration_pb2.Duration(seconds=10),
            unacknowledged_mailbox_messages_per_sender=128,
            runner_request_timeout=duration_pb2.Duration(seconds=10),
            central_sampler=central_sampler_target,
            handoff_history=config_pb2.HandoffHistory(
                target=handoff_history_target, tls=client.client_tls(HISTORY_SERVICE_URI, client_uri=SESSIONS_URI)
            )
            if handoff_history_target
            else None,
        )
        SettingsFile(
            sessions,
            "settings",
            metadata=ApiObjectMetadata(name="controlplane-settings", namespace=namespace),
            content=yaml_config(sessions_settings),
            path="/etc/agentplane-sessions/settings/settings.yaml",
        ).mount_into(sessions_workload.container, env=CONFIG_FILE_ENV)

    def add_platform_resources(self) -> None:
        """Add the fleet Cilium fences around the shared Gateway listeners."""
        namespace = self.env.namespace
        sessions = session_dispatcher.sessions_service(namespace)
        ingress = [
            egress.proxy(namespace).pods.admit(sessions.pod_port),
            *(
                [history_service.service(namespace).pods.admit(sessions.pod_port)]
                if self.env.native_session_handoff
                else []
            ),
            *(pods.admit(sessions.pod_port) for pods in self.dispatcher_callers.values()),
        ]
        outbound = [
            cilium.dns_egress(),
            database.egress(self.env),
            policy_controller.tls_service(namespace).egress(),
            *([history_service.service(namespace).egress()] if self.env.native_session_handoff else []),
            *([central_sampler.service(namespace).egress()] if self.env.central_sampler is not None else []),
        ]
        outbound.append(EgressRule.to_entities(Entity.KUBE_APISERVER))
        if self.env.resource_metrics_enabled:
            outbound.append(mimir.GATEWAY.egress())
        NetworkPolicy(
            self,
            "controlplane-network-policy",
            metadata=ApiObjectMetadata(name=sessions.name, namespace=namespace),
            endpoint_selector=sessions.pods.selector,
            ingress=ingress,
            egress=outbound,
        )
        callers = dict.fromkeys([egress.proxy(namespace).pods, *self.dispatcher_callers.values()])
        for caller in callers:
            NetworkPolicy(
                self,
                f"controlplane-client-{caller.selector['app.kubernetes.io/name']}",
                metadata=ApiObjectMetadata(
                    name=f"controlplane-client-{caller.selector['app.kubernetes.io/name']}", namespace=namespace
                ),
                endpoint_selector=caller.selector,
                egress=[sessions.egress()],
            )
        if self.env.central_sampler is not None:
            sampler = central_sampler.service(namespace)
            NetworkPolicy(
                self,
                "controlplane-sampler",
                metadata=ApiObjectMetadata(name="controlplane-sampler", namespace=namespace),
                endpoint_selector=sampler.pods.selector,
                ingress=[sessions.pods.admit(sampler.pod_port)],
            )


def serving_chart(app: App, *, env: Environment) -> Chart:
    chart = Chart(app, "agentplane", disable_resource_name_hashes=True)
    callers = {
        ServiceAccountRef(namespace=env.namespace, name=app_component.NAME): app_component.service(env.namespace).pods,
        ServiceAccountRef(namespace=env.namespace, name=github_observer.NAME): github_observer.service(
            env.namespace
        ).pods,
    }
    if env.threads:
        callers[ServiceAccountRef(namespace=env.namespace, name=threads.NAME)] = threads.service(env.namespace).pods
    delegation_actor = (
        ServiceAccountRef(namespace=env.namespace, name=actions.NAME)
        if actions.session_dispatcher_delegation_enabled(env)
        else None
    )
    ControlPlane(
        chart,
        "runner-gateway",
        env,
        database_url=Database.SESSION_DISPATCHER.url(chart, namespace=env.namespace),
        sessions_image=SESSIONS_IMAGE,
        session_claim_sync_interval=duration_pb2.Duration(seconds=60),
        handoff_history_target=history_service.service(env.namespace).authority if env.native_session_handoff else None,
        dispatcher_callers=callers | actions.subscription_callers(env),
        delegation_actor=delegation_actor,
    ).add_platform_resources()
    return chart
