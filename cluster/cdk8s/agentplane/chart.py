"""The objects a deployed Agentplane environment has, as one chart. `staging.chart` calls this and
adds its environment-only objects to what it returns; that is what generate_manifests (writes it to
disk) and the tests (synthesize it in memory via `cdk8s.Testing`) build.

The caller names the Pod execution environment the chart offers and the image it runs
(`environment_template_name`, `environment_tools_image`), plus any Secret a runner workload reads as a file
(`environment_runtime_key_files`). Workload service identities and each Runtime incarnation
use the Agentplane workload CA (`cluster_ca.WORKLOAD_ISSUER`).
"""

from __future__ import annotations

from collections.abc import Sequence

from cdk8s import ApiObjectMetadata, App, Chart
from cdk8s_plus_34 import ConfigMap
from constructs import Construct

from agentplane.net.peertls.config import CROSSPLANE_PROVIDER_AGENTPLANE_URI
from agentplane.subjects import ServiceAccountRef
from cluster.cdk8s import crossplane_provider_agentplane, namespaces, node_scheduling
from cluster.cdk8s.agentplane import (
    actions,
    app as app_component,
    central_sampler_workload,
    database,
    docs,
    egress,
    electric,
    environment_firecracker,
    environment_guest,
    environment_sandbox,
    environment_service,
    environment_vm,
    frontend,
    guest_contract,
    history_service,
    launcher_relay,
    llm_ingress,
    mcp_edge,
    notifications,
    runner_gateway,
    runner_gateway_workload,
    runtime_gateway,
    sandbox_controller,
    sandbox_pod,
    telemetry,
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
            # Runner Pods are Sandbox-owned, not Deployments. Static staging services opt in separately.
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
    environment_template_name: str,
    environment_tools_image: str,
    environment_runtime_key_files: Sequence[environment_sandbox.KeyFile] = (),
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
    electric.Electric(chart, "electric", env, placement=node_scheduling.HIL_OVH).add_platform_resources()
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
        runners=environment_sandbox.pods(env.namespace),
        placement=node_scheduling.HIL_OVH,
        registry_secret_name=image_automation.GITLAB_PULL_SECRET,
        upstream_ca_secrets=egress_upstream_ca_secrets,
        tls_passthrough_services=[
            history_service.service(env.namespace),
            llm_ingress.service(env.namespace),
            notifications.service(env.namespace),
            runner_gateway.sessions_service(env.namespace),
            environment_service.environments_service(env.namespace),
            actions.service(env.namespace),
            docs.tls_service(env.namespace),
        ],
    ).add_platform_resources()
    sandbox_pod.add_tool_config(chart, env)
    app_caller = {app_account: app_component.service(env.namespace).pods}
    orchestration_callers = actions.orchestration_callers(env)
    environment_delegation_actor = sandbox_controller.environment_service_delegation_actor(env)
    history_delegation_actor = (
        ServiceAccountRef(namespace=env.namespace, name=actions.NAME)
        if actions.history_service_delegation_enabled(env)
        else None
    )
    notifications_caller = {
        ServiceAccountRef(namespace=env.namespace, name=notifications.NAME): notifications.service(env.namespace).pods
    }
    runner_gateway_workload.add_service(chart, env)
    history_service.HistoryService(
        chart,
        "history-service",
        env,
        database_url=Database.HISTORY.url(chart, namespace=env.namespace),
        # The app reads Threads; notifications reads command receipts; orchestration keeps its direct grant and
        # History groups use the explicitly configured Action delegation actor.
        callers=app_caller | notifications_caller | orchestration_callers | actions.history_service_callers(env),
        delegation_actor=history_delegation_actor,
        placement=node_scheduling.HIL_OVH,
        registry_secret_name=image_automation.GITLAB_PULL_SECRET,
    ).add_platform_resources()
    if env.central_sampler is not None:
        central_sampler_workload.CentralSampler(
            chart,
            "central-sampler",
            env,
            database_url=Database.CENTRAL_SAMPLER.url(chart, namespace=env.namespace),
            placement=node_scheduling.HIL_OVH,
            registry_secret_name=image_automation.GITLAB_PULL_SECRET,
        ).add_platform_resources()
    app_component.App(
        chart,
        "app",
        env,
        electric=electric.service(env.namespace),
        database_url=app_database_url,
        placement=node_scheduling.HIL_OVH,
        registry_secret_name=image_automation.GITLAB_PULL_SECRET,
    ).add_platform_resources()
    frontend.Frontend(chart, "frontend", env).add_platform_resources()
    docs.Docs(chart, "docs", env)
    runner_scope = Construct(chart, "runner-sandbox")
    runner_template = environment_sandbox.EnvironmentSandboxTemplate(
        runner_scope,
        "runner-template",
        env,
        name=environment_template_name,
        image=environment_tools_image,
        key_files=environment_runtime_key_files,
        image_pull_secret_names=sandbox_pod.PULL_SECRETS,
        codex_config_values=PRODUCTION_CONFIG,
    )
    if env.vm_sandboxes:
        relay_settings = runner_template.add_launcher_relay_settings(name="launcher-relay-egress-sidecar")
        launcher_relay.LauncherRelayPolicy(
            runner_scope,
            "launcher-relay",
            namespace=env.namespace,
            relay_template=runner_template.add_launcher_relay_template(name="launcher-relay"),
            settings_config_map=relay_settings,
        )
        storage_class = env.vm_storage_class or runner_template.storage_class
        vm_config = ConfigMap(
            runner_scope,
            "environment-vm-config",
            metadata=ApiObjectMetadata(name=f"{environment_vm.NAME}-config", namespace=env.namespace),
            data=environment_guest.guest_config_data(
                env,
                gateway=launcher_relay.GUEST_GATEWAY,
                guest_contract=guest_contract.KUBEVIRT,
                codex_config_values=PRODUCTION_CONFIG,
            ),
        )
        environment_vm.EnvironmentVmTemplate(
            runner_scope,
            "environment-vm-template",
            env,
            template_name=environment_vm.NAME,
            root_image=environment_vm.ROOT_IMAGE,
            config_map=vm_config,
            labels=environment_sandbox.ENVIRONMENT_RUNTIME_LABELS,
            state_storage_class=storage_class,
            workspace_storage_class=storage_class,
        )
    if env.firecracker_sandboxes:
        environment_firecracker.EnvironmentFirecrackerTemplate(
            runner_scope,
            "firecracker-template",
            env,
            labels=environment_sandbox.ENVIRONMENT_RUNTIME_LABELS,
            storage_class=env.vm_storage_class or runner_template.storage_class,
            runner_image=environment_vm.RUNNER_DISK_IMAGE,
            image_pull_secret_names=sandbox_pod.PULL_SECRETS,
            codex_config_values=PRODUCTION_CONFIG,
        )
    runner_template.add_platform_resources(runner_scope)
    sandbox_controller.SandboxController(
        chart,
        "sandbox-controller",
        env,
        environments_image=f"{image_automation.GITLAB_REGISTRY}/agentplane-environments:unset",
        authority=sandbox_controller.environment_service_authority(
            env,
            launchers=orchestration_callers,
            operator_service_callers=sandbox_controller.OPERATOR_SERVICE_CALLERS,
            wake_service_callers=sandbox_controller.WAKE_SERVICE_CALLERS,
            delegate_to_actions=environment_delegation_actor is not None,
        ),
        runtime_proxy_readers=(),
        database_url=Database.ENVIRONMENTS.url(chart, namespace=env.namespace),
        template_writers={CROSSPLANE_PROVIDER_AGENTPLANE_URI},
        crossplane_provider_agentplane=crossplane_provider_agentplane.PODS,
        placement=node_scheduling.HIL_OVH,
        registry_secret_name=image_automation.GITLAB_PULL_SECRET,
    ).add_platform_resources()
    runtime_gateway.RuntimeGateway(chart, "runtime-gateway", env)
    actions.Actions(
        chart,
        "actions",
        env,
        database_url=Database.ACTIONS.url(chart, namespace=env.namespace),
        history=history_service.service(env.namespace),
        dispatcher=runner_gateway.sessions_service(env.namespace),
        environment_service_endpoint=(
            environment_service.environments_service(env.namespace)
            if actions.environment_service_required(env)
            else None
        ),
        placement=node_scheduling.HIL_OVH,
        registry_secret_name=image_automation.GITLAB_PULL_SECRET,
    ).add_platform_resources()
    mcp_edge.McpEdge(
        chart, "mcp-edge", env, database_url=Database.MCP_EDGE.url(chart, namespace=env.namespace)
    ).add_platform_resources()
    notifications.Notifications(
        chart,
        "notifications",
        env,
        database_url=Database.NOTIFICATIONS.url(chart, namespace=env.namespace),
        actions=actions.service(env.namespace),
        dispatcher=runner_gateway.sessions_service(env.namespace),
        callers=[app_component.service(env.namespace).pods],
        placement=node_scheduling.HIL_OVH,
        registry_secret_name=image_automation.GITLAB_PULL_SECRET,
    ).add_platform_resources()
    return chart
