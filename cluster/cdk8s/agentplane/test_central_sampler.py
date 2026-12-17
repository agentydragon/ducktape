"""The optional Central Sampler's cross-service contracts and policies."""

from __future__ import annotations

import json
from dataclasses import replace
from pathlib import PurePosixPath
from typing import Any
from urllib.parse import urlparse

import protovalidate
import pytest
import pytest_bazel
import yaml
from cdk8s import Chart
from cdk8s_plus_34 import ConfigMap, EnvValue
from google.protobuf import json_format
from more_itertools import one

from agentplane.env.runtime.harness import Harness
from agentplane.net.peertls.config import (
    CENTRAL_SAMPLER_URI,
    GATEWAY_SESSIONS_URI,
    HISTORY_SERVICE_URI,
    LLM_INGRESS_URI,
    POLICY_CONTROLLER_URI,
    SANDBOX_CONTROLLER_URI,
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
    runner_gateway,
    staging,
    workload_tls,
)
from cluster.cdk8s.agentplane.codex_models import codex_auto_compact_tokens
from cluster.cdk8s.agentplane.model_selections import (
    QWEN4_CHAT_ROUTES,
    STAGING_APP_MODELS,
    TABBY_FLASH_NEXT_CHAT_ROUTES,
    chat_completions_id,
)
from cluster.cdk8s.ollama.backend import WYRM2_BACKEND, Backend
from cluster.cdk8s.testing.manifests import find_resource
from model_catalog.catalog import (
    BASALT_QWEN4,
    OPENAI_API_ROUTES,
    QWEN4_35B_A3B,
    TABBYAPI_QWEN_STOCK,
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
        ("sessions", True),
        # A ServiceMonitor already scrapes the standard Go and process collectors from these `/metrics`.
        ("environments", False),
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
    container = one(pod["containers"])
    assert container["startupProbe"]["grpc"]["port"] == central_sampler.HEALTH_PORT
    serving_certificate = find_resource(staging_manifests, "Certificate", f"{central_sampler.NAME}-workload")
    assert serving_certificate["spec"]["uris"] == [CENTRAL_SAMPLER_URI]
    env = {entry["name"]: entry for entry in container["env"]}
    assert env["OTEL_METRICS_EXPORTER"]["value"] == "otlp"
    assert env["OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE"]["value"] == "cumulative"
    database = env["AGENTPLANE_CENTRAL_SAMPLER_DATABASE_URL"]["valueFrom"]["secretKeyRef"]
    assert database == {"key": "uri", "name": "postgres-central-sampler"}

    config = json.loads(mounted_settings.central_sampler_json(staging_manifests))
    assert "database_url" not in config
    assert config["keep_http_bodies_after_export"] is False
    assert config["http_body_gc_batch_size"] == 64
    assert config["http_body_gc_interval_s"] == 60
    assert config["history_export_page_entries"] == 512
    assert config["history_export_pages_per_turn"] == 4
    assert "omit_http_body_capture" not in config
    assert config["service_callers"] == [GATEWAY_SESSIONS_URI]
    assert "admin_service_callers" not in config
    assert config["health_listen"] == f"0.0.0.0:{central_sampler.HEALTH_PORT}"
    assert config["listen_tls"] == {
        "listen": f"0.0.0.0:{central_sampler.PORT}",
        "cert_file": workload_tls.CERT_FILE,
        "key_file": workload_tls.KEY_FILE,
        "client_ca_file": workload_tls.TRUST_BUNDLE_FILE,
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
    qwen_chat_ids = {
        chat_completions_id(route, STAGING_APP_MODELS.central_sampler)
        for route in STAGING_APP_MODELS.central_sampler_chat
        if route in (*TABBY_FLASH_NEXT_CHAT_ROUTES, *QWEN4_CHAT_ROUTES)
    }
    assert {model_id for model_id, model in config["models"].items() if "chat_sampling" in model} == qwen_chat_ids
    assert all(
        config["models"][model_id]["chat_sampling"] == {"top_p": 0.95, "top_k": 20} for model_id in qwen_chat_ids
    )
    expected_context_groups = {
        "anthropic-api-claude5": [
            "anthropic-api/ant-messages/claude-opus-5-5",
            "anthropic-api/ant-messages/claude-sonnet-5-5",
            "anthropic-api/ant-messages/claude-haiku-5-5",
            "anthropic-api/ant-messages/claude-fable-5-2",
        ],
        "antigravity-gemini-flash": [
            "antigravity/ant-messages/gemini-3-flash",
            "antigravity/ant-messages/gemini-3.5-flash-lite",
        ],
        "chatgpt-sub-gpt6": [
            "chatgpt-sub/oai-responses/gpt-6.2-astra",
            "chatgpt-sub/oai-responses/gpt-6-luna",
            "chatgpt-sub/oai-responses/gpt-6.2-sol",
            "chatgpt-sub/oai-responses/gpt-6.1-terra",
        ],
    }
    if WYRM2_BACKEND is Backend.TABBYAPI:
        expected_context_groups["tabby-qwen3.8-flash-next"] = [
            chat_completions_id(route, STAGING_APP_MODELS.central_sampler) for route in TABBY_FLASH_NEXT_CHAT_ROUTES
        ]
    assert config["context_compatibility_groups"] == expected_context_groups
    llm_connection = config["connections"]["llm-ingress"]
    llm_service = llm_ingress.service(namespace)
    assert llm_connection["base_url"] == f"https://{llm_service.authority}"
    assert llm_connection["auth"] == {"type": "agentplane_ingress"}
    assert "history_token_file" not in config
    assert "gateway_token_file" not in config
    volumes = {volume["name"]: volume for volume in pod["volumes"]}
    mounts = {PurePosixPath(m["mountPath"]): volumes[m["name"]] for m in container["volumeMounts"]}
    for tls, server_uri in (
        (config["history_tls"], HISTORY_SERVICE_URI),
        (config["gateway_tls"], SANDBOX_CONTROLLER_URI),
        (llm_connection["tls"], LLM_INGRESS_URI),
    ):
        assert tls["server_uri"] == server_uri
        assert tls["client_uri"] == serving_certificate["spec"]["uris"][0]
        assert tls["ca_file"] == config["listen_tls"]["client_ca_file"]
        assert "configMap" in mounts[PurePosixPath(tls["ca_file"]).parent]
        for field in ("cert_file", "key_file"):
            path = PurePosixPath(tls[field])
            assert mounts[path.parent]["secret"]["secretName"] == serving_certificate["spec"]["secretName"]
    anthropic_connection = config["connections"]["anthropic-api"]
    assert anthropic_connection["auth"]["type"] == "anthropic_api_key"
    assert all("credential" not in connection["auth"] for connection in config["connections"].values())
    credential = PurePosixPath(anthropic_connection["auth"]["credential_file"])
    mount = one(m for m in container["volumeMounts"] if m["mountPath"] == str(credential.parent))
    assert mount["readOnly"]
    assert "subPath" not in mount
    secret = volumes[mount["name"]]["secret"]
    assert secret["secretName"] == "agentplane-staging-anthropic-api-key"
    assert {"key": "api-key", "path": credential.name} in secret["items"]
    excluded = deployment["metadata"]["annotations"]["secrets.exclude.reloader.stakater.com/reload"].split(",")
    assert secret["secretName"] in excluded
    assert database["name"] not in excluded

    gateway = mounted_settings.sessions(staging_manifests)
    target = gateway["central_sampler"]
    assert target["target"] == central_sampler.service(namespace).authority
    assert "token_file" not in target
    assert target["tls"]["server_uri"] == CENTRAL_SAMPLER_URI
    assert target["tls"]["client_uri"] == GATEWAY_SESSIONS_URI
    for field in ("cert_file", "key_file", "ca_file"):
        assert target["tls"][field] == gateway["gateway_tls"][field]
    controller = mounted_settings.environments(staging_manifests)
    assert controller["environment_service"]["runtime_proxy"]["executor_callers"] == serving_certificate["spec"]["uris"]

    app_config = mounted_settings.app(staging_manifests)
    assert app_config["policy_service_target"] == policy_controller.tls_service(namespace).authority
    assert app_config["policy_service_tls"]["server_uri"] == POLICY_CONTROLLER_URI
    search = app_config["frontend_config"]["langfuse_search"]
    assert (
        search["sandbox_identity_metadata_key"] == "attributes.litellm.metadata.spend_logs_metadata.agentplane.identity"
    )
    assert search["sandbox_identity_uid_metadata_key"] == (
        "attributes.litellm.metadata.spend_logs_metadata.agentplane.identity_uid"
    )

    history = mounted_settings.history(staging_manifests)
    assert history["ingress"]["commit_entry_limit"] == 512
    assert history["ingress"]["commit_byte_limit"] == 4 << 20
    assert history["ingress"]["frame_queue_limit"] == 16
    assert history["ingress"]["http_body_retention"] == "7d"
    assert history["ingress"]["http_body_gc_batch_size"] == 1000
    assert history["ingress"]["http_body_gc_interval_s"] == 60
    assert serving_certificate["spec"]["uris"] == [history["ingress"]["sampler_service_actor"]]
    llm = mounted_settings.llm_ingress(staging_manifests)
    assert llm["central_sampler_services"] == [serving_certificate["spec"]["uris"][0]]
    assert llm["central_sampler_identity_callers"] is True
    header = one(
        header for header in llm["attribution"]["json_headers"] if header["name"] == "x-litellm-spend-logs-metadata"
    )
    header_fields = {field["key"]: field["source"] for field in header["fields"]}
    assert header_fields["agentplane.identity"] == "identity"
    assert header_fields["agentplane.identity_uid"] == "identity_uid"
    baggage = {field["key"]: field["source"] for field in llm["attribution"]["baggage"]}
    assert baggage["litellm.metadata.spend_logs_metadata.agentplane.identity"] == "identity"
    assert baggage["litellm.metadata.spend_logs_metadata.agentplane.identity_uid"] == "identity_uid"

    environments = find_resource(staging_manifests, "CiliumNetworkPolicy", "environments")["spec"]
    assert _admits(environments, source=central_sampler.NAME, port=8082)
    sampler_environments = find_resource(
        staging_manifests, "CiliumNetworkPolicy", "environments-client-central-sampler"
    )["spec"]
    assert sampler_environments["endpointSelector"]["matchLabels"] == {"app.kubernetes.io/name": central_sampler.NAME}
    assert sampler_environments["egress"] == [
        {
            "toEndpoints": [
                {
                    "matchLabels": {
                        "app.kubernetes.io/name": "environments",
                        "k8s:io.kubernetes.pod.namespace": namespace,
                    }
                }
            ],
            "toPorts": [{"ports": [{"port": "8082", "protocol": "TCP"}]}],
        }
    ]

    sampler_policy = find_resource(staging_manifests, "CiliumNetworkPolicy", central_sampler.NAME)["spec"]
    assert not _admits(sampler_policy, source=runner_gateway.NAME, port=8080)
    assert _admits(
        find_resource(staging_manifests, "CiliumNetworkPolicy", "sessions-sampler")["spec"],
        source=runner_gateway.NAME,
        port=central_sampler.PORT,
    )
    assert not _admits(
        find_resource(staging_manifests, "CiliumNetworkPolicy", runner_gateway.NAME)["spec"],
        source=central_sampler.NAME,
        port=runner_gateway.sessions_service(namespace).pod_port,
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
    sampler_policy = find_resource(staging_manifests, "CiliumNetworkPolicy", central_sampler.NAME)["spec"]
    anthropic_egress = one(rule for rule in sampler_policy["egress"] if "toFQDNs" in rule)
    host = urlparse(anthropic_connection["base_url"]).hostname
    assert anthropic_egress["toFQDNs"] == [{"matchName": host}]
    assert anthropic_egress["toPorts"] == [{"ports": [{"port": "443", "protocol": "TCP"}], "serverNames": [host]}]


def test_central_sampler_runtime_options_are_configured(scratch_chart: Chart) -> None:
    sampler = staging.ENV.central_sampler
    assert sampler is not None
    configured = replace(sampler, turn_timeout_seconds=123, provider_batch_events=17, provider_read_buffer_bytes=8192)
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
    assert config["turn_timeout_seconds"] == 123
    assert config["provider_batch_events"] == 17
    assert config["provider_read_buffer_bytes"] == 8192


@pytest.mark.parametrize("keep", [True, False, None])
@pytest.mark.parametrize("retention", ["none", "7d", "indefinite"])
def test_provider_http_body_retention(scratch_chart: Chart, keep: bool | None, retention: str) -> None:
    sampler = staging.ENV.central_sampler
    assert sampler is not None
    env = replace(
        staging.ENV,
        central_sampler=replace(sampler, keep_http_bodies_after_export=keep),
        history_http_body_retention=retention,
    )
    database_url = EnvValue.from_value("postgresql://test.invalid/fixture")
    central_sampler_workload.CentralSampler(scratch_chart, "sampler", env, database_url=database_url)
    history_service.HistoryService(
        scratch_chart, "history", env, database_url=database_url, callers={}, delegation_actor=None
    )
    maps = {obj.name: obj.data for obj in scratch_chart.node.find_all() if isinstance(obj, ConfigMap)}
    config = json.loads(maps["central-sampler-settings"]["settings.json"])
    # Unset renders no key; config.proto's default reads it as keeping bodies.
    assert config.get("keep_http_bodies_after_export") is keep
    assert json_format.ParseDict(config, config_pb2.Settings()).keep_http_bodies_after_export is (keep is not False)
    assert config.get("omit_http_body_capture", False) is (keep is False and retention == "none")
    history = yaml.safe_load(maps["history-service-config"]["config.yaml"])
    assert history["ingress"]["http_body_retention"] == retention


@pytest.mark.parametrize("keep", [None, True])
def test_omitting_capture_requires_an_explicit_release(keep: bool | None) -> None:
    settings = config_pb2.Settings(omit_http_body_capture=True, keep_http_bodies_after_export=keep)
    rules = {violation.proto.rule_id for violation in protovalidate.collect_violations(settings)}
    assert "settings.omit_http_body_capture" in rules


def test_staging_picker_and_presets_offer_models_the_harness_can_run() -> None:
    assert staging.ENV.app is not None
    assert staging.ENV.central_sampler is not None
    app = staging.ENV.app.config
    sampler = staging.ENV.central_sampler.models
    harnesses = app.models.harnesses
    assert set(harnesses[Harness.CENTRAL_SAMPLER]) == set(sampler)
    assert set(harnesses[Harness.CLAUDE]) <= set(sampler)
    assert set(harnesses[Harness.CODEX]) < set(sampler)
    for model_id, model in sampler.items():
        if model.api == "chat_completions":
            assert model_id not in harnesses[Harness.CLAUDE]
            if model_id != model.provider_model:
                assert model_id not in harnesses[Harness.CODEX]
    options = {option.model: option for option in app.models.models}
    for name, preset in app.thread_presets.items():
        assert preset.model in harnesses[session_pb2.Harness.Name(preset.harness)], name
        if preset.HasField("reasoning_effort"):
            assert preset.reasoning_effort in options[preset.model].reasoning_efforts, name
    for option in app.models.models:
        if option.model in sampler:
            assert set(option.reasoning_efforts) <= set(sampler[option.model].reasoning_efforts)


def test_qwen4_chat_picker_and_context() -> None:
    assert staging.ENV.app is not None
    assert staging.ENV.central_sampler is not None
    catalog = staging.ENV.app.config.models
    [route] = [route for route in QWEN4_CHAT_ROUTES if route in STAGING_APP_MODELS.central_sampler_chat]
    name = route.id
    assert {harness for harness, choices in catalog.harnesses.items() if name in choices} == {Harness.CENTRAL_SAMPLER}
    [option] = [entry for entry in catalog.models if entry.model == name]
    assert option.default_reasoning_effort == route.default_reasoning_effort
    assert set(option.reasoning_efforts) == set(route.reasoning_efforts)
    model = staging.ENV.central_sampler.models[name]
    assert model.response_header_timeout_seconds == 900
    assert model.auto_compact_tokens == 1_048_576 - 65_536
    assert model.chat_sampling == config_pb2.ChatSampling(top_p=0.95, top_k=20)
    assert route.model.limits == QWEN4_35B_A3B.model.limits
    assert (route.timeout, route.stream_timeout) == (900, 900)
    assert model.HasField("chat_compaction")
    assert (model.chat_compaction.max_tokens, model.chat_compaction.keep_recent_tokens) == (8_192, 16_000)
    assert "medium" not in model.reasoning_efforts
    haku = next(preset for preset in staging.ENV.app.config.thread_presets.values() if preset.title == "Haku")
    expected = (BASALT_QWEN4.id, "high") if WYRM2_BACKEND is Backend.BASALT else (TABBYAPI_QWEN_STOCK.id, "medium")
    assert (haku.model, haku.reasoning_effort) == expected


def test_staging_sampler_routes_use_the_provider_protocol() -> None:
    assert staging.ENV.central_sampler is not None
    models = staging.ENV.central_sampler.models
    compact_routes = [
        route for route in STAGING_APP_MODELS.central_sampler if route.upstream.provider == Provider.CHATGPT
    ]
    compact_thresholds = codex_auto_compact_tokens(compact_routes)
    for route in STAGING_APP_MODELS.central_sampler_chat:
        model = models[chat_completions_id(route, STAGING_APP_MODELS.central_sampler)]
        assert (model.api, model.provider_model, model.connection) == ("chat_completions", route.id, "llm-ingress")
        if route in (*TABBY_FLASH_NEXT_CHAT_ROUTES, *QWEN4_CHAT_ROUTES):
            assert model.chat_sampling == config_pb2.ChatSampling(top_p=0.95, top_k=20)
        else:
            assert not model.HasField("chat_sampling")
    qwen_chat_ids = {
        chat_completions_id(route, STAGING_APP_MODELS.central_sampler)
        for route in STAGING_APP_MODELS.central_sampler_chat
        if route in (*TABBY_FLASH_NEXT_CHAT_ROUTES, *QWEN4_CHAT_ROUTES)
    }
    assert {model_id for model_id, model in models.items() if model.HasField("chat_sampling")} == qwen_chat_ids
    for route in STAGING_APP_MODELS.central_sampler:
        model = models[route.id]
        if route.upstream.provider == Provider.ANTHROPIC_API:
            assert (model.api, model.provider_model, model.connection) == (
                "anthropic_messages",
                route.model.id,
                "anthropic-api",
            )
            limits = route.model.limits
            assert isinstance(limits, TokenLimits)
            assert model.auto_compact_tokens == limits.max_input_tokens * 9 // 10
        else:
            assert (model.api, model.provider_model, model.connection) == ("responses", route.id, "llm-ingress")
            assert model.HasField("responses")
            if route.upstream.provider == Provider.CHATGPT:
                assert (model.responses.dialect, model.exec_encoding) == ("lite", "freeform")
                assert model.auto_compact_tokens == compact_thresholds[route]
            elif route.upstream.provider == Provider.OPENAI:
                assert (model.responses.dialect, model.exec_encoding) == ("lite", "json")
                assert model.auto_compact_tokens == 829_800
                assert set(model.reasoning_efforts) == {"", *route.reasoning_efforts}
            else:
                assert (model.responses.dialect, model.exec_encoding) == ("standard", "json")
                assert not model.HasField("auto_compact_tokens")
    assert {route for route in STAGING_APP_MODELS.central_sampler if route.upstream.provider is Provider.OPENAI} == set(
        OPENAI_API_ROUTES
    )
    openai_ids = {route.id for route in OPENAI_API_ROUTES}
    compatibility_groups = staging.ENV.central_sampler.context_compatibility_groups
    assert all(openai_ids.isdisjoint(members) for members in compatibility_groups.values())
    assert all("chatgpt-sub/oai-responses/gpt-6.3-astra" not in members for members in compatibility_groups.values())


if __name__ == "__main__":
    pytest_bazel.main()
