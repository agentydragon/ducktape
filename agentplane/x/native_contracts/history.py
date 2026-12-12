"""History assertions shared by the native recovery contracts."""

from collections.abc import Callable

from tenacity import AsyncRetrying, retry_if_exception_type, stop_after_delay, wait_fixed

from agentplane.env.e2e.testing import events
from agentplane.history_service.testing.go_service import GoHistoryService
from agentplane.proto import event_log_pb2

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
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(timeout_s),
        wait=wait_fixed(0.05),
        retry=retry_if_exception_type(AssertionError),
        reraise=True,
    ):
        with attempt:
            page = await history.reader.read_session_events(session_id, after_cursor=after_cursor, limit=1000)
            assert any(predicate(entry) for entry in page.entries), (session_id, after_cursor, page.last_cursor)
            return list(page.entries)
    raise AssertionError("History did not commit the expected Runtime event")
