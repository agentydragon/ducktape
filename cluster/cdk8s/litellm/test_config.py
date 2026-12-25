"""Invariants over the generated main-proxy config."""

import json
import re
from collections.abc import Callable
from typing import Any

import litellm
import pytest
import pytest_bazel
from cdk8s import App, Chart
from litellm.integrations.otel.model.baggage import DEFAULT_BAGGAGE_METADATA_KEYS, promoted_baggage
from litellm.integrations.otel.model.config import CaptureMessageContent, ExporterOwner, OpenTelemetryV2Config
from litellm.integrations.otel.model.metadata import RequestIdentity
from litellm.litellm_core_utils.litellm_logging import (
    StandardLoggingPayloadSetup,
    create_dummy_standard_logging_payload,
)
from litellm.proxy.litellm_pre_call_utils import LiteLLMProxyRequestSetup
from litellm.types.llms.openai import AllMessageValues

from cluster.cdk8s.litellm.config import main_proxy_config, model_entry
from cluster.cdk8s.litellm.crossplane_keys import chart as crossplane_keys_chart
from cluster.cdk8s.litellm.proxy import LiteLLMProxy
from cluster.cdk8s.litellm.secrets import LANGFUSE_EXPORTERS_TEMPLATE
from cluster.cdk8s.litellm.upstreams import RUGGED_LOCAL_LLM_API_BASE, RUGGED_LOCAL_LLM_KEY_ENV
from cluster.cdk8s.ollama.backend import BASALT_API_BASE
from cluster.cdk8s.testing.manifests import find_resource
from model_catalog.catalog import (
    BASALT_MUSE,
    BASALT_NANO,
    BASALT_NANO_ABLITERATED,
    BASALT_QWEN4,
    BASALT_QWEN4_ABLITERATED,
    BASALT_ROUTES,
    QWEN4_35B_A3B,
    RUGGED_LOCAL_CANDIDATE_ROUTES,
    RUGGED_LOCAL_EXPERIMENTAL_ROUTES,
    RUGGED_LOCAL_OPENAI,
    TABBYAPI_QWEN_318,
    TABBYAPI_QWEN_ABLITERATED,
    TABBYAPI_QWEN_STOCK,
    TANA_ROUTES,
    Model,
    Route,
)


@pytest.fixture(scope="module")
def deployment_env(scratch_app_factory: Callable[[], App]) -> dict[str, dict[str, Any]]:
    chart = Chart(scratch_app_factory(), "litellm", disable_resource_name_hashes=True)
    LiteLLMProxy(chart, "proxy")
    deployment = find_resource(chart.to_json(), "Deployment", "litellm", namespace="litellm")
    [container] = deployment["spec"]["template"]["spec"]["containers"]
    return {entry["name"]: entry for entry in container["env"]}


def test_agentplane_opt_in_key_covers_the_served_catalog(scratch_app_factory: Callable[[], App]) -> None:
    resources = crossplane_keys_chart(scratch_app_factory()).to_json()
    key = find_resource(resources, "Key", "key-agentplane-agents-all-models", namespace="litellm")
    cheap = find_resource(resources, "Key", "key-cheap-experiments", namespace="litellm")
    models = set(key["spec"]["forProvider"]["models"])
    assert models == {entry["model_name"] for entry in main_proxy_config()["model_list"]}
    assert models - set(cheap["spec"]["forProvider"]["models"])


@pytest.mark.parametrize("host", ["wyrm2", "rugged", "iguana", "atlas"])
def test_atlas_inference_key_is_limited_to_host_models(scratch_app_factory: Callable[[], App], host: str) -> None:
    resources = crossplane_keys_chart(scratch_app_factory()).to_json()
    key = find_resource(resources, "Key", f"key-atlas-inference-{host}", namespace="litellm")
    provider = key["spec"]["forProvider"]
    expected = {
        TABBYAPI_QWEN_STOCK.id,
        TABBYAPI_QWEN_318.id,
        TABBYAPI_QWEN_ABLITERATED.id,
        BASALT_QWEN4.id,
        BASALT_MUSE.id,
        BASALT_NANO.id,
        BASALT_NANO_ABLITERATED.id,
    }
    if host == "wyrm2":
        expected.add(QWEN4_35B_A3B.id)
    assert set(provider["models"]) == expected
    assert provider["keyWoSecretRef"] == {"name": f"litellm-client-key-atlas-inference-{host}", "key": "api-key"}
    assert provider["keyWoVersion"] == "1"
    assert "teamIdRef" not in provider


def test_qwen4_serving_contract(scratch_app_factory: Callable[[], App]) -> None:
    resources = crossplane_keys_chart(scratch_app_factory()).to_json()
    agentplane = find_resource(resources, "Key", "key-agentplane-staging", namespace="litellm")
    assert QWEN4_35B_A3B.id in agentplane["spec"]["forProvider"]["models"]
    [entry] = [item for item in main_proxy_config()["model_list"] if item["model_name"] == QWEN4_35B_A3B.id]
    params = entry["litellm_params"]
    assert params["model"] == "openai/qwen4-exl3-513"
    assert params["api_base"] == model_entry(TABBYAPI_QWEN_STOCK)["litellm_params"]["api_base"]
    assert params["timeout"] == params["stream_timeout"] == 900
    assert params["allowed_openai_params"] == ["reasoning_effort"]
    # LiteLLM's extra_body would overwrite an explicit low or xhigh in the request.
    assert "reasoning_effort" not in params.get("extra_body", {})
    info = entry["model_info"]
    assert info["mode"] == "chat"
    assert info["supports_function_calling"]
    assert info["max_input_tokens"] >= 1_004_870  # The measured long prompt.
    assert info["max_input_tokens"] + info["max_output_tokens"] == 1_048_576


@pytest.mark.parametrize("route", BASALT_ROUTES)
def test_basalt_serving_contract(scratch_app_factory: Callable[[], App], route: Route) -> None:
    resources = crossplane_keys_chart(scratch_app_factory()).to_json()
    agentplane = find_resource(resources, "Key", "key-agentplane-staging", namespace="litellm")
    expected = (BASALT_MUSE, BASALT_NANO, BASALT_QWEN4_ABLITERATED)
    assert (route.id in agentplane["spec"]["forProvider"]["models"]) == (route in expected)
    [entry] = [item for item in main_proxy_config()["model_list"] if item["model_name"] == route.id]
    params = entry["litellm_params"]
    assert params["model"] == f"openai/{route.model.id}"
    assert params["api_base"] == BASALT_API_BASE
    assert params["api_key"] == "basalt"
    assert params["allowed_openai_params"] == ["reasoning_effort"]
    assert params["use_chat_completions_api"] is True
    assert "reasoning_effort" not in params.get("extra_body", {})
    assert params["timeout"] == params["stream_timeout"] == 900
    info = entry["model_info"]
    assert info["mode"] == "chat"
    assert info["supports_function_calling"]
    assert info["max_input_tokens"] + info["max_output_tokens"] == (
        1_048_576
        if route in (BASALT_QWEN4, BASALT_QWEN4_ABLITERATED)
        else 32_768
        if route is BASALT_NANO_ABLITERATED
        else 131_072
    )


def test_tana_routes_project_to_the_in_process_provider() -> None:
    config = main_proxy_config()
    tana_entries = [model_entry(route) for route in TANA_ROUTES]
    assert all(entry["model_name"].startswith("tana/oai-chat/") for entry in tana_entries)
    assert all(entry["model_info"]["mode"] == "chat" for entry in tana_entries)
    assert all(entry["litellm_params"]["custom_llm_provider"] == "tana" for entry in tana_entries)
    assert any(item["provider"] == "tana" for item in config["litellm_settings"]["custom_provider_map"])


def test_rugged_routes_register_and_inject_the_bearer_key(deployment_env: dict[str, dict[str, Any]]) -> None:
    config = main_proxy_config()
    rugged_routes = (*RUGGED_LOCAL_CANDIDATE_ROUTES, *RUGGED_LOCAL_EXPERIMENTAL_ROUTES)
    configured_routes = {
        entry["model_name"]: entry for entry in config["model_list"] if entry["model_name"].startswith("rugged-local/")
    }
    assert set(configured_routes) == {route.id for route in rugged_routes}
    for route in rugged_routes:
        params = configured_routes[route.id]["litellm_params"]
        assert params["model"] == f"openai/{route.upstream_model}"
        assert params["api_base"] == RUGGED_LOCAL_LLM_API_BASE
        assert params["api_key"] == f"os.environ/{RUGGED_LOCAL_LLM_KEY_ENV}"
    assert RUGGED_LOCAL_LLM_KEY_ENV in deployment_env


@pytest.mark.parametrize("route", [TABBYAPI_QWEN_STOCK, TABBYAPI_QWEN_318, TABBYAPI_QWEN_ABLITERATED, QWEN4_35B_A3B])
def test_tabbyapi_routes_pass_reasoning_effort_to_their_own_checkpoint(route: Route) -> None:
    entries = {entry["model_name"]: entry for entry in main_proxy_config()["model_list"]}
    params = entries[route.id]["litellm_params"]
    assert params["model"] == f"openai/{route.upstream_model}"
    assert params["allowed_openai_params"] == ["reasoning_effort"]
    assert params["use_chat_completions_api"] is True


@pytest.mark.parametrize(
    ("route", "effort"), [(TABBYAPI_QWEN_STOCK, "medium"), (QWEN4_35B_A3B, "xhigh"), (BASALT_QWEN4, "high")]
)
def test_chat_adapter_preserves_message_history(route: Route, effort: str) -> None:
    params = model_entry(route)["litellm_params"]
    model, provider, *_ = litellm.get_llm_provider(model=params["model"])
    config = litellm.ProviderConfigManager.get_provider_chat_config(
        model=model, provider=litellm.LlmProviders(provider)
    )
    assert config is not None
    messages: list[AllMessageValues] = [
        {"role": "user", "content": "Check readiness."},
        {"role": "assistant", "content": "Ready.", "reasoning_content": "replay marker"},
        {"role": "system", "content": "The environment changed."},
        {"role": "user", "content": "Check again."},
    ]
    request = config.transform_request(
        model,
        messages,
        {"reasoning_effort": effort},
        {"api_base": params["api_base"], "custom_llm_provider": provider},
        {},
    )
    assert [m["role"] for m in request["messages"]] == ["user", "assistant", "system", "user"]
    assert request["messages"][1]["reasoning_content"] == "replay marker"
    assert request["reasoning_effort"] == effort


def test_route_timeouts_are_projected_independently() -> None:
    timed_route = Route(Model("synthetic-timeout-route"), RUGGED_LOCAL_OPENAI, timeout=37, stream_timeout=83)
    untimed_route = Route(Model("synthetic-untimed-route"), RUGGED_LOCAL_OPENAI)
    timed = model_entry(timed_route)["litellm_params"]
    untimed = model_entry(untimed_route)["litellm_params"]

    assert timed["timeout"] == 37
    assert timed["stream_timeout"] == 83
    assert "timeout" not in untimed
    assert "stream_timeout" not in untimed


def test_langfuse_exporter_is_model_call_scoped_and_console_without_secret(
    deployment_env: dict[str, dict[str, Any]], monkeypatch: pytest.MonkeyPatch
) -> None:
    config = main_proxy_config()
    assert deployment_env["EXPORTERS"]["valueFrom"]["secretKeyRef"]["optional"] is True
    assert config["litellm_settings"]["callbacks"] == ["otel", "prometheus"]
    assert config["callback_settings"]["otel"]["mapper_names"] == ["langfuse"]

    # LiteLLM's own settings loader reads the Deployment's literal env; ESO renders the Go
    # template in EXPORTERS, so any credential string stands in for it here.
    for name, entry in deployment_env.items():
        if "value" in entry:
            monkeypatch.setenv(name, entry["value"])
    without_secret = OpenTelemetryV2Config()
    assert [exporter.kind for exporter in without_secret.exporters] == ["console"]

    monkeypatch.setenv("EXPORTERS", re.sub(r"\{\{.*?\}\}", "ZmFrZTpmYWtl", LANGFUSE_EXPORTERS_TEMPLATE))
    otel = OpenTelemetryV2Config()
    [exporter] = otel.exporters
    assert exporter.kind == "otlp_http"
    assert exporter.owner is ExporterOwner.LANGFUSE_OTEL
    assert otel.langfuse_span_scope == "llm_only"
    assert otel.capture_message_content == CaptureMessageContent.SPAN_ONLY


def test_agentplane_header_metadata_is_promoted_to_otel_baggage() -> None:
    config = main_proxy_config()
    otel_config = OpenTelemetryV2Config.model_validate(config["callback_settings"]["otel"])
    assert set(DEFAULT_BAGGAGE_METADATA_KEYS) <= set(otel_config.baggage_metadata_keys)

    agentplane_metadata = {
        "agentplane.namespace": "agentplane-test",
        "agentplane.service_account": "agentplane-test-runtime",
        "agentplane.identity": "test-agent-identity",
        "agentplane.identity_uid": "00000000-0000-4000-8000-000000000003",
        "agentplane.pod_name": "agentplane-test-7f9c8",
        "agentplane.pod_uid": "00000000-0000-4000-8000-000000000001",
        "agentplane.session_id": "00000000-0000-4000-8000-000000000002",
        "agentplane.step_id": "00000000-0000-4000-8000-000000000004",
        "agentplane.attempt_id": "00000000-0000-4000-8000-000000000005",
        "agentplane.attempt_no": "2",
        "agentplane.debug": "unlisted-agentplane-value",
        "operator_debug": "unlisted-value",
    }
    request_data: dict[str, Any] = {
        "metadata": {
            "user_api_key_org_id": "org-test",
            "user_api_key_user_id": "user-test",
            "user_api_key_alias": "key-test",
            "user_api_key_end_user_id": "end-user-test",
            "requester_ip_address": "192.0.2.42",
        }
    }
    LiteLLMProxyRequestSetup.add_litellm_metadata_from_request_headers(
        headers={"x-litellm-spend-logs-metadata": json.dumps(agentplane_metadata)},
        data=request_data,
        _metadata_variable_name="metadata",
    )
    standard_metadata = StandardLoggingPayloadSetup.get_standard_logging_metadata(metadata=request_data["metadata"])
    payload = create_dummy_standard_logging_payload()
    payload["metadata"] = standard_metadata
    identity = RequestIdentity.from_payload(payload)
    promoted = promoted_baggage(
        identity,
        request_model=None,
        promoted_keys=tuple(otel_config.baggage_promoted_keys),
        metadata_keys=tuple(otel_config.baggage_metadata_keys),
        team_metadata_keys=tuple(otel_config.baggage_team_metadata_keys),
    )

    expected_baggage = {
        "litellm.metadata.user_api_key_org_id": "org-test",
        "litellm.metadata.user_api_key_user_id": "user-test",
        "litellm.metadata.user_api_key_alias": "key-test",
        "litellm.metadata.user_api_key_end_user_id": "end-user-test",
        "litellm.metadata.requester_ip_address": "192.0.2.42",
        "litellm.metadata.spend_logs_metadata.agentplane.namespace": "agentplane-test",
        "litellm.metadata.spend_logs_metadata.agentplane.service_account": "agentplane-test-runtime",
        "litellm.metadata.spend_logs_metadata.agentplane.identity": "test-agent-identity",
        "litellm.metadata.spend_logs_metadata.agentplane.identity_uid": "00000000-0000-4000-8000-000000000003",
        "litellm.metadata.spend_logs_metadata.agentplane.pod_name": "agentplane-test-7f9c8",
        "litellm.metadata.spend_logs_metadata.agentplane.pod_uid": "00000000-0000-4000-8000-000000000001",
        "litellm.metadata.spend_logs_metadata.agentplane.session_id": "00000000-0000-4000-8000-000000000002",
        "litellm.metadata.spend_logs_metadata.agentplane.step_id": "00000000-0000-4000-8000-000000000004",
        "litellm.metadata.spend_logs_metadata.agentplane.attempt_id": "00000000-0000-4000-8000-000000000005",
        "litellm.metadata.spend_logs_metadata.agentplane.attempt_no": "2",
    }
    assert {key: promoted.get(key) for key in expected_baggage} == expected_baggage
    assert "litellm.metadata.spend_logs_metadata.agentplane.debug" not in promoted
    assert "litellm.metadata.spend_logs_metadata.operator_debug" not in promoted


if __name__ == "__main__":
    pytest_bazel.main()
