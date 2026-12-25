"""History assertions shared by the native recovery contracts."""

from collections.abc import Callable

from agentplane.env.e2e.testing import events
from agentplane.history_service.testing.go_service import GoHistoryService
from agentplane.proto import event_log_pb2
from agentplane.testing.retry import assertion_attempts

# gazelle:include_dep @pypi//protobuf


async def recorded(
    history: GoHistoryService,
    session_id: str,
    after_cursor: int,
    predicate: Callable[[event_log_pb2.EventEntry], bool] = events.turn_completed,
    *,
    timeout_s: float = 20,
) -> list[event_log_pb2.EventEntry]:
    """Return the page after the cursor once it contains the expected Runtime event."""
    async for attempt in assertion_attempts(timeout=timeout_s, interval=0.05, reraise=True):
        with attempt:
            page = await history.reader.read_session_events(session_id, after_cursor=after_cursor, limit=1000)
            assert any(predicate(entry) for entry in page.entries), (session_id, after_cursor, page.last_cursor)
            return list(page.entries)
    raise AssertionError("History did not commit the expected Runtime event")
