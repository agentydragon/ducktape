"""Shared app settings and presets, parameterized by each environment's model routes and policies."""

from __future__ import annotations

from collections.abc import Iterable, Mapping
from pathlib import Path

from google.protobuf import struct_pb2
from google.protobuf.duration_pb2 import Duration
from more_itertools import one
from pydantic import AnyHttpUrl

from agentplane.app import config_pb2, public_config_pb2
from agentplane.net.peertls.config import (
    APP_URI,
    EGRESS_PROXY_URI,
    HISTORY_SERVICE_URI,
    POLICY_CONTROLLER_URI,
    SANDBOX_CONTROLLER_URI,
    SESSION_DISPATCHER_URI,
    THREADS_URI,
)
from agentplane.proto import session_pb2
from agentplane.sandboxes.runtimeconfig import catalog_pb2
from agentplane.sandboxes.runtimeconfig.model_catalog import WORKSPACE_ROOT, ModelCatalog, ModelOption, RouteGroup

# The names of the objects other modules create. `settings()` below grants the public-coder
# preset its selected baseline and execution policies, so it refers to them; each comes from the
# module that creates the policy answering to it, so a preset names a policy without repeating the
# string. The Pod execution environment a preset launches on is the caller's: `settings()` takes its name.
from cluster.cdk8s.agentplane import (
    egress,
    environment_service,
    history_service,
    policy_controller,
    runner_gateway,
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
from cluster.cdk8s.agentplane.model_selections import HarnessRoutes, chat_completions_id
from model_catalog.catalog import Provider, Route
from util.urls import HttpEndpointUrl

_THREAD_PRESET_PUBLIC_CODER_CODEX = "public-coder-codex"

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
    Provider.OLLAMA: "cluster Ollama",
    Provider.TABBYAPI: "TabbyAPI",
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

    def add_option(
        route: Route,
        model_id: str,
        display_name: str,
        reasoning_efforts: list[str] | None = None,
        replace_existing: bool = True,
    ) -> None:
        if not replace_existing and model_id in options:
            return
        options[model_id] = ModelOption(
            model=model_id,
            display_name=display_name,
            reasoning_efforts=reasoning_efforts if reasoning_efforts is not None else _reasoning_efforts(route, models),
            default_reasoning_effort=route.default_reasoning_effort,
        )
        option_routes[model_id] = route

    for route in models.all:
        add_option(route, route.id, route.display_name)

    harnesses = {
        session_pb2.HARNESS_CLAUDE: [route.id for route in models.claude],
        session_pb2.HARNESS_CODEX: [route.id for route in models.codex],
    }
    if central_sampler_enabled:
        sampler_ids = [route.id for route in models.central_sampler]
        for route in models.central_sampler_chat:
            model_id = chat_completions_id(route, models.central_sampler)
            add_option(
                route,
                model_id,
                f"{route.display_name} Chat Completions",
                reasoning_efforts=list(route.reasoning_efforts),
                replace_existing=False,
            )
            sampler_ids.append(model_id)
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
    return catalog_pb2.Catalog(
        models=model_catalog(models, central_sampler_enabled=central_sampler_enabled).config(),
        templates={
            template: catalog_pb2.TemplateRuntimeConfig(
                workspace_root=WORKSPACE_ROOT,
                workspace_provenance="DEPLOYMENT_CONFIG",
                workspace_root_enforced=True,
                creates_missing_cwd=True,
            )
            for template in templates
        },
    )


def write_service_timeouts(settings: config_pb2.Settings) -> None:
    """Write out the timeouts the app would otherwise default, so the file states each one it runs with."""
    settings.session_dispatcher_request_timeout.FromSeconds(20)
    settings.history_service_request_timeout.FromSeconds(20)
    settings.egress_admin_request_timeout.FromSeconds(5)
    settings.shutdown_drain_timeout.FromSeconds(5)


def thread_preset(
    *,
    title: str,
    harness: session_pb2.Harness,
    model: str,
    cwd: str = f"{WORKSPACE_ROOT}/{{session_id}}",
    reasoning_effort: str | None = None,
    instructions: str = "",
    setup_script: str = "",
) -> public_config_pb2.ThreadPreset:
    return public_config_pb2.ThreadPreset(
        title=title,
        harness=harness,
        model=model,
        cwd=cwd,
        reasoning_effort=reasoning_effort,
        instructions=instructions,
        setup_script=setup_script,
    )


def sandbox_preset(
    *,
    name: str,
    title: str,
    template: str,
    thread_preset: str,
    policy_sets: list[str] | None = None,
    bootstrap: str = "",
) -> public_config_pb2.SandboxPreset:
    return public_config_pb2.SandboxPreset(
        name=name,
        title=title,
        template=template,
        policy_sets=policy_sets,
        thread_preset=thread_preset,
        bootstrap=bootstrap,
    )


def sandbox_preset_named(settings: config_pb2.Settings, name: str) -> public_config_pb2.SandboxPreset:
    return one(preset for preset in settings.sandbox_preset_list if preset.name == name)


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
        sandbox_identity_metadata_key=identity_key,
        sandbox_identity_uid_metadata_key=identity_uid_key,
    )


def settings(
    *,
    namespace: str,
    sandbox_template: str,
    runtime_catalog: catalog_pb2.Catalog,
    thread_preset_codex_model: Route,
    connection_service_url: HttpEndpointUrl,
    action_federation: config_pb2.ActionFederation,
    public_coder_policy_sets: list[str],
    app_origin: str,
    oidc_issuer: str,
    electric_url: HttpEndpointUrl,
    frontend_config: public_config_pb2.FrontendConfig,
    thread_service_enabled: bool = False,
) -> config_pb2.Settings:
    configured = config_pb2.Settings(
        models=runtime_catalog.models,
        # App-owned launch-form presets. The browser expands one into editable concrete
        # template, policy, bootstrap, and SessionSpec fields; neither a Sandbox CR nor a
        # runner receives a preset name.
        thread_presets={
            _THREAD_PRESET_PUBLIC_CODER_CODEX: thread_preset(
                title="Public coder / Codex",
                harness=session_pb2.HARNESS_CODEX,
                model=thread_preset_codex_model.id,
                reasoning_effort="medium",
                instructions=_PUBLIC_CODER_INSTRUCTIONS,
            )
        },
        sandbox_preset_list=[
            sandbox_preset(
                name="public-coder",
                title="Public coder",
                template=sandbox_template,
                policy_sets=[
                    PACKAGES_POLICY,
                    GITHUB_AGENTYDRAGON_AGENT_POLICY,
                    GITHUB_CLONE_POLICY,
                    GITHUB_ACTIONS_LOGS_POLICY,
                    BUILDBUDDY_POLICY,
                    PUBLIC_CODER_VISUALS_POLICY,
                    *public_coder_policy_sets,
                ],
                thread_preset=_THREAD_PRESET_PUBLIC_CODER_CODEX,
                bootstrap=(
                    "marker=/state/workspaces/.agentplane-public-coder-ready\n"
                    "mkdir -p /state/workspaces\n"
                    'if [ ! -f "$marker" ]; then\n'
                    "  printf '%s\\n' 'public-coder workspace initialized' > \"$marker\"\n"
                    "fi\n"
                ),
            )
        ],
        new_sandbox_defaults=public_config_pb2.NewSandboxDefaults(wake_on_send=False),
        # Asked for each sandbox's recent decisions; the page shows the rules alone when it does not answer.
        egress_admin_url=str(AnyHttpUrl(egress.admin(namespace).url)),
        connection_service_url=str(connection_service_url),
        action_federation=action_federation,
        frontend_config=frontend_config,
        sandbox_namespace=namespace,
        session_dispatcher_target=runner_gateway.sessions_service(namespace).authority,
        policy_service_target=policy_controller.tls_service(namespace).authority,
        policy_service_tls=workload_tls.service_client_tls(POLICY_CONTROLLER_URI, client_uri=APP_URI),
        # Every in-cluster caller uses the app's mounted service SVID, so no peer names a bearer
        # token file.
        egress_admin_tls=workload_tls.service_client_tls(EGRESS_PROXY_URI, client_uri=APP_URI),
        session_dispatcher_tls=workload_tls.service_client_tls(SESSION_DISPATCHER_URI, client_uri=APP_URI),
        environment_service=config_pb2.EnvironmentServicePeer(
            target=environment_service.environments_service(namespace).authority,
            request_timeout=Duration(seconds=20),
            tls=workload_tls.service_client_tls(SANDBOX_CONTROLLER_URI, client_uri=APP_URI),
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
        electric_url=str(electric_url),
        oidc=oidc(issuer=oidc_issuer, public_base_url=app_origin),
    )
    write_service_timeouts(configured)
    return configured


def orchestration_presets(
    *,
    sandbox_presets: Iterable[public_config_pb2.SandboxPreset],
    thread_presets: Mapping[str, public_config_pb2.ThreadPreset],
) -> struct_pb2.Struct:
    """The app's presets as the orchestration_v1 executor's launch presets (orchestration_v1/presets.go)."""
    presets = struct_pb2.Struct()
    for sandbox in sandbox_presets:
        thread = thread_presets[sandbox.thread_preset]
        presets[sandbox.name] = {
            "title": sandbox.title,
            "launch": {
                "template": sandbox.template,
                "policy_sets": list(sandbox.policy_sets),
                "inbox_tags": list(sandbox.inbox_tags),
                "bootstrap": sandbox.bootstrap,
            },
            "create_session": {
                "spec": {
                    "harness": session_pb2.Harness.Name(thread.harness),
                    "model": thread.model,
                    "cwd": thread.cwd,
                    "reasoning_effort": thread.reasoning_effort,
                    "instructions": thread.instructions,
                },
                "setup_script": thread.setup_script,
            },
        }
    return presets
