"""Agentplane picker selections for the configured harnesses."""

import pytest_bazel

from agentplane.proto import session_pb2
from cluster.cdk8s.agentplane.app_settings import model_catalog
from cluster.cdk8s.agentplane.model_selections import STAGING_APP_MODELS
from model_catalog.catalog import BASALT_QWEN4_ABLITERATED, BASALT_ROUTES, Provider


def test_current_staging_models_select_only_supported_basalt_routes() -> None:
    assert STAGING_APP_MODELS.central_sampler_chat == BASALT_ROUTES

    catalog = model_catalog(STAGING_APP_MODELS, central_sampler_enabled=True)
    option_ids = {option.model for option in catalog.models}
    basalt_ids = {route.id for route in BASALT_ROUTES}
    assert basalt_ids <= option_ids
    assert basalt_ids <= set(catalog.harnesses[session_pb2.HARNESS_CENTRAL_SAMPLER])
    assert basalt_ids.isdisjoint(catalog.harnesses[session_pb2.HARNESS_CODEX])
    assert basalt_ids.isdisjoint(catalog.harnesses[session_pb2.HARNESS_CLAUDE])

    for route in BASALT_ROUTES:
        [choice] = [option for option in catalog.models if option.model == route.id]
        assert choice.default_reasoning_effort == route.default_reasoning_effort
        assert set(choice.reasoning_efforts) == set(route.reasoning_efforts)

    [qwen_choice] = [option for option in catalog.models if option.model == BASALT_QWEN4_ABLITERATED.id]
    assert qwen_choice.display_name == f"{BASALT_QWEN4_ABLITERATED.display_name} Chat Completions"
    assert qwen_choice.reasoning_efforts == ["high"]
    assert qwen_choice.default_reasoning_effort == "high"


def test_model_picker_groups_offered_routes_by_provider() -> None:
    catalog = model_catalog(STAGING_APP_MODELS, central_sampler_enabled=True)
    offered_routes = (*STAGING_APP_MODELS.all, *STAGING_APP_MODELS.central_sampler_chat)
    expected_group_ids = list(dict.fromkeys(route.upstream.provider.value for route in offered_routes))
    assert [group.id for group in catalog.route_groups] == expected_group_ids
    provider_names = {
        Provider.ANTIGRAVITY: "Google Antigravity",
        Provider.CHATGPT: "ChatGPT",
        Provider.OPENAI: "OpenAI API",
        Provider.ANTHROPIC_API: "Anthropic API",
        Provider.BASALT: "Basalt",
    }
    providers = {route.upstream.provider for route in offered_routes}
    assert {group.id: group.display_name for group in catalog.route_groups} == {
        provider.value: provider_names[provider] for provider in providers
    }

    expected_models = {
        provider.value: {route.id for route in STAGING_APP_MODELS.all if route.upstream.provider is provider}
        for provider in Provider
    }
    expected_display_names = {route.id: route.display_name for route in STAGING_APP_MODELS.all}
    for route in STAGING_APP_MODELS.central_sampler_chat:
        model_id = route.id
        expected_models[route.upstream.provider.value].add(model_id)
        expected_display_names.setdefault(model_id, f"{route.display_name} Chat Completions")
    assert {group.id: set(group.models) for group in catalog.route_groups} == {
        group_id: expected_models[group_id] for group_id in expected_group_ids
    }
    assert sum(len(group.models) for group in catalog.route_groups) == len(catalog.models)
    assert {option.model: option.display_name for option in catalog.models} == expected_display_names


def test_central_sampler_selection_is_opt_in() -> None:
    catalog = model_catalog(STAGING_APP_MODELS)
    assert session_pb2.HARNESS_CENTRAL_SAMPLER not in catalog.harnesses


if __name__ == "__main__":
    pytest_bazel.main()
