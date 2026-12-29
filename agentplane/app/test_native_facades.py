"""Real Go HTTP -> Connect-Go Dispatcher proxy, with operator-session cancellation."""

import asyncio
from collections.abc import AsyncIterator
from dataclasses import dataclass
from pathlib import Path
from typing import override
from uuid import uuid4

import grpc
import httpx
import pytest
import pytest_bazel
from google.protobuf import json_format
from sqlalchemy import text
from sqlalchemy.ext.asyncio import AsyncEngine

from agentplane.app.testing.connect import rpc
from agentplane.app.testing.connect_stream import ConnectStreamError, results, rpc_stream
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
        self.authorization: list[str] = []
        self.requests: list[session_dispatcher_pb2.ListDispatchesRequest] = []
        self.receipt_pages: list[session_dispatcher_pb2.ListSessionDispatchesRequest] = []
        self.watches: list[session_dispatcher_pb2.WatchDispatchesRequest] = []
        self.cancelled = asyncio.Event()
        self.reject_watch: grpc.StatusCode | None = None
        self.clean_eof = False
        self.inventory_requests: list[session_dispatcher_pb2.WatchSessionsRequest] = []
        self.inventory_updates: asyncio.Queue[session_dispatcher_pb2.Session] = asyncio.Queue()
        self.inventory_cancelled = asyncio.Event()
        self.sessions: dict[str, session_dispatcher_pb2.Session] = {}

    @override
    async def GetSession(self, request, context):
        session = self.sessions.get(request.session_id)
        if session is None:
            await context.abort(grpc.StatusCode.NOT_FOUND, "Session not found")
        return session_dispatcher_pb2.GetSessionResponse(session=session)

    def record_authorization(self, context: grpc.aio.ServicerContext) -> None:
        self.authorization.extend(
            str(value) for key, value in (context.invocation_metadata() or ()) if key == "authorization"
        )

    @override
    async def WatchSessions(self, request, context):
        self.inventory_requests.append(request)
        session = session_dispatcher_pb2.Session(
            session_id="10000000-0000-4000-8000-000000000031",
            status=session_dispatcher_pb2.SessionStatus(
                materialization=session_dispatcher_pb2.SessionStatus.MATERIALIZATION_WAITING
            ),
        )
        session.created_at.FromSeconds(1_700_000_000)
        try:
            yield session_dispatcher_pb2.WatchSessionsResponse(session=session, resume_token="test-snapshot-token")
            yield session_dispatcher_pb2.WatchSessionsResponse(caught_up={}, resume_token="test-snapshot-token")
            while True:
                updated = await self.inventory_updates.get()
                yield session_dispatcher_pb2.WatchSessionsResponse(session=updated, resume_token="test-update-token")
        finally:
            self.inventory_cancelled.set()

    @override
    async def BatchGetDispatches(self, request, context):
        return session_dispatcher_pb2.BatchGetDispatchesResponse(
            results=[
                session_dispatcher_pb2.BatchGetDispatchesResponse.Result(command_id=key, not_found={})
                for key in request.command_ids
            ]
        )

    @override
    async def ListSessionDispatches(self, request, context):
        self.receipt_pages.append(request)
        return session_dispatcher_pb2.ListSessionDispatchesResponse(
            dispatches=[session_dispatcher_pb2.Dispatch(command_id="test-command", receipt_version=9007199254740993)],
            coverage=session_dispatcher_pb2.ListSessionDispatchesResponse.COVERAGE_RETAINED_DISPATCH_ROWS,
        )

    @override
    async def ListDispatches(self, request, context):
        self.record_authorization(context)
        self.requests.append(request)
        return session_dispatcher_pb2.ListDispatchesResponse()

    @override
    async def WatchDispatches(self, request, context):
        self.record_authorization(context)
        self.watches.append(request)
        if self.reject_watch is not None:
            await context.abort(self.reject_watch, "test refusal")
        await context.send_initial_metadata((("x-backend-private", "must-not-reach-browser"),))
        try:
            yield session_dispatcher_pb2.WatchDispatchesResponse(caught_up={}, resume_token="test-dispatch-cursor")
            if not self.clean_eof:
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
def app_config(peer: Peer) -> dict[str, object]:
    return {
        "session_dispatcher_target": peer.target,
        "session_dispatcher_tls": json_format.MessageToDict(peer.tls, preserving_proto_field_name=True),
    }


@pytest.fixture
def environments(kubeconfig: Path) -> EnvironmentsAccess:
    return EnvironmentsAccess(kubeconfig, WRITER.namespace)


@pytest.fixture
async def app(
    db_url: str, history_service: GoHistoryService, environments: EnvironmentsAccess, app_config: dict[str, object]
) -> AsyncIterator[AppProcess]:
    # app_config already points both replicas at the test's mTLS Dispatcher peer.
    async with app_process(
        db_url, history_service, environments=environments, gateway=None, config=app_config
    ) as process:
        yield process


async def test_dispatcher_preserves_filters_presents_app_svid_and_filters_headers(
    http: httpx.AsyncClient, peer: Peer
) -> None:
    params = {"filter": {"sessionId": "session-1", "commandIds": ["one", "two"]}}
    listed = await rpc(http, "dispatcher", "ListDispatches", params)
    assert listed.status_code == 200, listed.text
    assert listed.json() == {}
    assert peer.service.requests[0].filter.session_id == "session-1"
    assert list(peer.service.requests[0].filter.command_ids) == ["one", "two"]
    async with rpc_stream(
        http, "dispatcher", "WatchDispatches", {**params, "resumeToken": "test-request-cursor"}
    ) as response:
        assert response.status_code == 200
        assert response.headers["cache-control"] == "no-store"
        assert response.headers["x-accel-buffering"] == "no"
        assert not any(key.startswith("grpc-metadata-") for key in response.headers)
        frames = results(response)
        assert await anext(frames) == {"caughtUp": {}, "resumeToken": "test-dispatch-cursor"}
    async with asyncio.timeout(5):
        await peer.service.cancelled.wait()
    assert peer.service.authorization == []
    assert peer.service.watches[0].filter == peer.service.requests[0].filter
    assert peer.service.watches[0].resume_token == "test-request-cursor"


async def test_session_receipt_page_preserves_scope_and_cursor(http: httpx.AsyncClient, peer: Peer) -> None:
    response = await rpc(
        http, "dispatcher", "ListSessionDispatches", {"sessionId": "test-session", "limit": 4, "pageToken": "test-page"}
    )
    assert response.status_code == 200, response.text
    assert response.json()["coverage"] == "COVERAGE_RETAINED_DISPATCH_ROWS"
    assert response.json()["dispatches"][0]["receiptVersion"] == "9007199254740993"
    assert peer.service.receipt_pages == [
        session_dispatcher_pb2.ListSessionDispatchesRequest(session_id="test-session", limit=4, page_token="test-page")
    ]
    batch = await rpc(
        http, "dispatcher", "BatchGetDispatches", {"sessionId": "test-session", "commandIds": ["two", "one"]}
    )
    assert batch.status_code == 200
    assert batch.json()["results"] == [{"commandId": key, "notFound": {}} for key in ("two", "one")]


async def expect_cancellation(frames: AsyncIterator[object]) -> None:
    with pytest.raises(ConnectStreamError) as error:
        await anext(frames)
    assert error.value.code == "canceled"


@pytest.mark.parametrize("ending", ["logout", "expiry", "disconnect", "sigterm"])
async def test_dispatcher_stream_cancels_upstream_and_closes_cleanly(
    app: AppProcess, http: httpx.AsyncClient, engine: AsyncEngine, peer: Peer, ending: str
) -> None:
    async with rpc_stream(http, "dispatcher", "WatchDispatches") as response:
        assert response.status_code == 200
        frames = results(response)
        assert "caughtUp" in await anext(frames)
        if ending == "logout":
            assert (await http.post("/auth/logout")).status_code == 303
        elif ending == "expiry":
            async with engine.begin() as connection:
                await connection.execute(
                    text("UPDATE operator_browser_session SET expires_at = now() - interval '1 second'")
                )
                await connection.execute(text("SELECT pg_notify('agentplane_operator_sessions', '')"))
        elif ending == "sigterm":
            app.process.terminate()
        if ending != "disconnect":
            async with asyncio.timeout(5):
                await expect_cancellation(frames)
    async with asyncio.timeout(5):
        await peer.service.cancelled.wait()
    if ending == "sigterm":
        async with asyncio.timeout(10):
            assert await app.process.process.wait() == 0, app.process.stderr.read_text()
        async with engine.connect() as connection:
            assert (
                await connection.scalar(
                    text(
                        "SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()"
                    )
                )
                == 0
            )


@pytest.mark.parametrize("code", [grpc.StatusCode.UNAUTHENTICATED, grpc.StatusCode.OUT_OF_RANGE])
async def test_dispatcher_watch_refusal_ends_stream(http: httpx.AsyncClient, peer: Peer, code: grpc.StatusCode) -> None:
    peer.service.reject_watch = code
    async with rpc_stream(http, "dispatcher", "WatchDispatches") as response:
        assert response.status_code == 200
        with pytest.raises(ConnectStreamError) as error:
            await anext(results(response))
        assert error.value.code == code.name.lower()


async def test_clean_grpc_eof_ends_browser_watch(http: httpx.AsyncClient, peer: Peer) -> None:
    peer.service.clean_eof = True
    async with rpc_stream(http, "dispatcher", "WatchDispatches") as response:
        assert response.status_code == 200
        assert [frame async for frame in results(response)] == [{"caughtUp": {}, "resumeToken": "test-dispatch-cursor"}]


async def test_another_replica_logout_ends_only_its_sessions_stream(
    app: AppProcess,
    http: httpx.AsyncClient,
    peer: Peer,
    db_url: str,
    history_service: GoHistoryService,
    environments: EnvironmentsAccess,
    app_config: dict[str, object],
) -> None:
    async with (
        app_process(db_url, history_service, environments=environments, gateway=None, config=app_config) as replica,
        httpx.AsyncClient(base_url=replica.url, headers={"Origin": replica.url}) as other,
    ):
        async with rpc_stream(http, "dispatcher", "WatchDispatches") as response:
            frames = results(response)
            assert "caughtUp" in await anext(frames)
            unrelated = await other.post("/auth/logout", cookies=replica.cookies)
            assert unrelated.status_code == 303
            assert not peer.service.cancelled.is_set()
            # A request through this stream's still-live session continues to work.
            assert (await http.get("/auth/me")).status_code == 200
            ended = await other.post("/auth/logout", cookies=app.cookies)
            assert ended.status_code == 303
            async with asyncio.timeout(5):
                await expect_cancellation(frames)
        async with asyncio.timeout(5):
            await peer.service.cancelled.wait()


async def test_draft_presence_requires_the_requested_session(http: httpx.AsyncClient, peer: Peer) -> None:
    visible, hidden = str(uuid4()), str(uuid4())
    account = (await rpc(http, "app", "ListDraftPresence")).raise_for_status().json()["accountKey"]
    for session_id in (visible, hidden):
        peer.service.sessions[session_id] = session_dispatcher_pb2.Session(session_id=session_id)
        target = {"attachment": {"sessionId": session_id}}
        assert (await rpc(http, "app", "ListDrafts", target)).raise_for_status().json()["accountKey"] == account
        body = {"accountKey": account, "revisionId": str(uuid4()), "text": "unsent"}
        assert (await rpc(http, "app", "WriteDraft", {**target, **body})).status_code == 400
        body["revisionId"] = "11111111-1111-8111-8111-111100000001"
        (await rpc(http, "app", "WriteDraft", {**target, **body})).raise_for_status()
    assert set((await rpc(http, "app", "ListDraftPresence")).raise_for_status().json()["sessionIds"]) == {
        visible,
        hidden,
    }
    del peer.service.sessions[hidden]
    assert (await rpc(http, "app", "ListDraftPresence")).raise_for_status().json()["sessionIds"] == [visible]
    peer.service.sessions[hidden] = peer.service.sessions[visible]
    assert (await rpc(http, "app", "ListDraftPresence")).status_code == 503


async def test_authored_drafts_are_independent_of_sessions(http: httpx.AsyncClient, peer: Peer) -> None:
    shared_id = str(uuid4())
    target = {"attachment": {"authoredThreadId": shared_id}}
    listing = (await rpc(http, "app", "ListDrafts", target)).raise_for_status().json()
    body = {**target, "revisionId": "11111111-1111-8111-8111-111100000001", "text": "private"}
    assert (await rpc(http, "app", "WriteDraft", {**body, "accountKey": "other"})).status_code == 403
    body["accountKey"] = listing["accountKey"]
    (await rpc(http, "app", "WriteDraft", body)).raise_for_status()
    peer.service.sessions[shared_id] = session_dispatcher_pb2.Session(session_id=shared_id)
    assert (await rpc(http, "app", "ListDrafts")).status_code == 400
    for invalid in ({}, {"sessionId": shared_id, "authoredThreadId": shared_id}):
        assert (await rpc(http, "app", "WriteDraft", {**body, "attachment": invalid})).status_code == 400
    presence = (await rpc(http, "app", "ListDraftPresence")).raise_for_status().json()
    assert presence["authoredThreadIds"] == [shared_id]
    assert not presence.get("sessionIds")
    for other in ({"sessionId": shared_id}, {"authoredThreadId": str(uuid4())}):
        assert not (await rpc(http, "app", "ListDrafts", {"attachment": other})).raise_for_status().json().get("drafts")
    (draft,) = (await rpc(http, "app", "ListDrafts", target)).raise_for_status().json()["drafts"]
    assert draft["text"] == "private"

    # Reuse both the target UUID and revision ID. Retiring and replaying the
    # Session draft must leave the authored draft visible and unchanged.
    session = {"attachment": {"sessionId": shared_id}}
    edit = {**body, **session, "text": "session only"}
    (await rpc(http, "app", "WriteDraft", edit)).raise_for_status()
    presence = (await rpc(http, "app", "ListDraftPresence")).raise_for_status().json()
    assert presence["sessionIds"] == presence["authoredThreadIds"] == [shared_id]
    (saved,) = (await rpc(http, "app", "ListDrafts", session)).raise_for_status().json()["drafts"]
    assert saved["text"] == "session only"

    retire = {**edit, "baseRevisionId": edit["revisionId"], "revisionId": str(uuid4()), "text": ""}
    (await rpc(http, "app", "WriteDraft", retire)).raise_for_status()
    (await rpc(http, "app", "WriteDraft", edit)).raise_for_status()
    assert not (await rpc(http, "app", "ListDrafts", session)).raise_for_status().json().get("drafts")
    presence = (await rpc(http, "app", "ListDraftPresence")).raise_for_status().json()
    assert not presence.get("sessionIds")
    assert presence["authoredThreadIds"] == [shared_id]
    assert (await rpc(http, "app", "ListDrafts", target)).raise_for_status().json()["drafts"] == [draft]


async def test_notice_acknowledgements_follow_only_the_same_operator_across_logins_and_replicas(
    app: AppProcess,
    http: httpx.AsyncClient,
    peer: Peer,
    db_url: str,
    history_service: GoHistoryService,
    environments: EnvironmentsAccess,
    app_config: dict[str, object],
) -> None:
    session_id = "10000000-0000-4000-8000-000000000042"
    other_id = "10000000-0000-4000-8000-000000000043"
    peer.service.sessions[session_id] = session_dispatcher_pb2.Session(session_id=session_id)
    peer.service.sessions[other_id] = session_dispatcher_pb2.Session(session_id=other_id)

    async def acknowledge(client: httpx.AsyncClient, notice: dict[str, str]) -> httpx.Response:
        return await rpc(client, "app", "AcknowledgeCommandNotice", {"sessionId": session_id, "notice": notice})

    async def lookup(
        client: httpx.AsyncClient, notices: list[dict[str, str]], target_id: str = session_id
    ) -> httpx.Response:
        return await rpc(
            client, "app", "BatchGetCommandNoticeAcknowledgements", {"sessionId": target_id, "notices": notices}
        )

    async def page(
        client: httpx.AsyncClient, params: dict[str, object] | None = None, target_id: str = session_id
    ) -> httpx.Response:
        return await rpc(client, "app", "ListCommandNoticeAcknowledgements", {"sessionId": target_id, **(params or {})})

    # Adjacent int64 values past JavaScript's maximum exact integer must stay distinct.
    older = {"commandId": "shared-command", "receiptVersion": "40000000000000001"}
    newer = {"commandId": "shared-command", "receiptVersion": "40000000000000002"}
    execution = {"commandId": "shared-command", "outcomeCursor": "40000000000000001"}
    later_execution = {"commandId": "shared-command", "outcomeCursor": "40000000000000002"}
    assert (await acknowledge(http, older)).status_code == 200
    assert (await acknowledge(http, execution)).status_code == 200
    # Sign in again with the same issuer and subject, obtaining an independent browser login.
    await app.authenticate()
    assert app.cookies != http.cookies
    async with (
        app_process(
            db_url,
            history_service,
            environments=environments,
            gateway=None,
            config=app_config | {"notice_page_size": 1},
        ) as replica,
        httpx.AsyncClient(base_url=replica.url, cookies=app.cookies, headers={"Origin": replica.url}) as other,
        # This login uses the other test issuer but has the same username and subject.
        httpx.AsyncClient(base_url=replica.url, cookies=replica.cookies, headers={"Origin": replica.url}) as unrelated,
    ):
        response = await lookup(other, [older, newer])
        response.raise_for_status()
        (first_ack,) = response.json()["acknowledgements"]
        assert first_ack["notice"] == older
        assert first_ack["acknowledgedAt"]
        execution_acks = await lookup(other, [execution, later_execution])
        assert [item["notice"] for item in execution_acks.raise_for_status().json()["acknowledgements"]] == [execution]
        (await acknowledge(other, later_execution)).raise_for_status()
        execution_query: dict[str, object] = {"executionFailures": True, "pageSize": 100}
        execution_page = (await page(other, execution_query)).raise_for_status().json()
        assert [item["notice"] for item in execution_page["acknowledgements"]] == [later_execution]
        execution_next = {**execution_query, "pageToken": execution_page["nextPageToken"]}
        execution_page = (await page(http, execution_next)).raise_for_status().json()
        assert [item["notice"] for item in execution_page["acknowledgements"]] == [execution]
        assert "nextPageToken" not in execution_page
        assert (await page(other, execution_next, other_id)).status_code == 400
        assert (await page(unrelated, execution_next)).status_code == 400
        assert (await page(http, {"pageToken": execution_next["pageToken"]})).status_code == 400
        other_session = await lookup(other, [older], other_id)
        assert other_session.json().get("acknowledgements", []) == []
        assert (await acknowledge(other, newer)).status_code == 200
        # Replaying the old click cannot suppress the new revision or reorder acknowledgement history.
        assert (await acknowledge(other, older)).status_code == 200
        # Start on the capped replica with no requested size and resume on the default replica.
        history = (await page(other)).raise_for_status().json()
        assert [item["notice"] for item in history["acknowledgements"]] == [newer]
        next_page = (await page(http, {"pageSize": 1, "pageToken": history["nextPageToken"]})).json()
        assert next_page["acknowledgements"] == [first_ack]
        assert not (await page(unrelated)).raise_for_status().json().get("acknowledgements")
        assert (
            not (await lookup(unrelated, [older, newer, execution])).raise_for_status().json().get("acknowledgements")
        )
        assert (await page(unrelated, {"pageToken": history["nextPageToken"]})).status_code == 400
        (await acknowledge(unrelated, older)).raise_for_status()
        assert [item["notice"] for item in (await page(unrelated)).raise_for_status().json()["acknowledgements"]] == [
            older
        ]
        assert "nextPageToken" not in next_page
        assert (await page(other, {"pageToken": history["nextPageToken"]}, other_id)).status_code == 400
        assert (await page(http, {"pageSize": 101})).status_code == 400
        both_revisions = {**older, **execution}
        for notices in ([], [newer] * 101, [{"commandId": "shared-command"}], [both_revisions]):
            assert (await lookup(other, notices)).status_code == 400


async def test_unknown_facade_paths_are_not_forwarded(http: httpx.AsyncClient, peer: Peer) -> None:
    assert (await http.get("/upstream/dispatcher/v2/dispatches")).status_code == 404
    assert (await http.get("/upstream/dispatcher/v1/dispatches")).status_code == 404
    assert (await rpc(http, "dispatcher", "UnknownMethod")).status_code == 404
    assert not peer.service.requests


async def test_session_watch_flushes_snapshot_and_updates_through_dispatcher_facade(
    http: httpx.AsyncClient, peer: Peer
) -> None:
    async with rpc_stream(http, "dispatcher", "WatchSessions", {"resumeToken": "test-resume-token"}) as response:
        assert response.status_code == 200
        assert response.headers["cache-control"] == "no-store"
        assert response.headers["x-accel-buffering"] == "no"
        frames = results(response)
        async with asyncio.timeout(5):
            initial = await anext(frames)
            caught_up = await anext(frames)
        session_id = "10000000-0000-4000-8000-000000000031"
        assert initial["session"]["sessionId"] == session_id
        assert initial["resumeToken"] == "test-snapshot-token"
        assert "caughtUp" in caught_up
        assert peer.service.inventory_requests[0].resume_token == "test-resume-token"
        # The snapshot must reach the browser while the upstream is waiting for the next write.
        peer.service.inventory_updates.put_nowait(
            session_dispatcher_pb2.Session(
                session_id=session_id,
                status=session_dispatcher_pb2.SessionStatus(
                    materialization=session_dispatcher_pb2.SessionStatus.MATERIALIZATION_FAILED
                ),
            )
        )
        async with asyncio.timeout(5):
            updated = await anext(frames)
        assert updated["session"]["status"]["materialization"] == "MATERIALIZATION_FAILED"
        assert updated["resumeToken"] == "test-update-token"
        assert (await http.post("/auth/logout")).status_code == 303
        async with asyncio.timeout(5):
            await expect_cancellation(frames)
    async with asyncio.timeout(5):
        await peer.service.inventory_cancelled.wait()


async def test_metadata_first_write_without_history(http: httpx.AsyncClient) -> None:
    session_id = "10000000-0000-4000-8000-000000000032"
    selection = {"sessionId": session_id}
    assert (await rpc(http, "history", "GetSessionSummary", {"sessionId": session_id})).status_code == 404
    assert (await rpc(http, "app", "GetSessionMetadata", selection)).status_code == 404
    response = await rpc(http, "app", "RenameSession", {**selection, "name": "Test unrecorded Session"})
    assert response.status_code == 200, response.text
    assert (await rpc(http, "app", "GetSessionMetadata", selection)).json()["metadata"][
        "name"
    ] == "Test unrecorded Session"


if __name__ == "__main__":
    pytest_bazel.main()
