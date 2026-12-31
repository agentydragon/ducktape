"""The objects a deployed Agentplane environment has, as one chart. `staging.chart` calls this and
adds its environment-only objects to what it returns; that is what generate_manifests (writes it to
disk) and the tests (synthesize it in memory via `cdk8s.Testing`) build.

The caller names the image Environment Pods run (`environment_tools_image`). Workload service identities and each Runtime incarnation
use the Agentplane workload CA (`cluster_ca.WORKLOAD_ISSUER`).
"""

from __future__ import annotations

from collections.abc import Sequence

from cdk8s import ApiObjectMetadata, App, Chart
from cdk8s_plus_34 import ConfigMap
from constructs import Construct

from agentplane.subjects import ServiceAccountRef
from cluster.cdk8s import crossplane_provider_agentplane, namespaces, node_scheduling
from cluster.cdk8s.agentplane import (
    actions,
    app as app_component,
    central_sampler_workload,
    control_plane_workload,
    database,
    docs,
    egress,
    environment_controller,
    environment_guest,
    environment_pod,
    environment_vm,
    frontend,
    github_observer,
    history_service,
    launcher_relay,
    llm_ingress,
    mcp_edge,
    policy_controller,
    runtime_gateway,
    session_dispatcher,
    telemetry,
    threads,
    workload_pod,
)
from cluster.cdk8s.agentplane.codex_config import PRODUCTION_CONFIG
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.service_database import Database
from cluster.cdk8s.cert_manager import cluster_ca
from cluster.cdk8s.gitlab import image_automation
from cluster.cdk8s.monitoring import alloy_endpoints
from cluster.cdk8s.namespaces import Vpa
from cluster.cdk8s.providers.cilium.network_policy import NetworkPolicy

RUNNER_TRUST_BUNDLE = cluster_ca.BUNDLE
RUNNER_TRUST_BUNDLE_KEY = cluster_ca.BUNDLE_KEY


class Namespace(Construct):
    """The namespace shared by an Agentplane environment."""

    def __init__(self, scope: Construct, id: str, env: Environment) -> None:
        super().__init__(scope, id)
        namespaces.namespace(
            self,
            "namespace",
            name=env.namespace,
            # Runner Pods are Environment-owned, not Deployments. Static staging services opt in separately.
            vpa=Vpa.DISABLED,
            # Standing agent access to metadata and logs (Kyverno-generated bindings).
            # Environment-specific write access is layered on by its chart.
            labels={"name": env.namespace},
            annotations={"description": env.description},
        )


def environment_chart(
    app: App,
    env: Environment,
    *,
    db: database.DbProps,
    environment_tools_image: str,
    egress_upstream_ca_secrets: Sequence[str] = (),
) -> Chart:
    """The shared objects. The fleet rules attach as a synth-time validation, so a caller
    may keep adding objects to the returned chart and they are still checked."""
    chart = Chart(app, "agentplane", disable_resource_name_hashes=True)
    Namespace(chart, "namespace", env)
    NetworkPolicy(
        chart,
        "otel-egress",
        metadata=ApiObjectMetadata(name="otel-egress", namespace=env.namespace),
        endpoint_selector=telemetry.EMITTER_SERVICE_CLASS_LABELS,
        egress=[alloy_endpoints.OTLP_GRPC.egress()],
    )
    database.Db(chart, "db", env, db)
    app_credentials = database.postgres(env).app_secret
    app_database_url = app_credentials.key("uri").env_value(chart, "postgres-app-database-url")
    app_account = ServiceAccountRef(namespace=env.namespace, name=app_component.NAME)
    llm_ingress.LlmIngress(
        chart,
        "llm-ingress",
        env,
        placement=node_scheduling.HIL_OVH,
        registry_secret_name=image_automation.GITLAB_PULL_SECRET,
    ).add_platform_resources()
    egress.Egress(
        chart,
        "egress",
        env,
        database_url=Database.EGRESS.url(chart, namespace=env.namespace),
        runners=environment_pod.pods(env.namespace),
        placement=node_scheduling.HIL_OVH,
        registry_secret_name=image_automation.GITLAB_PULL_SECRET,
        upstream_ca_secrets=egress_upstream_ca_secrets,
        tls_passthrough_services=[
            history_service.service(env.namespace),
            llm_ingress.service(env.namespace),
            session_dispatcher.sessions_service(env.namespace),
            actions.service(env.namespace),
            docs.tls_service(env.namespace),
            policy_controller.tls_service(env.namespace),
        ],
    ).add_platform_resources()
    workload_pod.add_tool_config(chart, env)
    if env.threads:
        threads.Threads(
            chart,
            "threads",
            env,
            callers=[app_component.service(env.namespace).pods, actions.service(env.namespace).pods],
        )
    app_caller = {app_account: app_component.service(env.namespace).pods}
    history_delegation_actor = (
        ServiceAccountRef(namespace=env.namespace, name=actions.NAME)
        if actions.history_service_delegation_enabled(env)
        else None
    )
    control_plane_workload.add_service(chart, env)
    history_service.HistoryService(
        chart,
        "history-service",
        env,
        database_url=Database.HISTORY.url(chart, namespace=env.namespace),
        # The app reads Threads; History groups use the explicitly configured Action delegation actor.
        callers=app_caller | actions.history_service_callers(env),
        delegation_actor=history_delegation_actor,
        placement=node_scheduling.HIL_OVH,
        registry_secret_name=image_automation.GITLAB_PULL_SECRET,
    ).add_platform_resources()
    tool_peers = actions.configure_tools(
        chart,
        env,
        history_service.service(env.namespace),
        session_dispatcher.sessions_service(env.namespace),
        egress.admin(env.namespace),
    )
    if env.central_sampler is not None:
        central_sampler_workload.CentralSampler(
            chart,
            "central-sampler",
            env,
            tool_peers=tool_peers,
            database_url=Database.CENTRAL_SAMPLER.url(chart, namespace=env.namespace),
            placement=node_scheduling.HIL_OVH,
            registry_secret_name=image_automation.GITLAB_PULL_SECRET,
        ).add_platform_resources()
    app_component.App(
        chart,
        "app",
        env,
        database_url=app_database_url,
        placement=node_scheduling.HIL_OVH,
        registry_secret_name=image_automation.GITLAB_PULL_SECRET,
    ).add_platform_resources()
    frontend.Frontend(chart, "frontend", env).add_platform_resources()
    docs.Docs(chart, "docs", env)
    runner_scope = Construct(chart, "runner-sandbox")
    pod_setup = environment_pod.PodSetup(
        runner_scope,
        "pod-setup",
        env,
        image=environment_tools_image,
        image_pull_secret_names=workload_pod.PULL_SECRETS,
        codex_config_values=PRODUCTION_CONFIG,
    )
    if env.vm_environments:
        relay_settings = pod_setup.add_launcher_relay_settings(name="launcher-relay-egress-sidecar")
        launcher_relay.LauncherRelayPolicy(
            runner_scope,
            "launcher-relay",
            namespace=env.namespace,
            relay_template=pod_setup.add_launcher_relay_template(name="launcher-relay"),
            settings_config_map=relay_settings,
        )
        vm_config = ConfigMap(
            runner_scope,
            "environment-vm-config",
            metadata=ApiObjectMetadata(name=f"{environment_vm.NAME}-config", namespace=env.namespace),
            data=environment_guest.guest_config_data(env, codex_config_values=PRODUCTION_CONFIG),
        )
        environment_vm.VmSetup(
            runner_scope,
            "vm-setup",
            env,
            root_image=environment_vm.ROOT_IMAGE,
            config_map=vm_config,
            labels=environment_pod.ENVIRONMENT_RUNTIME_LABELS,
        )
    pod_setup.add_platform_resources(runner_scope)
    environment_controller.ControllerResources(
        chart, "controlplane", env, crossplane_provider_agentplane=crossplane_provider_agentplane.PODS
    ).add_platform_resources()
    runtime_gateway.RuntimeGateway(chart, "runtime-gateway", env)
    actions.Actions(
        chart,
        "actions",
        env,
        database_url=Database.ACTIONS.url(chart, namespace=env.namespace),
        history=history_service.service(env.namespace),
        dispatcher=session_dispatcher.sessions_service(env.namespace),
        egress=egress.admin(env.namespace),
        placement=node_scheduling.HIL_OVH,
        registry_secret_name=image_automation.GITLAB_PULL_SECRET,
    ).add_platform_resources()
    mcp_edge.McpEdge(
        chart,
        "mcp-edge",
        env,
        tool_peers=tool_peers,
        database_url=Database.MCP_EDGE.url(chart, namespace=env.namespace),
    ).add_platform_resources()
    github_observer.GitHubObserver(
        chart,
        "github-observer",
        env,
        database_url=Database.GITHUB_OBSERVER.url(chart, namespace=env.namespace),
        dispatcher=session_dispatcher.sessions_service(env.namespace),
        placement=node_scheduling.HIL_OVH,
        registry_secret_name=image_automation.GITLAB_PULL_SECRET,
    ).add_platform_resources()
    return chart
