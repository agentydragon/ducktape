"""Agentplane picker selections and context overrides for the configured harnesses."""

import pytest
import pytest_bazel

from agentplane.proto import session_pb2
from cluster.cdk8s.agentplane.app_settings import model_catalog
from cluster.cdk8s.agentplane.model_selections import (
    QWEN4_CHAT_ROUTES,
    RUNNER_CONTEXT_OVERRIDES,
    STAGING_APP_MODELS,
    HarnessRoutes,
    model_configs,
    staging_app_models_for_backend,
)
from cluster.cdk8s.ollama.backend import WYRM2_BACKEND, Backend
from model_catalog.catalog import (
    BASALT_QWEN4,
    GPT6_LUNA_RESPONSES,
    QWEN4_35B_A3B,
    TABBYAPI_QWEN_318,
    TABBYAPI_QWEN_ABLITERATED,
    TABBYAPI_QWEN_STOCK,
    Provider,
)

TABBY_ROUTES = (TABBYAPI_QWEN_STOCK, TABBYAPI_QWEN_318, TABBYAPI_QWEN_ABLITERATED)


def test_ingress_serves_only_claude_routes_with_an_override() -> None:
    route = TABBYAPI_QWEN_STOCK
    [window] = model_configs(HarnessRoutes(claude=(route,), codex=()))
    assert window.model == route.id
    assert window.total_context_budget_tokens == RUNNER_CONTEXT_OVERRIDES[route]
    # GPT-6 has known metadata, but no configured runner override.
    assert GPT6_LUNA_RESPONSES.model.limits is not None
    assert model_configs(HarnessRoutes(claude=(GPT6_LUNA_RESPONSES,), codex=())) == []


def test_codex_overrides_are_catalog_entries_not_ingress_model_configs() -> None:
    route = TABBYAPI_QWEN_STOCK
    assert route in RUNNER_CONTEXT_OVERRIDES
    assert model_configs(HarnessRoutes(claude=(), codex=(route,))) == []


def test_central_sampler_selection_is_opt_in() -> None:
    catalog = model_catalog(STAGING_APP_MODELS)
    assert session_pb2.HARNESS_CENTRAL_SAMPLER not in catalog.harnesses


@pytest.mark.parametrize("backend", [Backend.TABBYAPI, Backend.BASALT])
def test_wyrm2_backend_selects_only_its_local_models(backend: Backend) -> None:
    assert QWEN4_CHAT_ROUTES == (QWEN4_35B_A3B, BASALT_QWEN4)
    models = staging_app_models_for_backend(backend)
    selected_routes = (*models.all, *models.central_sampler_chat)
    local_routes = [
        route for route in selected_routes if route.upstream.provider in (Provider.TABBYAPI, Provider.BASALT)
    ]
    catalog = model_catalog(models, central_sampler_enabled=True)
    option_ids = {option.model for option in catalog.models}

    if backend is Backend.BASALT:
        assert local_routes == [BASALT_QWEN4]
        assert models.central_sampler_chat == (BASALT_QWEN4,)
        assert BASALT_QWEN4.id in catalog.harnesses[session_pb2.HARNESS_CENTRAL_SAMPLER]
        assert {route.id for route in TABBY_ROUTES}.isdisjoint(option_ids)
        [option] = [option for option in catalog.models if option.model == BASALT_QWEN4.id]
        assert option.display_name.endswith("— Basalt Chat Completions")
        assert option.reasoning_efforts == ["high"]
        assert option.default_reasoning_effort == "high"
    else:
        assert set(local_routes) == {*TABBY_ROUTES, QWEN4_35B_A3B}
        assert models.central_sampler_chat == (*TABBY_ROUTES, QWEN4_35B_A3B)
        assert BASALT_QWEN4 not in local_routes
        assert {route.id for route in TABBY_ROUTES} <= set(catalog.harnesses[session_pb2.HARNESS_CODEX])
        assert BASALT_QWEN4.id not in option_ids


def test_current_staging_routes_follow_wyrm2_backend_flag() -> None:
    assert staging_app_models_for_backend(WYRM2_BACKEND) == STAGING_APP_MODELS


if __name__ == "__main__":
    pytest_bazel.main()
