"""Per-test scripted model fixture for suites that play upstream replies."""

from collections.abc import AsyncIterator

import pytest

from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from util.net import Listener


@pytest.fixture
async def scripted(scripted_listener: Listener) -> AsyncIterator[ScriptedUpstream]:
    """Serve one model per test so unanswered requests fail that scenario."""
    upstream = ScriptedUpstream()
    async with upstream.serving(listener=scripted_listener.socket):
        yield upstream
