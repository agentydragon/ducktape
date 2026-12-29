"""Scripted Session history in the Go History Service's database.

A consumer under test reads it only through the History Service, as in production. Tests write a
Session's entries and feed state here as a runner pushes them to the ingress, and each write
returns once the service has folded it. `sessions` reads the fold's rows for assertions.
"""

from collections.abc import AsyncIterator, Sequence
from contextlib import asynccontextmanager
from pathlib import Path
from types import TracebackType
from typing import Self
from uuid import UUID

from sqlalchemy import func, select, text
from sqlalchemy.ext.asyncio import AsyncEngine, async_sessionmaker, create_async_engine

from agentplane.history_service.api import history_service_pb2
from agentplane.history_service.channels import Channel
from agentplane.history_service.fold.models import SessionViewCheckpoint, SessionViewEntity
from agentplane.history_service.testing.go_service import WRITER, GoHistoryService, go_history_service
from agentplane.history_service.testing.protojson import (
    session_view_entity_from_record,
    session_view_entity_state_bytes,
)
from agentplane.net.peertls.config import HISTORY_SERVICE_URI
from agentplane.policy.testing.policy_controller_process import PolicyControllers
from agentplane.proto import event_log_pb2, session_pb2
from agentplane.subjects import ServiceAccountRef
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer

# gazelle:include_dep @pypi//asyncpg
# gazelle:include_dep @pypi//protobuf


class History:
    """One test's scripted history in the database `service` runs on."""

    def __init__(self, service: GoHistoryService) -> None:
        self.service = service
        self.engine: AsyncEngine = create_async_engine(service.database_url)
        self.sessions = async_sessionmaker(self.engine, expire_on_commit=False)
        # The runner's latest snapshot per Session, announced again with every push: an announcement replaces the
        # stored feed state, and the service stores it only once the committed entries cover its cursor.
        self._attached: dict[UUID, session_pb2.Attached] = {}
        self._writers: dict[UUID, ServiceAccountRef] = {}

    async def open(
        self, session_id: UUID, *, environment_name: str | None = None, environment_namespace: str | None = None
    ) -> None:
        """Bind the Session to the test writer unless a writer already pushed it."""
        if await self._writer(session_id) is not None:
            return
        writer = self.service.default_writer
        if environment_name is not None:
            writer = ServiceAccountRef(namespace=writer.namespace, name=environment_name)
        if environment_name is not None and environment_namespace is not None:
            writer = await self._associate_writer_with_environment(writer, environment_name, environment_namespace)
        self._writers[session_id] = writer
        await self.service.push(session_id, [], writer=writer)

    async def _associate_writer_with_environment(
        self, writer: ServiceAccountRef, environment_name: str, environment_namespace: str
    ) -> ServiceAccountRef:
        """Give scripted writers the live Environment identity when a fixture Environment exists."""
        site = await self.service.writer_site(environment_namespace)
        if await site.find(environment_name) is None:
            return writer
        writer = ServiceAccountRef(namespace=environment_namespace, name=environment_name)
        await self.service.writer_channel_credentials(writer)
        return writer

    async def record(
        self,
        session_id: UUID,
        entries: Sequence[event_log_pb2.EventEntry],
        *,
        attached: session_pb2.Attached | None = None,
    ) -> None:
        """Push `entries` as the Session's writer and return once the fold has caught up with them.

        `attached` is the runner's snapshot with them, which replaces the Session's last one.
        """
        if attached is not None:
            self._attached[session_id] = attached = self._snapshot(session_id, attached)
        else:
            attached = self._attached.get(session_id)
        committed = await self.service.push(
            session_id, entries, writer=await self._bound_writer(session_id), attached=attached
        )
        await self._folded(session_id, committed, attached)

    async def set_attached(self, session_id: UUID, attached: session_pb2.Attached) -> None:
        """Announce the runner's snapshot. A snapshot ahead of the Session's entries is stored once they cover it."""
        snapshot = self._snapshot(session_id, attached)
        self._attached[session_id] = snapshot
        committed = await self.service.push(
            session_id, [], writer=await self._bound_writer(session_id), attached=snapshot
        )
        await self._folded(session_id, committed, snapshot)

    @staticmethod
    def _snapshot(session_id: UUID, attached: session_pb2.Attached) -> session_pb2.Attached:
        snapshot = session_pb2.Attached()
        snapshot.CopyFrom(attached)
        snapshot.session_id = str(session_id)
        return snapshot

    async def fail_feed(self, session_id: UUID, *, error: str, error_cursor: int | None = None) -> None:
        """A folded failure state for UI tests, not a fake archive failure."""
        async with self.sessions.begin() as session:
            checkpoint = await session.get(SessionViewCheckpoint, session_id)
            if checkpoint is None:
                raise ValueError("record the Session's first entries before failing its feed")
            row = await session.get(
                SessionViewEntity, (session_id, checkpoint.projection_epoch, "view_state", "current")
            )
            if row is None:
                raise ValueError("Session view checkpoint has no current controls")
            view = session_view_entity_from_record(row)
            operational = view.view_state.operational
            operational.status = history_service_pb2.SESSION_VIEW_FEED_STATUS_FAILED
            operational.last_verified_cursor = checkpoint.through_cursor
            if error_cursor is not None:
                operational.feed_error.cursor = error_cursor
            operational.feed_error.message = error
            row.state = session_view_entity_state_bytes(view)
            await session.execute(select(func.pg_notify(Channel.SUMMARIES, "")))

    @asynccontextmanager
    async def fence_ingress(self, session_id: UUID) -> AsyncIterator[None]:
        """Hold the History row the runner ingress updates, until the caller leaves the context."""
        async with self.engine.begin() as connection:
            row = await connection.execute(
                text("SELECT 1 FROM session_history WHERE id = :id FOR UPDATE"), {"id": session_id}
            )
            if row.first() is None:
                raise ValueError(f"create Session {session_id} before fencing its ingress")
            yield

    async def _writer(self, session_id: UUID) -> ServiceAccountRef | None:
        async with self.engine.connect() as connection:
            row = (
                await connection.execute(
                    text("SELECT writer_namespace, writer_name FROM session_history WHERE id = :id"), {"id": session_id}
                )
            ).first()
        if row is None:
            return None
        if row.writer_namespace is None or row.writer_name is None:
            return self._writers.get(session_id)
        return ServiceAccountRef(namespace=row.writer_namespace, name=row.writer_name)

    async def _bound_writer(self, session_id: UUID) -> ServiceAccountRef:
        writer = self._writers.get(session_id) or await self._writer(session_id)
        if writer is None:
            raise ValueError("record the Session first")
        return writer

    async def _folded(self, session_id: UUID, committed: int, attached: session_pb2.Attached | None) -> None:
        """Wait for the summary to show the entries through `committed` and, once they cover it, `attached`."""

        def shows(summary: history_service_pb2.SessionSummary) -> bool:
            if summary.folded_through < committed:
                return False
            if attached is None or attached.last_cursor > committed:
                return True
            # The summary's snapshot is the runner's with the entries after it applied.
            if attached.last_cursor == committed:
                return summary.attached == attached
            return summary.attached.last_cursor == committed

        await self.service.settled(session_id, shows)

    async def __aenter__(self) -> Self:
        return self

    async def __aexit__(
        self, exc_type: type[BaseException] | None, exc: BaseException | None, tb: TracebackType | None
    ) -> None:
        await self.close()

    async def close(self) -> None:
        await self.engine.dispose()


@asynccontextmanager
async def scripted_history(
    database_url: str, *, api: KubernetesApiServer, policy_controllers: PolicyControllers, directory: Path
) -> AsyncIterator[History]:
    """The Go History Service on `database_url`, which the Go migrator has built, and a `History` scripting it."""
    async with (
        go_history_service(
            database_url,
            api=api,
            policy_controller=await policy_controllers.serving(
                WRITER.namespace, workload_readers=frozenset({HISTORY_SERVICE_URI})
            ),
            policy_controllers=policy_controllers,
            directory=directory,
        ) as service,
        History(service) as history,
    ):
        yield history
