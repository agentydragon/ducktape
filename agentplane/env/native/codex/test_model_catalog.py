"""Codex takes each turn's context window from its provider's catalog entry for that turn's model.

The Runtime only names the catalog URL and its token; `env/e2e/test_codex_catalog.py` covers that wiring.
"""

from __future__ import annotations

import pytest_bazel

from agentplane.env.native.codex import wire
from agentplane.env.native.codex.testing import model_catalog, responses_sse
from agentplane.env.native.codex.testing.async_run import CodexRun
from agentplane.env.native.codex.testing.harness import CodexHarness
from agentplane.env.native.codex.testing.model import MODEL
from agentplane.env.native.codex.testing.responses import OpenAIResponses

SMALL = 100_000
LARGE = 300_000
SWITCHED = "agentplane-switched-model"


async def _turn(run: CodexRun, openai_responses: OpenAIResponses, number: int, *, model: str = MODEL) -> int:
    """Run one turn on `model` and return the window Codex reported for it."""
    turn = await run.start_turn(f"Reply with exactly: TURN_{number}_OK", model=model)
    async with await openai_responses.await_next_request() as exchange:
        assert exchange.request.model == model
        await exchange.send(
            *responses_sse.response_stream([responses_sse.Message(f"TURN_{number}_OK")], model=model).events
        )
    assert (await turn.completed()).params.turn.status is wire.TurnStatus.COMPLETED
    windows: list[int] = [
        frame["params"]["tokenUsage"]["modelContextWindow"]
        for frame in run.native_frames()
        if frame.get("method") == "thread/tokenUsage/updated"
    ]
    return windows[-1]


async def test_catalog_edit_reaches_the_running_codex(codex: CodexHarness, openai_responses: OpenAIResponses) -> None:
    openai_responses.serve_catalog([model_catalog.entry(MODEL, context_window=SMALL)])
    async with codex.start(openai_responses, model_catalog_url=openai_responses.catalog_url) as run:
        assert await _turn(run, openai_responses, 1) == model_catalog.usable_window(SMALL)

        openai_responses.serve_catalog([model_catalog.entry(MODEL, context_window=LARGE)])
        # The reply that carries the changed `X-Models-Etag` makes Codex refetch; the turn after it uses the entry.
        await _turn(run, openai_responses, 2)
        assert await _turn(run, openai_responses, 3) == model_catalog.usable_window(LARGE)


async def test_a_turn_on_another_model_uses_that_models_entry(
    codex: CodexHarness, openai_responses: OpenAIResponses
) -> None:
    openai_responses.serve_catalog(
        [model_catalog.entry(MODEL, context_window=SMALL), model_catalog.entry(SWITCHED, context_window=LARGE)]
    )
    async with codex.start(openai_responses, model_catalog_url=openai_responses.catalog_url) as run:
        assert await _turn(run, openai_responses, 1) == model_catalog.usable_window(SMALL)
        assert await _turn(run, openai_responses, 2, model=SWITCHED) == model_catalog.usable_window(LARGE)


async def test_failing_catalog_refetch_keeps_the_last_entry_and_does_not_fail_turns(
    codex: CodexHarness, openai_responses: OpenAIResponses
) -> None:
    openai_responses.serve_catalog([model_catalog.entry(MODEL, context_window=SMALL)])
    async with codex.start(openai_responses, model_catalog_url=openai_responses.catalog_url) as run:
        await _turn(run, openai_responses, 1)
        fetches = len(openai_responses.catalog_authorizations)

        openai_responses.serve_catalog([model_catalog.entry(MODEL, context_window=LARGE)], status=500)
        # The reply that carries the changed `X-Models-Etag` makes Codex refetch before its turn completes.
        await _turn(run, openai_responses, 2)
        assert len(openai_responses.catalog_authorizations) > fetches
        assert await _turn(run, openai_responses, 3) == model_catalog.usable_window(SMALL)


if __name__ == "__main__":
    pytest_bazel.main()
