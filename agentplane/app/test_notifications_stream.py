"""Notification watches through the real Go server and signed operator login."""

import asyncio
import json
from collections.abc import AsyncIterator
from dataclasses import dataclass
from pathlib import Path
from uuid import uuid4

import grpc
import httpx
import pytest
import pytest_bazel
from google.protobuf import json_format

from agentplane.app.testing.notifications import FakeNotifications
from agentplane.app.testing.peer_tls import app_peer_tls
from agentplane.app.testing.replication_process import AppProcess
from agentplane.net.peertls import config_pb2
from agentplane.net.peertls.config import NOTIFICATIONS_URI
from agentplane.notification_service.api.notifications import notifications_pb2 as pb, notifications_pb2_grpc as rpc

# gazelle:include_dep @pypi//protobuf


# gazelle:include_dep //agentplane/app/testing:integration_fixtures
pytest_plugins = ("agentplane.app.testing.integration_fixtures",)


def watch(session_id: str) -> str:
    return f"/upstream/notifications/v1/sessions/{session_id}/subscriptions:watch"


@dataclass
class Peer:
    service: FakeNotifications
    target: str
    tls: config_pb2.ClientTLS


@pytest.fixture
async def peer(tmp_path: Path) -> AsyncIterator[Peer]:
    service = FakeNotifications()
    server = grpc.aio.server()
    rpc.add_NotificationsServicer_to_server(service, server)
    tls = app_peer_tls(tmp_path / "notifications", NOTIFICATIONS_URI)
    port = server.add_secure_port("127.0.0.1:0", tls.server_credentials)
    await server.start()
    try:
        yield Peer(service, f"http://127.0.0.1:{port}", tls.client)
    finally:
        await server.stop(grace=0)


@pytest.fixture
def app_config(peer: Peer) -> dict[str, object]:
    return {
        "notifications_url": peer.target,
        "notifications_tls": json_format.MessageToDict(peer.tls, preserving_proto_field_name=True),
    }


async def test_session_watch_binds_session_with_the_app_svid(http: httpx.AsyncClient, peer: Peer) -> None:
    session_id = str(uuid4())
    peer.service.watch_script.put_nowait(pb.WatchSubscriptionsResponse(snapshot=pb.SubscriptionSnapshot()))
    peer.service.watch_script.put_nowait(None)
    response = await http.get(watch(session_id))
    assert response.status_code == 200, response.text
    assert json.loads(response.text.splitlines()[0])["result"]["snapshot"] == {"subscriptions": []}
    assert peer.service.requests == [pb.WatchSubscriptionsRequest(session_id=session_id)]
    assert peer.service.tokens == [None]


@pytest.mark.parametrize("ending", ["failure", "eof", "disconnect", "sigterm", "logout"])
async def test_notification_stream_closes_and_cancels_upstream(
    app: AppProcess, http: httpx.AsyncClient, peer: Peer, ending: str
) -> None:
    peer.service.watch_script.put_nowait(pb.WatchSubscriptionsResponse(snapshot=pb.SubscriptionSnapshot()))
    async with http.stream("GET", watch(str(uuid4()))) as response:
        assert response.status_code == 200
        lines = response.aiter_lines()
        assert json.loads(await anext(lines))["result"]["snapshot"] == {"subscriptions": []}
        if ending == "failure":
            peer.service.watch_script.put_nowait(grpc.StatusCode.UNAVAILABLE)
        elif ending == "eof":
            peer.service.watch_script.put_nowait(None)
        elif ending == "sigterm":
            app.process.terminate()
        elif ending == "logout":
            assert (await http.post("/auth/logout")).status_code == 303
        if ending != "disconnect":
            async with asyncio.timeout(5):
                remaining = [json.loads(line) async for line in lines]
            if ending == "failure":
                assert len(remaining) == 1
                assert remaining[0]["error"]["code"] == grpc.StatusCode.UNAVAILABLE.value[0]
                assert remaining[0]["error"]["message"] == "scripted failure"
            elif ending in {"sigterm", "logout"}:
                assert len(remaining) == 1
                assert remaining[0]["error"]["code"] == grpc.StatusCode.CANCELLED.value[0]
                assert remaining[0]["error"]["message"] == "context canceled"
            else:
                assert remaining == []
    if ending in {"disconnect", "sigterm", "logout"}:
        async with asyncio.timeout(5):
            await peer.service.hung_up.wait()


async def test_notification_watch_requires_browser_login(app: AppProcess, operator_auth: dict[str, str]) -> None:
    # A valid operator ID token identifies the caller but does not establish a browser session.
    async with httpx.AsyncClient(base_url=app.url, headers=operator_auth) as bearer:
        response = await bearer.get(watch(str(uuid4())))
    assert response.status_code == 403


if __name__ == "__main__":
    pytest_bazel.main()
