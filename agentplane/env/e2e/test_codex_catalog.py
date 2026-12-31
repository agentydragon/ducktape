"""The Runtime points Codex at its provider's model catalog, which Codex fetches with the Runtime's model token.

How Codex follows catalog edits, model switches and failed refetches is pinned on the binary alone in
`env/native/codex/test_model_catalog.py`.
"""

from __future__ import annotations

import pytest
import pytest_bazel

from agentplane.env.e2e.testing import events, launches
from agentplane.env.e2e.testing.driver import RunnerDriver
from agentplane.env.native.codex.testing import model_catalog
from agentplane.env.native.codex.testing.model import MODEL
from agentplane.env.native.codex.testing.responses import OpenAIResponses
from agentplane.proto import event_pb2, session_pb2
from agentplane.testing.scripted_model import ScriptedModel, Text

# The generated protocol stubs' own stub chain, which the mypy aspect resolves for direct deps only.
# gazelle:include_dep @pypi//protobuf

pytestmark = pytest.mark.parametrize("harness", [session_pb2.HARNESS_CODEX], ids=["codex"])

SMALL = 100_000


@pytest.fixture
def codex_endpoint(endpoint: object) -> OpenAIResponses:
    assert isinstance(endpoint, OpenAIResponses)
    return endpoint


async def test_context_window_comes_from_the_served_catalog_entry(
    driver: RunnerDriver, model: ScriptedModel, codex_endpoint: OpenAIResponses, spec: session_pb2.SessionSpec
) -> None:
    codex_endpoint.serve_catalog([model_catalog.entry(MODEL, context_window=SMALL)])
    session = await driver.attach("catalog-window-1", spec=spec)
    await session.submit_input("input-1", "Reply with exactly: CATALOG_OK")
    request = await model.request()
    await model.reply(request, Text("CATALOG_OK"))
    done = await session.until(events.turn_completed)
    assert done.event.turn_completed.status == event_pb2.TURN_STATUS_COMPLETED

    assert events.codex_context_windows(session.seen)[-1] == model_catalog.usable_window(SMALL)
    assert set(codex_endpoint.catalog_authorizations) == {f"Bearer {launches.TOKEN}"}


if __name__ == "__main__":
    pytest_bazel.main()
