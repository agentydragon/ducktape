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
    """Select a scripted model or the live client for the same test.

    In MOCK mode, delegates to mock_cls.mock() so the generator runs.
    In LIVE mode, returns a live OpenAI client; the generator is never executed.

    Usage::

        async def test_foo(mock_or_live, ...):
            @mock_or_live(DecoratorMock)
            def client(m: DecoratorMock):
                yield
                yield m.assistant_text("done")

            agent = Agent(client=client, ...)
    """

    def factory(mock_cls, *args, **kwargs):
        if request.param:
            live_client = build_client(live_openai_model)
            return lambda fn: live_client
        return mock_cls.mock(*args, **kwargs)

    return factory
