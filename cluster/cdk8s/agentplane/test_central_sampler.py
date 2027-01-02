"""The optional Central Sampler's cross-service contracts and policies."""

from __future__ import annotations

import json
from collections.abc import Callable
from dataclasses import replace
from pathlib import PurePosixPath
from typing import Any

import pytest
import pytest_bazel
from cdk8s import App, Chart
from cdk8s_plus_34 import ConfigMap, EnvValue
from google.protobuf import duration_pb2, json_format
from more_itertools import one

from agentplane.net.peertls.config import (
    CENTRAL_SAMPLER_URI,
    HISTORY_SERVICE_URI,
    LLM_INGRESS_URI,
    POLICY_CONTROLLER_URI,
    SESSION_DISPATCHER_URI,
    SESSIONS_URI,
)
from agentplane.proto import session_pb2
from agentplane.sampler import config_pb2
from cluster.cdk8s.agentplane import (
    central_sampler,
    central_sampler_workload,
    history_service,
    llm_ingress,
    mounted_settings,
    policy_controller,
    session_dispatcher,
    staging,
    workload_tls,
)
from cluster.cdk8s.agentplane.codex_models import codex_auto_compact_tokens
from cluster.cdk8s.agentplane.model_selections import STAGING_APP_MODELS
from cluster.cdk8s.secret_ref import SecretRef
from cluster.cdk8s.testing.manifests import find_resource
from model_catalog.catalog import (
    BASALT_CONTEXT_TOKENS,
    BASALT_MUSE,
    BASALT_QWEN4_ABLITERATED,
    GPT6_3_ASTRA_RESPONSES,
    OPENAI_API_ROUTES,
    QWEN4_OUTPUT_TOKENS,
    Provider,
    TokenLimits,
)


def _admits(policy: dict[str, Any], *, source: str, port: int) -> bool:
    return any(
        any(
            peer.get("matchLabels", {}).get("app.kubernetes.io/name") == source
            for peer in rule.get("fromEndpoints", [])
        )
        and any(
            str(port) == allowed["port"]
            for port_group in rule.get("toPorts", [])
            for allowed in port_group.get("ports", [])
        )
        for rule in policy.get("ingress", [])
    )


def test_code_mode_supervisor_uses_its_own_database_and_health_settings(
    staging_manifests: list[dict[str, Any]],
) -> None:
    deployment = find_resource(staging_manifests, "Deployment", central_sampler.NAME)
    pod = deployment["spec"]["template"]["spec"]
    containers = {container["name"]: container for container in pod["containers"]}
    supervisor = containers[central_sampler.SUPERVISOR_NAME]
    env = {entry["name"]: entry for entry in supervisor["env"]}
    assert env["AGENTPLANE_CODE_MODE_SUPERVISOR_DATABASE_URL"]["valueFrom"]["secretKeyRef"] == {
        "key": "uri",
        "name": "postgres-code-mode-supervisor",
    }
    assert "AGENTPLANE_CENTRAL_SAMPLER_DATABASE_URL" not in env
    assert all(
        entry["name"] != "AGENTPLANE_CODE_MODE_SUPERVISOR_DATABASE_URL"
        for entry in containers[central_sampler.NAME]["env"]
    )
    config_path = PurePosixPath(env["AGENTPLANE_CODE_MODE_SUPERVISOR_CONFIG"]["value"])
    mount = one(m for m in supervisor["volumeMounts"] if m["mountPath"] == str(config_path.parent))
    assert mount["readOnly"]
    volume = one(v for v in pod["volumes"] if v["name"] == mount["name"])
    config_map = find_resource(staging_manifests, "ConfigMap", volume["configMap"]["name"])
    config = json.loads(config_map["data"][config_path.name])
    assert config["worker_path"] == "/usr/local/bin/code_mode_worker"
    limits = config["limits"]
    sampler_config = json.loads(mounted_settings.central_sampler_json(staging_manifests))
    assert sampler_config["code_mode_supervisor_database_role"] == "code_mode_supervisor"
    assert sampler_config["code_mode_pool_reader"]["recovery_batch"] == 16
    assert sampler_config["code_mode_pool_reader"]["max_event_window"] == 32
    parsed = json_format.ParseDict(sampler_config, config_pb2.Settings())
    assert parsed.code_mode_cell_limits.heap_bytes == 16 << 20
    assert parsed.code_mode_cell_limits.external_bytes == 1 << 20
    assert parsed.code_mode_cell_limits.run_time.seconds == 120
    assert parsed.code_mode_pool_calls.max_in_flight == 8
    assert parsed.code_mode_pool_calls.rescan_interval.seconds == 1
    cell = parsed.code_mode_cell_limits
    assert limits["max_live_cells"] == limits["max_live_cells_per_session"] == 12
    assert limits["max_event_bytes"] == limits["max_output_batch_bytes"] == 8 << 20
    assert limits["max_worker_message_bytes"] == 9 << 20
    assert limits["cell_max_unread_output_bytes"] == cell.unread_output_bytes == 16 << 20
    assert config["health_listen"] == f"0.0.0.0:{supervisor['readinessProbe']['grpc']['port']}"
    assert "service" not in supervisor["readinessProbe"]["grpc"]
    assert "livenessProbe" not in supervisor
    assert pod["securityContext"]["seccompProfile"] == {"type": "RuntimeDefault"}
    security = supervisor["securityContext"]
    assert (security["runAsUser"], security["runAsGroup"]) == (1000, 1000)
    assert security["runAsNonRoot"]
    assert not security["allowPrivilegeEscalation"]
    assert security["capabilities"]["drop"] == ["ALL"]


def test_code_mode_cutover_only_changes_backend(
    staging_manifests: list[dict[str, Any]], scratch_app_factory: Callable[[], App]
) -> None:
    pool_settings = json.loads(mounted_settings.central_sampler_json(staging_manifests))
    stdio_manifests = staging.chart(scratch_app_factory(), staging.environment()).to_json()
    stdio_settings = json.loads(mounted_settings.central_sampler_json(stdio_manifests))
    assert pool_settings.pop("code_mode_backend") == "CODE_MODE_BACKEND_POSTGRES_POOL"
    assert pool_settings == stdio_settings


def test_history_export_destination_metrics(staging_manifests: list[dict[str, Any]]) -> None:
    deployment = find_resource(staging_manifests, "Deployment", history_service.NAME)
    container = one(deployment["spec"]["template"]["spec"]["containers"])
    env = {entry["name"]: entry.get("value") for entry in container["env"]}
    assert env["OTEL_SERVICE_NAME"] == "history-service"
    assert env["OTEL_METRICS_EXPORTER"] == "otlp"
    assert env["OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE"] == "cumulative"
    assert env["OTEL_EXPORTER_OTLP_PROTOCOL"] == "grpc"
    assert env["OTEL_EXPORTER_OTLP_ENDPOINT"]


@pytest.mark.parametrize(
    ("deployment_name", "exports_runtime_metrics"),
    [
        ("app", True),
        ("llm-ingress", True),
        ("controlplane", True),
        # A ServiceMonitor already scrapes the standard Go and process collectors from these `/metrics`.
        ("mcp-edge", False),
        ("policy-controller", False),
    ],
)
def test_go_runtime_metrics_have_one_source_per_service(
    staging_manifests: list[dict[str, Any]], deployment_name: str, exports_runtime_metrics: bool
) -> None:
    deployment = find_resource(staging_manifests, "Deployment", deployment_name)
    env = {
        entry["name"]: entry.get("value") for entry in one(deployment["spec"]["template"]["spec"]["containers"])["env"]
    }
    assert (env.get("OTEL_METRICS_EXPORTER") == "otlp") is exports_runtime_metrics
    if exports_runtime_metrics:
        assert env["OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE"] == "cumulative"
        assert env["OTEL_EXPORTER_OTLP_ENDPOINT"]


def test_central_sampler_workload_and_cross_service_grants(staging_manifests: list[dict[str, Any]]) -> None:
    namespace = staging.ENV.namespace
    assert find_resource(staging_manifests, "Database", "central-sampler")["spec"]["databaseReclaimPolicy"] == "retain"
    deployment = find_resource(staging_manifests, "Deployment", central_sampler.NAME)
    pod = deployment["spec"]["template"]["spec"]
    assert deployment["spec"]["replicas"] == 2
    assert deployment["spec"]["strategy"] == {
        "rollingUpdate": {"maxSurge": 0, "maxUnavailable": 1},
        "type": "RollingUpdate",
    }
    container = one(container for container in pod["containers"] if container["name"] == central_sampler.NAME)
    assert container["startupProbe"]["grpc"]["port"] == central_sampler.HEALTH_PORT
    serving_certificate = find_resource(staging_manifests, "Certificate", f"{central_sampler.NAME}-workload")
    assert serving_certificate["spec"]["uris"] == [CENTRAL_SAMPLER_URI]
    env = {entry["name"]: entry for entry in container["env"]}
    assert env["OTEL_METRICS_EXPORTER"]["value"] == "otlp"
    assert env["OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE"]["value"] == "cumulative"
    database = env["AGENTPLANE_CENTRAL_SAMPLER_DATABASE_URL"]["valueFrom"]["secretKeyRef"]
    assert database == {"key": "uri", "name": "postgres-central-sampler"}

    config = json.loads(mounted_settings.central_sampler_json(staging_manifests))
    assert "environment_namespace" not in config
    assert config["code_mode_backend"] == "CODE_MODE_BACKEND_POSTGRES_POOL"
    assert config["code_mode_pool_reader"] == {
        "recovery_batch": 16,
        "max_event_window": 32,
        "result_retention": {
            "max_uncollected_age": "3600s",
            "uncollected_bytes_per_session": 8 << 20,
            "sweep_interval": "60s",
            "sessions_per_sweep": 32,
            "cells_per_session": 32,
        },
    }
    assert config["code_mode_supervisor_database_role"] == "code_mode_supervisor"
    assert {container["name"] for container in pod["containers"]} == {
        central_sampler.NAME,
        central_sampler.SUPERVISOR_NAME,
    }
    assert config["code_mode_host"] == "/usr/local/bin/codex-code-mode-host"
    assert config["history_export_page_entries"] == 512
    assert config["history_export_pages_per_turn"] == 4
    assert "service_callers" not in config
    callers = config["service_caller_methods"]["callers"]
    assert set(callers) == {SESSIONS_URI}
    assert set(callers[SESSIONS_URI]["methods"]) == {
        "/agentplane.harness_host.HarnessHost/ChangeModel",
        "/agentplane.harness_host.HarnessHost/ChangeReasoningEffort",
        "/agentplane.harness_host.HarnessHost/CreateSession",
        "/agentplane.harness_host.HarnessHost/InterruptTurn",
        "/agentplane.harness_host.HarnessHost/ListSessions",
        "/agentplane.harness_host.HarnessHost/SubmitInput",
        "/agentplane.harness_host.HarnessHost/WatchSessions",
    }
    assert "admin_service_callers" not in config
    peers = config["actions"]["tool_peers"]
    assert peers == mounted_settings.mcp_edge(staging_manifests)["tool_peers"]
    assert {"threads", "sessions", "history"} <= {peer["group"] for peer in peers}
    assert mounted_settings.threads(staging_manifests)["service_delegation"]["tool_hosts"]
    assert config["health_listen"] == f"0.0.0.0:{central_sampler.HEALTH_PORT}"
    assert config["rpc"] == {
        "listen_address": f"0.0.0.0:{central_sampler.PORT}",
        "tls": {"cert_file": workload_tls.CERT_FILE, "key_file": workload_tls.KEY_FILE},
        "spiffe": {"ca_file": workload_tls.TRUST_BUNDLE_FILE},
    }
    assert config["platform_instructions"]
    assert {route: model["extra_headers"] for route, model in config["models"].items() if "extra_headers" in model} == {
        route.id: {"x-codex-exclude": "tools,usage.attribution"}
        for route in STAGING_APP_MODELS.central_sampler
        if route.upstream.provider in (Provider.CHATGPT, Provider.OPENAI)
    }
    chat_models = [model for model in config["models"].values() if model["api"] == "chat_completions"]
    assert chat_models
    assert all("chat_compaction" in model for model in chat_models)
    assert {model_id for model_id, model in config["models"].items() if "chat_sampling" in model} == {
        route.id for route in STAGING_APP_MODELS.central_sampler_chat
    }
    qwen = config["models"][BASALT_QWEN4_ABLITERATED.id]
    assert qwen["chat_sampling"].items() >= {"top_p": 0.95, "top_k": 20}.items()
    expected_context_groups = {
        "antigravity-gemini-flash": [
            "antigravity/ant-messages/gemini-3-flash",
            "antigravity/ant-messages/gemini-3.5-flash-lite",
        ],
        "chatgpt-sub-gpt6": [
            "chatgpt-sub/oai-responses/gpt-6-luna",
            "chatgpt-sub/oai-responses/gpt-6.2-sol",
            "chatgpt-sub/oai-responses/gpt-6.1-terra",
        ],
    }
    assert config["context_compatibility_route_groups"] == {
        group: {"routes": routes} for group, routes in expected_context_groups.items()
    }
    assert "gateway" not in config
    assert config["identity_executor"]["target"] == session_dispatcher.sessions_service(namespace).authority
    llm_connection = config["connections"]["llm-ingress"]
    llm_service = llm_ingress.service(namespace)
    assert llm_connection["base_url"] == f"https://{llm_service.authority}"
    assert llm_connection["auth"] == {"agentplane_ingress": {}}
    volumes = {volume["name"]: volume for volume in pod["volumes"]}
    mounts = {PurePosixPath(m["mountPath"]): volumes[m["name"]] for m in container["volumeMounts"]}
    for tls, server_uri in (
        (config["history_tls"], HISTORY_SERVICE_URI),
        (config["identity_executor"]["tls"], SESSION_DISPATCHER_URI),
        (llm_connection["tls"], LLM_INGRESS_URI),
    ):
        assert tls["server_uri"] == server_uri
        assert tls["client_uri"] == serving_certificate["spec"]["uris"][0]
        assert tls["ca_file"] == config["rpc"]["spiffe"]["ca_file"]
        assert "configMap" in mounts[PurePosixPath(tls["ca_file"]).parent]
        for field in ("cert_file", "key_file"):
            path = PurePosixPath(tls[field])
            assert mounts[path.parent]["secret"]["secretName"] == serving_certificate["spec"]["secretName"]
    assert all(
        "credential" not in method
        for connection in config["connections"].values()
        for method in connection["auth"].values()
    )

    gateway = mounted_settings.sessions(staging_manifests)
    target = gateway["central_sampler"]
    assert target["target"] == central_sampler.service(namespace).authority
    assert target["tls"]["server_uri"] == CENTRAL_SAMPLER_URI
    assert target["tls"]["client_uri"] == SESSIONS_URI
    for field in ("cert_file", "key_file", "ca_file"):
        assert target["tls"][field] == gateway["gateway_tls"][field]

    app_config = mounted_settings.app(staging_manifests)
    assert app_config["policy_service_target"] == policy_controller.tls_service(namespace).authority
    assert app_config["policy_service_tls"]["server_uri"] == POLICY_CONTROLLER_URI
    search = app_config["frontend_config"]["langfuse_search"]
    assert (
        search["environment_identity_metadata_key"]
        == "attributes.litellm.metadata.spend_logs_metadata.agentplane.identity"
    )
    assert search["environment_identity_uid_metadata_key"] == (
        "attributes.litellm.metadata.spend_logs_metadata.agentplane.identity_uid"
    )

    history = mounted_settings.history(staging_manifests)
    assert history["ingress"]["commit_entry_limit"] == 512
    assert history["ingress"]["commit_byte_limit"] == 4 << 20
    assert history["ingress"]["frame_queue_limit"] == 16
    assert serving_certificate["spec"]["uris"] == [history["ingress"]["sampler_service_actor"]]
    llm = mounted_settings.llm_ingress(staging_manifests)
    assert llm["central_sampler_services"] == [serving_certificate["spec"]["uris"][0]]
    baggage = {field["key"]: field for field in llm["attribution"]["baggage"]}
    prefix = "litellm.metadata.spend_logs_metadata.agentplane."
    assert baggage[prefix + "identity"]["claim"] == "VERIFIED_CLAIM_IDENTITY"
    assert baggage[prefix + "identity_uid"]["claim"] == "VERIFIED_CLAIM_IDENTITY_UID"
    assert baggage[prefix + "step_id"]["claim"] == "VERIFIED_CLAIM_STEP_ID"
    assert baggage[prefix + "attempt_id"]["claim"] == "VERIFIED_CLAIM_ATTEMPT_ID"
    assert baggage[prefix + "attempt_no"]["claim"] == "VERIFIED_CLAIM_ATTEMPT_NO"

    environments = find_resource(staging_manifests, "CiliumNetworkPolicy", "embedded-api")["spec"]
    assert not _admits(environments, source=central_sampler.NAME, port=8082)
    runtime = find_resource(staging_manifests, "CiliumNetworkPolicy", "runtime-gateway")["spec"]
    assert not _admits(runtime, source=central_sampler.NAME, port=8082)

    sampler_policy = find_resource(staging_manifests, "CiliumNetworkPolicy", central_sampler.NAME)["spec"]
    assert not _admits(sampler_policy, source=session_dispatcher.NAME, port=8080)
    assert _admits(
        find_resource(staging_manifests, "CiliumNetworkPolicy", "controlplane-sampler")["spec"],
        source=session_dispatcher.NAME,
        port=central_sampler.PORT,
    )
    assert not _admits(
        find_resource(staging_manifests, "CiliumNetworkPolicy", session_dispatcher.NAME)["spec"],
        source=central_sampler.NAME,
        port=session_dispatcher.sessions_service(namespace).pod_port,
    )
    assert _admits(
        find_resource(staging_manifests, "CiliumNetworkPolicy", history_service.NAME)["spec"],
        source=central_sampler.NAME,
        port=history_service.service(namespace).pod_port,
    )
    assert _admits(
        find_resource(staging_manifests, "CiliumNetworkPolicy", "llm-ingress")["spec"],
        source=central_sampler.NAME,
        port=llm_ingress.service(namespace).pod_port,
    )


def test_direct_anthropic_connection_mounts_its_key_and_opens_only_its_host(scratch_chart: Chart) -> None:
    sampler = staging.ENV.central_sampler
    assert sampler is not None
    credential = PurePosixPath("/var/run/secrets/test-anthropic/api-key")
    configured = replace(
        sampler,
        code_mode_supervisor=None,
        connections={
            **sampler.connections,
            "anthropic-api": config_pb2.Connection(
                base_url="https://api.anthropic.com",
                auth=config_pb2.Auth(anthropic_api_key=config_pb2.AnthropicApiKeyAuth(credential_file=str(credential))),
            ),
        },
        connection_credentials={
            "anthropic-api": SecretRef(namespace=staging.ENV.namespace, name="test-anthropic-key").key("api-key")
        },
    )
    central_sampler_workload.CentralSampler(
        scratch_chart,
        "sampler",
        replace(staging.ENV, central_sampler=configured),
        database_url=EnvValue.from_value("postgresql://test.invalid/sampler"),
    ).add_platform_resources()
    manifests = scratch_chart.to_json()
    deployment = find_resource(manifests, "Deployment", central_sampler.NAME)
    container = one(deployment["spec"]["template"]["spec"]["containers"])
    volumes = {volume["name"]: volume for volume in deployment["spec"]["template"]["spec"]["volumes"]}
    mount = one(m for m in container["volumeMounts"] if m["mountPath"] == str(credential.parent))
    assert mount["readOnly"]
    assert "subPath" not in mount
    secret = volumes[mount["name"]]["secret"]
    assert secret["secretName"] == "test-anthropic-key"
    assert {"key": "api-key", "path": credential.name} in secret["items"]
    # The sampler rereads the key on each request, so a rotated key must not roll the Deployment.
    excluded = deployment["metadata"]["annotations"]["secrets.exclude.reloader.stakater.com/reload"].split(",")
    assert excluded == ["test-anthropic-key"]
    sampler_policy = find_resource(manifests, "CiliumNetworkPolicy", central_sampler.NAME)["spec"]
    anthropic_egress = one(rule for rule in sampler_policy["egress"] if "toFQDNs" in rule)
    assert anthropic_egress["toFQDNs"] == [{"matchName": "api.anthropic.com"}]
    assert anthropic_egress["toPorts"] == [
        {"ports": [{"port": "443", "protocol": "TCP"}], "serverNames": ["api.anthropic.com"]}
    ]


def test_central_sampler_runtime_options_are_configured(scratch_chart: Chart) -> None:
    sampler = staging.ENV.central_sampler
    assert sampler is not None
    configured = replace(
        sampler,
        code_mode_supervisor=None,
        turn_timeout=duration_pb2.Duration(seconds=123),
        tool_budgets=config_pb2.ToolBudgets(
            foreground_yield_ms=625,
            background_yield_ms=7250,
            view_image_bytes=2048,
            prompt_image_input_bytes=4096,
            code_mode_default_output_tokens=1234,
        ),
        provider_batch_events=17,
        provider_read_buffer_bytes=8192,
    )
    env = replace(staging.ENV, central_sampler=configured)
    central_sampler_workload.CentralSampler(
        scratch_chart, "sampler", env, database_url=EnvValue.from_value("postgresql://test.invalid/sampler")
    )
    settings_map = one(
        construct
        for construct in scratch_chart.node.find_all()
        if isinstance(construct, ConfigMap) and construct.name == "central-sampler-settings"
    )
    config = json.loads(settings_map.data["settings.json"])
    assert "code_mode_pool_reader" in config
    assert "code_mode_supervisor_database_role" not in config
    assert config["turn_timeout"] == "123s"
    assert config["tool_budgets"] == {
        "foreground_yield_ms": 625,
        "background_yield_ms": 7250,
        "view_image_bytes": 2048,
        "prompt_image_input_bytes": 4096,
        "code_mode_default_output_tokens": 1234,
    }
    assert config["provider_batch_events"] == 17
    assert config["provider_read_buffer_bytes"] == 8192


def test_code_mode_supervisor_login_sets_the_role_without_a_pool_reader(scratch_chart: Chart) -> None:
    stdio = staging.environment()
    sampler = stdio.central_sampler
    assert sampler is not None
    env = replace(
        stdio,
        central_sampler=replace(
            sampler,
            code_mode_pool_reader=None,
            code_mode_cell_limits=None,
            code_mode_pool_calls=None,
            code_mode_supervisor=None,
        ),
    )
    central_sampler_workload.CentralSampler(
        scratch_chart,
        "sampler",
        env,
        database_url=EnvValue.from_value("postgresql://test.invalid/sampler"),
        code_mode_supervisor_login=True,
    )
    config = json.loads(mounted_settings.central_sampler_json(scratch_chart.to_json()))
    assert "code_mode_pool_reader" not in config
    assert config["code_mode_supervisor_database_role"] == "code_mode_supervisor"


def test_staging_picker_and_presets_offer_models_the_harness_can_run() -> None:
    assert staging.ENV.app is not None
    assert staging.ENV.central_sampler is not None
    app = staging.ENV.app.config
    sampler = staging.ENV.central_sampler.models
    harnesses = app.models.harnesses
    assert set(harnesses["HARNESS_CENTRAL_SAMPLER"]) == set(sampler)
    assert set(harnesses["HARNESS_CLAUDE"]) <= set(sampler)
    assert set(harnesses["HARNESS_CODEX"]) < set(sampler)
    for model_id, model in sampler.items():
        if model.api == "chat_completions":
            assert model_id not in harnesses["HARNESS_CLAUDE"]
            if model_id != model.provider_model:
                assert model_id not in harnesses["HARNESS_CODEX"]
    options = {option.model: option for option in app.models.models}
    for name, preset in app.session_presets.items():
        assert preset.model in harnesses[session_pb2.Harness.Name(preset.harness)], name
        if preset.HasField("reasoning_effort"):
            assert preset.reasoning_effort in options[preset.model].reasoning_efforts, name
    for option in app.models.models:
        if option.model in sampler:
            assert set(option.reasoning_efforts) <= set(sampler[option.model].reasoning_efforts)


def test_staging_persistent_effort_matches_the_responses_route(staging_manifests: list[dict[str, Any]]) -> None:
    route = GPT6_3_ASTRA_RESPONSES.id
    catalog = mounted_settings.app(staging_manifests)["models"]
    assert {option["model"] for option in catalog["models"] if "persistent" in option["reasoning_efforts"]} == {route}
    assert route in catalog["harnesses"]["HARNESS_CODEX"]
    assert route in catalog["harnesses"]["HARNESS_CENTRAL_SAMPLER"]

    models = json.loads(mounted_settings.central_sampler_json(staging_manifests))["models"]
    assert "persistent" in models[route]["reasoning_efforts"]
    assert {
        model_id: model["provider_reasoning_efforts"]
        for model_id, model in models.items()
        if "provider_reasoning_efforts" in model
    } == {route: {"persistent": "disabled"}}


def test_qwen4_chat_picker_and_context() -> None:
    assert staging.ENV.app is not None
    assert staging.ENV.central_sampler is not None
    catalog = staging.ENV.app.config.models
    route = BASALT_QWEN4_ABLITERATED
    name = route.id
    assert {harness for harness, choices in catalog.harnesses.items() if name in choices} == {"HARNESS_CENTRAL_SAMPLER"}
    [option] = [entry for entry in catalog.models if entry.model == name]
    assert option.default_reasoning_effort == route.default_reasoning_effort
    assert set(option.reasoning_efforts) == set(route.reasoning_efforts)
    model = staging.ENV.central_sampler.models[name]
    assert model.response_header_timeout.seconds == 900
    assert model.auto_compact_tokens == 1_048_576 - 65_536
    assert model.chat_sampling == config_pb2.ChatSampling(top_p=0.95, top_k=20, max_tokens=QWEN4_OUTPUT_TOKENS)
    assert route.model.limits == TokenLimits(
        max_input_tokens=BASALT_CONTEXT_TOKENS - QWEN4_OUTPUT_TOKENS, max_output_tokens=QWEN4_OUTPUT_TOKENS
    )
    assert (route.timeout, route.stream_timeout) == (900, 900)
    assert model.HasField("chat_compaction")
    assert (model.chat_compaction.max_tokens, model.chat_compaction.keep_recent_tokens) == (QWEN4_OUTPUT_TOKENS, 16_000)
    assert "medium" not in model.reasoning_efforts
    haku = next(preset for preset in staging.ENV.app.config.session_presets.values() if preset.title == "Haku")
    assert (haku.model, haku.reasoning_effort) == (BASALT_MUSE.id, "high")


def test_staging_sampler_routes_use_the_provider_protocol() -> None:
    assert staging.ENV.central_sampler is not None
    models = staging.ENV.central_sampler.models
    compact_routes = [
        route for route in STAGING_APP_MODELS.central_sampler if route.upstream.provider == Provider.CHATGPT
    ]
    compact_thresholds = codex_auto_compact_tokens(compact_routes)
    for route in STAGING_APP_MODELS.central_sampler_chat:
        model = models[route.id]
        assert (model.api, model.provider_model, model.connection) == ("chat_completions", route.id, "llm-ingress")
        if route == BASALT_QWEN4_ABLITERATED:
            assert (model.chat_sampling.top_p, model.chat_sampling.top_k) == (0.95, 20)
        else:
            assert route.upstream.provider == Provider.BASALT
            limits = route.model.limits
            assert isinstance(limits, TokenLimits)
            assert model.chat_sampling == config_pb2.ChatSampling(max_tokens=limits.max_output_tokens)
            assert model.chat_compaction.max_tokens == limits.max_output_tokens
            assert model.chat_compaction.keep_recent_tokens < model.auto_compact_tokens < limits.max_input_tokens
            assert model.response_header_timeout.seconds == 900
    for route in STAGING_APP_MODELS.central_sampler:
        model = models[route.id]
        if route.upstream.provider == Provider.ANTHROPIC_API:
            assert (model.api, model.provider_model, model.connection) == (
                "anthropic_messages",
                route.model.id,
                "anthropic-api",
            )
            assert not model.anthropic_messages.per_turn_control_beta
            assert model.anthropic_messages.message_threads
            limits = route.model.limits
            assert isinstance(limits, TokenLimits)
            assert model.auto_compact_tokens == limits.max_input_tokens * 9 // 10
        else:
            assert (model.api, model.provider_model, model.connection) == ("responses", route.id, "llm-ingress")
            assert model.HasField("responses")
            if route.upstream.provider == Provider.CHATGPT:
                assert (model.responses.api_dialect, model.exec_tool_encoding) == (
                    config_pb2.RESPONSES_DIALECT_LITE,
                    config_pb2.EXEC_ENCODING_FREEFORM,
                )
                # CLIProxyAPI drops `previous_response_id` over HTTP, so a continued request would lose its context.
                assert model.responses.continuation == config_pb2.RESPONSES_CONTINUATION_PREVIOUS_RESPONSE
                assert model.responses.transport == config_pb2.RESPONSES_TRANSPORT_WEBSOCKET
                assert model.auto_compact_tokens == compact_thresholds[route]
            elif route.upstream.provider == Provider.OPENAI:
                assert (model.responses.api_dialect, model.exec_tool_encoding) == (
                    config_pb2.RESPONSES_DIALECT_LITE,
                    config_pb2.EXEC_ENCODING_JSON,
                )
                assert model.auto_compact_tokens == 829_800
                assert set(model.reasoning_efforts) == {"", *route.reasoning_efforts}
            else:
                assert (model.responses.api_dialect, model.exec_tool_encoding) == (
                    config_pb2.RESPONSES_DIALECT_STANDARD,
                    config_pb2.EXEC_ENCODING_JSON,
                )
                assert not model.HasField("auto_compact_tokens")
    assert "anthropic-api" not in staging.ENV.central_sampler.connections
    assert {route for route in STAGING_APP_MODELS.central_sampler if route.upstream.provider is Provider.OPENAI} == set(
        OPENAI_API_ROUTES
    )
    openai_ids = {route.id for route in OPENAI_API_ROUTES}
    compatibility_groups = staging.ENV.central_sampler.context_compatibility_route_groups
    assert all(openai_ids.isdisjoint(members) for members in compatibility_groups.values())
    assert all("chatgpt-sub/oai-responses/gpt-6.3-astra" not in members for members in compatibility_groups.values())


if __name__ == "__main__":
    pytest_bazel.main()
