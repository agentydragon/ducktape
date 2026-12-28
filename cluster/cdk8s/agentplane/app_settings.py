"""Shared app settings and presets, parameterized by each environment's model routes and policies."""

from __future__ import annotations

from pathlib import Path

from google.protobuf.duration_pb2 import Duration
from more_itertools import one
from pydantic import AnyHttpUrl

from agentplane.app import config_pb2, public_config_pb2
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.environments.runtimeconfig import catalog_pb2
from agentplane.controlplane.environments.runtimeconfig.model_catalog import (
    WORKSPACE_ROOT,
    ModelCatalog,
    ModelOption,
    RouteGroup,
)
from agentplane.net.peertls.config import (
    APP_URI,
    EGRESS_PROXY_URI,
    HISTORY_SERVICE_URI,
    POLICY_CONTROLLER_URI,
    SESSION_DISPATCHER_URI,
    THREADS_URI,
)
from agentplane.proto import database_pool_pb2, session_pb2

# The names of the objects other modules create. `settings()` below grants the public-coder
# preset its selected baseline and execution policies, so it refers to them; each comes from the
# module that creates the policy answering to it, so a preset names a policy without repeating the
# string. The Pod execution environment a preset launches on is the caller's: `settings()` takes its name.
from cluster.cdk8s.agentplane import (
    egress,
    history_service,
    policy_controller,
    session_dispatcher,
    threads,
    workload_tls,
)
from cluster.cdk8s.agentplane.egress import (
    BUILDBUDDY_POLICY,
    GITHUB_ACTIONS_LOGS_POLICY,
    GITHUB_AGENTYDRAGON_AGENT_POLICY,
    GITHUB_CLONE_POLICY,
    PACKAGES_POLICY,
    PUBLIC_CODER_VISUALS_POLICY,
)
from cluster.cdk8s.agentplane.model_selections import HarnessRoutes
from model_catalog.catalog import Provider, Route
from util.urls import HttpEndpointUrl

_SESSION_PRESET_PUBLIC_CODER_CODEX = "public-coder-codex"

# Agentplane stores one effort list per model across both harnesses, so a route both serve keeps
# only the efforts common to both.
_COMMON_HARNESS_REASONING_EFFORTS = frozenset(("low", "medium", "high"))

DUCKTAPE_PR_INSTRUCTIONS = Path(__file__).with_name("ducktape_pr_instructions.md").read_text(encoding="utf-8").strip()
_PUBLIC_CODER_INSTRUCTIONS = "\n\n".join(
    [
        Path(__file__).with_name("public_coder_instructions.md").read_text(encoding="utf-8").strip(),
        DUCKTAPE_PR_INSTRUCTIONS,
    ]
)

_PICKER_PROVIDER_NAMES = {
    Provider.ANTHROPIC_API: "Anthropic API",
    Provider.CHATGPT: "ChatGPT",
    Provider.OPENAI: "OpenAI API",
    Provider.ANTIGRAVITY: "Google Antigravity",
    Provider.BASALT: "Basalt",
}


def _reasoning_efforts(route: Route, models: HarnessRoutes) -> list[str]:
    efforts = route.reasoning_efforts
    if route in models.claude and route in models.codex:
        efforts = tuple(effort for effort in efforts if effort in _COMMON_HARNESS_REASONING_EFFORTS)
    return list(efforts)


def model_catalog(models: HarnessRoutes, *, central_sampler_enabled: bool = False) -> ModelCatalog:
    options: dict[str, ModelOption] = {}
    option_routes: dict[str, Route] = {}

    def add_option(route: Route, display_name: str) -> None:
        options[route.id] = ModelOption(
            model=route.id,
            display_name=display_name,
            reasoning_efforts=_reasoning_efforts(route, models),
            default_reasoning_effort=route.default_reasoning_effort,
        )
        option_routes[route.id] = route

    for route in models.all:
        add_option(route, route.display_name)

    harnesses = {
        session_pb2.HARNESS_CLAUDE: [route.id for route in models.claude],
        session_pb2.HARNESS_CODEX: [route.id for route in models.codex],
    }
    if central_sampler_enabled:
        sampler_ids = [route.id for route in models.central_sampler]
        for route in models.central_sampler_chat:
            if route.id in options:
                raise ValueError(f"Duplicate Chat Completions route: {route.id}")
            add_option(route, f"{route.display_name} Chat Completions")
            sampler_ids.append(route.id)
        harnesses[session_pb2.HARNESS_CENTRAL_SAMPLER] = sampler_ids
    grouped_models: dict[Provider, list[str]] = {}
    for model_id, route in option_routes.items():
        grouped_models.setdefault(route.upstream.provider, []).append(model_id)
    return ModelCatalog(
        models=list(options.values()),
        route_groups=[
            RouteGroup(id=provider.value, display_name=_PICKER_PROVIDER_NAMES[provider], models=model_ids)
            for provider, model_ids in grouped_models.items()
        ],
        harnesses=harnesses,
    )


def runtime_catalog(
    models: HarnessRoutes, *, templates: tuple[str, ...], central_sampler_enabled: bool = False
) -> catalog_pb2.Catalog:
    """Publish runtime choices and workspace guidance only for rendered templates. Every template's
    Runtime enforces `WORKSPACE_ROOT` (`workspace_root` in its configuration)."""
    guidance = catalog_pb2.TemplateRuntimeConfig(
        workspace_root=WORKSPACE_ROOT,
        workspace_provenance="DEPLOYMENT_CONFIG",
        workspace_root_enforced=True,
        creates_missing_cwd=True,
    )
    return catalog_pb2.Catalog(
        models=model_catalog(models, central_sampler_enabled=central_sampler_enabled).config(),
        templates=dict.fromkeys(templates, guidance),
        typed_specs=guidance,
    )


def write_service_timeouts(settings: config_pb2.Settings) -> None:
    """Write out the timeouts the app would otherwise default, so the file states each one it runs with."""
    settings.session_dispatcher_request_timeout.FromSeconds(20)
    settings.history_service_request_timeout.FromSeconds(20)
    settings.egress_admin_request_timeout.FromSeconds(5)
    settings.shutdown_drain_timeout.FromSeconds(5)


# The size every preset starts with.
PRESET_POD = environment_service_pb2.KubernetesPod(
    resources=environment_service_pb2.KubernetesResourceRequirements(
        requests=environment_service_pb2.KubernetesResources(cpu="250m", memory="1Gi", ephemeral_storage="2Gi"),
        limits=environment_service_pb2.KubernetesResources(cpu="2", memory="8Gi"),
    )
)


def session_preset(
    *,
    title: str,
    harness: session_pb2.Harness,
    model: str,
    cwd: str = f"{WORKSPACE_ROOT}/{{session_id}}",
    reasoning_effort: str | None = None,
    instructions: str = "",
    setup_script: str = "",
) -> public_config_pb2.SessionPreset:
    return public_config_pb2.SessionPreset(
        title=title,
        harness=harness,
        model=model,
        cwd=cwd,
        reasoning_effort=reasoning_effort,
        instructions=instructions,
        setup_script=setup_script,
    )


def environment_preset(
    *,
    name: str,
    template: str,
    kubernetes_pod: environment_service_pb2.KubernetesPod,
    session_preset: str,
    policy_sets: list[str] | None = None,
) -> public_config_pb2.EnvironmentPreset:
    """`template` and the title are only for the app before #28774 (public_config.proto CLEANUP)."""
    return public_config_pb2.EnvironmentPreset(
        name=name,
        title=name,
        template=template,
        kubernetes_pod=kubernetes_pod,
        policy_sets=policy_sets,
        session_preset=session_preset,
    )


def environment_preset_named(settings: config_pb2.Settings, name: str) -> public_config_pb2.EnvironmentPreset:
    return one(preset for preset in settings.environment_preset_list if preset.name == name)


def oidc(*, issuer: str, public_base_url: str, static_ed25519_keys: list[str] | None = None) -> config_pb2.Oidc:
    return config_pb2.Oidc(
        issuer=issuer,
        public_base_url=public_base_url,
        session_max=Duration(seconds=604800),
        session_idle=Duration(seconds=86400),
        session_activity_step=Duration(seconds=300),
        token_renew_before=Duration(seconds=30),
        static_ed25519_keys=static_ed25519_keys,
    )


def langfuse_search(
    *, base_url: HttpEndpointUrl, project_id: str, identity_key: str, identity_uid_key: str
) -> public_config_pb2.LangfuseSearch:
    return public_config_pb2.LangfuseSearch(
        base_url=str(base_url),
        project_id=project_id,
        session_metadata_key="attributes.litellm.metadata.spend_logs_metadata.agentplane.session_id",
        environment_identity_metadata_key=identity_key,
        environment_identity_uid_metadata_key=identity_uid_key,
    )


def settings(
    *,
    namespace: str,
    sandbox_template: str,
    runtime_catalog: catalog_pb2.Catalog,
    session_preset_codex_model: Route,
    connection_service_url: HttpEndpointUrl,
    action_federation: config_pb2.ActionFederation,
    public_coder_policy_sets: list[str],
    app_origin: str,
    oidc_issuer: str,
    frontend_config: public_config_pb2.FrontendConfig,
    thread_service_enabled: bool = False,
) -> config_pb2.Settings:
    configured = config_pb2.Settings(
        database_pool=database_pool_pb2.DatabasePool(max_open=16, max_idle=8),
        session_page_size=200,
        notice_page_size=100,
        models=runtime_catalog.models,
        # App-owned launch-form presets. The browser expands one into editable concrete
        # backend, policy, and SessionSpec fields; neither a Sandbox CR nor a
        # runner receives a preset name.
        session_presets={
            _SESSION_PRESET_PUBLIC_CODER_CODEX: session_preset(
                title="Public coder / Codex",
                harness=session_pb2.HARNESS_CODEX,
                model=session_preset_codex_model.id,
                reasoning_effort="medium",
                instructions=_PUBLIC_CODER_INSTRUCTIONS,
            )
        },
        environment_preset_list=[
            environment_preset(
                name="public-coder",
                template=sandbox_template,
                kubernetes_pod=PRESET_POD,
                policy_sets=[
                    PACKAGES_POLICY,
                    GITHUB_AGENTYDRAGON_AGENT_POLICY,
                    GITHUB_CLONE_POLICY,
                    GITHUB_ACTIONS_LOGS_POLICY,
                    BUILDBUDDY_POLICY,
                    PUBLIC_CODER_VISUALS_POLICY,
                    *public_coder_policy_sets,
                ],
                session_preset=_SESSION_PRESET_PUBLIC_CODER_CODEX,
            )
        ],
        new_environment_defaults=public_config_pb2.NewEnvironmentDefaults(wake_on_send=False),
        # Asked for each sandbox's recent decisions; the page shows the rules alone when it does not answer.
        egress_admin_url=str(AnyHttpUrl(egress.admin(namespace).url)),
        connection_service_url=str(connection_service_url),
        action_federation=action_federation,
        frontend_config=frontend_config,
        sandbox_namespace=namespace,
        session_dispatcher_target=session_dispatcher.sessions_service(namespace).authority,
        policy_service_target=policy_controller.tls_service(namespace).authority,
        policy_service_tls=workload_tls.service_client_tls(POLICY_CONTROLLER_URI, client_uri=APP_URI),
        # Every in-cluster caller uses the app's mounted service SVID, so no peer names a bearer
        # token file.
        egress_admin_tls=workload_tls.service_client_tls(EGRESS_PROXY_URI, client_uri=APP_URI),
        session_dispatcher_tls=workload_tls.service_client_tls(SESSION_DISPATCHER_URI, client_uri=APP_URI),
        environment_service=config_pb2.EnvironmentServicePeer(
            target=session_dispatcher.sessions_service(namespace).authority,
            request_timeout=Duration(seconds=20),
            tls=workload_tls.service_client_tls(SESSION_DISPATCHER_URI, client_uri=APP_URI),
        ),
        thread_service=config_pb2.ThreadServicePeer(
            target=threads.service(namespace).authority,
            tls=workload_tls.service_client_tls(THREADS_URI, client_uri=APP_URI),
        )
        if thread_service_enabled
        else None,
        history_service_target=history_service.service(namespace).authority,
        history_service_tls=workload_tls.service_client_tls(HISTORY_SERVICE_URI, client_uri=APP_URI),
        listen_address="0.0.0.0:8080",
        oidc=oidc(issuer=oidc_issuer, public_base_url=app_origin),
    )
    write_service_timeouts(configured)
    return configured
