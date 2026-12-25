"""Lane fallbacks cannot expand authorization beyond served, allowed routes."""

from dataclasses import replace

import pytest
import pytest_bazel

from model_catalog.catalog import (
    BASALT_MUSE,
    BASALT_NANO,
    BASALT_NANO_ABLITERATED,
    BASALT_QWEN4,
    BASALT_QWEN4_ABLITERATED,
    BASALT_ROUTES,
    GPT6_2_ASTRA_MESSAGES,
    GPT6_LUNA_MESSAGES,
    QWEN4_35B_A3B,
)
from model_catalog.policies import AGENTPLANE_STAGING_MODEL_LANES, KEY_MODEL_LANES, ModelLaneRoutes


def test_qwen4_access_is_independent_of_flash_next_and_experiment_keys() -> None:
    lanes = {name for name, lane in KEY_MODEL_LANES.items() if QWEN4_35B_A3B in lane.allowed}
    assert lanes == {"tabbyapi_qwen4_client_models"}
    assert lanes <= set(AGENTPLANE_STAGING_MODEL_LANES)


def test_basalt_access_by_client() -> None:
    lanes = {
        name: set(lane.allowed).intersection(BASALT_ROUTES)
        for name, lane in KEY_MODEL_LANES.items()
        if not set(lane.allowed).isdisjoint(BASALT_ROUTES)
    }
    assert lanes == {
        "basalt_chat_client_models": {BASALT_QWEN4, BASALT_MUSE, BASALT_NANO, BASALT_NANO_ABLITERATED},
        "basalt_agentplane_models": {BASALT_MUSE, BASALT_NANO, BASALT_QWEN4_ABLITERATED},
    }
    assert set(lanes).intersection(AGENTPLANE_STAGING_MODEL_LANES) == {"basalt_agentplane_models"}


def test_lane_cannot_authorize_an_unserved_route() -> None:
    route = replace(GPT6_LUNA_MESSAGES, model=replace(GPT6_LUNA_MESSAGES.model, id="not-served"))
    with pytest.raises(ValueError, match="unserved routes"):
        ModelLaneRoutes(allowed=(route,))


def test_fallback_does_not_grant_access() -> None:
    with pytest.raises(ValueError, match="fallback routes outside its allowlist"):
        ModelLaneRoutes(allowed=(GPT6_LUNA_MESSAGES,), fallbacks=(GPT6_2_ASTRA_MESSAGES,))


if __name__ == "__main__":
    pytest_bazel.main()
