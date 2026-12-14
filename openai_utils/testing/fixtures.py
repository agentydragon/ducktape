"""Shared pytest fixtures and utilities for OpenAI testing."""

from __future__ import annotations

import os

import pytest

from openai_utils.client_factory import build_client


@pytest.fixture
def live_openai_model() -> str:
    """Return the model to use for live tests."""
    return os.getenv("OPENAI_MODEL", "gpt-4o-mini")


@pytest.fixture(
    params=[pytest.param(False, id="mock"), pytest.param(True, id="live", marks=pytest.mark.live_openai_api)]
)
def mock_or_live(request, live_openai_model):
    """Use @mock_or_live(DecoratorMock) to run a script or bypass it entirely with a live client."""

    def factory(mock_cls):
        if request.param:
            return lambda fn: build_client(live_openai_model)
        return mock_cls

    return factory
