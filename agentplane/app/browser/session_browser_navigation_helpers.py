"""Fixture-heavy setup shared by Session navigation and cache browser suites."""

from uuid import UUID

from agentplane.app.testing.history import SessionHistory
from agentplane.app.testing.http2_proxy import Ingress
from agentplane.app.testing.replication_source import ENVIRONMENT, ReplicationSource
from agentplane.app.testing.session_browser import create_browser_session
from agentplane.app.testing.session_test_support import SessionHTTP
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.history_service.testing.history import History
from agentplane.proto import event_pb2

type Navigation = tuple[list[UUID], list[ReplicationSource], Ingress]
type CachedSession = tuple[str, Ingress]


async def _seed_navigation_sessions(
    event_logs: SessionHistory,
    history: History,
    store: SessionHTTP,
    session_dispatcher: SessionDispatcherClient,
    environment: EnvironmentCluster,
    *,
    count: int,
) -> tuple[list[UUID], list[ReplicationSource]]:
    """Seed long transcripts so navigation and caching suites can verify realistic history windows."""
    sessions: list[UUID] = []
    sources: list[ReplicationSource] = []
    for number in range(count):
        source = ReplicationSource(environment_uid=environment.uid)
        source.attached.session_id = f"test-navigation-session-{number}"
        source.append(event_pb2.Event(harness_started=event_pb2.HarnessStarted(pid=123)))
        for index in range(130):
            if index % 10 == 0:
                if index:
                    source.append(
                        event_pb2.Event(
                            turn_completed=event_pb2.TurnCompleted(
                                turn_id=f"test-navigation-turn-{index - 10}", status=event_pb2.TURN_STATUS_COMPLETED
                            )
                        )
                    )
                source.append(
                    event_pb2.Event(turn_started=event_pb2.TurnStarted(turn_id=f"test-navigation-turn-{index}"))
                )
            item_id = f"test-navigation-item-{index}"
            source.append(
                event_pb2.Event(
                    item_started=event_pb2.ItemStarted(item_id=item_id, kind=event_pb2.ITEM_KIND_ASSISTANT_TEXT)
                )
            )
            source.append(
                event_pb2.Event(
                    item_completed=event_pb2.ItemCompleted(item_id=item_id, text=f"Session {number} message {index}")
                )
            )
        session = await event_logs.seed(ENVIRONMENT, source.attached.session_id)
        await create_browser_session(session_dispatcher, session, source, environment)
        await history.set_attached(session, source.attached)
        await history.record(session, source.entries)
        await store.rename(session, f"Test navigation session {number}")
        sessions.append(session)
        sources.append(source)
    return sessions, sources
