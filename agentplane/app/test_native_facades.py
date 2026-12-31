"""The real Go App process ends its Dispatcher streams and closes its database at SIGTERM."""

import asyncio
from collections.abc import AsyncIterator
from dataclasses import dataclass
from pathlib import Path
from typing import override

import grpc
import httpx
import pytest
import pytest_bazel
from google.protobuf import json_format
from sqlalchemy import text
from sqlalchemy.ext.asyncio import AsyncEngine

from agentplane.app.testing.connect_stream import ConnectStreamError, data_frames, rpc_stream
from agentplane.app.testing.go_app import AppProcess
from agentplane.app.testing.peer_tls import app_peer_tls
from agentplane.app.testing.replication_process import EnvironmentsAccess, app_process
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2, session_dispatcher_pb2_grpc
from agentplane.history_service.testing.fixtures import history_writer_namespaces
from agentplane.history_service.testing.go_service import WRITER, GoHistoryService
from agentplane.net.peertls import config_pb2
from agentplane.net.peertls.config import SESSION_DISPATCHER_URI

# gazelle:include_dep //agentplane/app/testing:app_fixtures
__all__ = ["history_writer_namespaces"]

pytest_plugins = ("agentplane.app.testing.app_fixtures",)

# gazelle:include_dep @pypi//protobuf


class Dispatcher(session_dispatcher_pb2_grpc.SessionDispatcherServiceServicer):
    def __init__(self) -> None:
        self.cancelled = asyncio.Event()

    @override
    async def WatchDispatches(self, request, context):
        try:
            yield session_dispatcher_pb2.WatchDispatchesResponse(caught_up={}, resume_token="test-dispatch-cursor")
            await asyncio.Event().wait()
        finally:
            self.cancelled.set()


@dataclass
class Peer:
    service: Dispatcher
    target: str
    tls: config_pb2.ClientTLS


@pytest.fixture
async def peer(tmp_path: Path) -> AsyncIterator[Peer]:
    service = Dispatcher()
    server = grpc.aio.server()
    session_dispatcher_pb2_grpc.add_SessionDispatcherServiceServicer_to_server(service, server)
    tls = app_peer_tls(tmp_path / "dispatcher", SESSION_DISPATCHER_URI)
    port = server.add_secure_port("127.0.0.1:0", tls.server_credentials)
    await server.start()
    try:
        yield Peer(service, f"127.0.0.1:{port}", tls.client)
    finally:
        await server.stop(grace=0)


@pytest.fixture
async def app(
    db_url: str, history_service: GoHistoryService, kubeconfig: Path, peer: Peer
) -> AsyncIterator[AppProcess]:
    async with app_process(
        db_url,
        history_service,
        environments=EnvironmentsAccess(kubeconfig, WRITER.namespace),
        gateway=None,
        config={
            "session_dispatcher_target": peer.target,
            "session_dispatcher_tls": json_format.MessageToDict(peer.tls, preserving_proto_field_name=True),
        },
    ) as process:
        yield process


async def test_sigterm_cancels_dispatcher_streams_and_closes_the_database(
    app: AppProcess, http: httpx.AsyncClient, engine: AsyncEngine, peer: Peer
) -> None:
    request = session_dispatcher_pb2.WatchDispatchesRequest(
        filter=session_dispatcher_pb2.DispatchFilter(session_id="test-dispatch-session")
    )
    async with rpc_stream(http, "dispatcher", "WatchDispatches", request, binary=True) as response:
        assert response.status_code == 200
        frames = data_frames(response)
        checkpoint = session_dispatcher_pb2.WatchDispatchesResponse.FromString(await anext(frames))
        assert checkpoint.HasField("caught_up")
        assert checkpoint.resume_token == "test-dispatch-cursor"
        app.process.terminate()
        async with asyncio.timeout(5):
            with pytest.raises(ConnectStreamError) as error:
                await anext(frames)
        assert error.value.code == "canceled"
    async with asyncio.timeout(5):
        await peer.service.cancelled.wait()
    async with asyncio.timeout(10):
        assert await app.process.process.wait() == 0, app.process.stderr.read_text()
    async with engine.connect() as connection:
        others = await connection.scalar(
            text("SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()")
        )
    assert others == 0


if __name__ == "__main__":
    pytest_bazel.main()
