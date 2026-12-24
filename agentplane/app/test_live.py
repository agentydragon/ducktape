"""Live views through a real Go HTTP server, Kubernetes watches and PostgreSQL LISTEN."""

import asyncio
from collections.abc import AsyncIterator
from datetime import UTC, datetime
from pathlib import Path
from uuid import uuid4

import grpc
import httpx
import pytest
import pytest_bazel
from google.protobuf.json_format import MessageToDict, ParseDict
from kubernetes_asyncio import client as k8s_client
from sqlalchemy import text
from sqlalchemy.engine import make_url
from sqlalchemy.ext.asyncio import AsyncEngine

from agentplane.app.testing.connect import rpc
from agentplane.app.testing.connect_stream import results, rpc_stream
from agentplane.app.testing.egress_proxy import FakeEgressAdmin, decision
from agentplane.app.testing.history import SessionHistory
from agentplane.app.testing.peer_tls import app_peer_tls
from agentplane.app.testing.replication_process import AppProcess, GatewayAccess, SandboxesAccess, app_process
from agentplane.app.testing.thread_test_support import ThreadHTTP
from agentplane.controlplane.environments.testing.sandboxcluster.sandbox_namespace import SandboxNamespace
from agentplane.controlplane.environments.v1.environment_service_pb2 import SetEnvironmentIdentityRequest
from agentplane.controlplane.session_dispatcher.dispatcher.api.session import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.controlplane.session_dispatcher.testing.dispatcher_process import (
    DispatcherProcess,
    run_dispatcher_with_environment,
)
from agentplane.egress.api.admin import egress_admin_pb2, egress_admin_pb2_grpc
from agentplane.history_service.testing.go_service import GoHistoryService
from agentplane.history_service.testing.history import History
from agentplane.net.peertls.config import EGRESS_PROXY_URI
from agentplane.policy.testing.policy_controller_process import POLICY_MANAGER_URI, PolicyControllers
from agentplane.proto import identity_pb2, session_pb2
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer

# gazelle:include_dep //agentplane/app/testing:integration_fixtures
pytest_plugins = ("agentplane.app.testing.integration_fixtures",)


@pytest.fixture
async def seeded(namespace: SandboxNamespace, policy_controllers: PolicyControllers) -> None:
    policy = await policy_controllers.serving(namespace.name)
    # PolicyService registers a Sandbox's runner only for the Identity the Sandbox names.
    runner = await policy.create_identity("test-live-runner-identity", "Test runner Identity")
    shelved = await policy.create_identity("test-live-shelved-identity", "Test shelved Identity")
    await namespace.site.run_pod(await namespace.site.create("runner-1", runner.identity.uid))
    await namespace.core_v1.create_namespaced_service_account(
        namespace.name, k8s_client.V1ServiceAccount(metadata=k8s_client.V1ObjectMeta(name="runner-1"))
    )
    parked = await namespace.site.create("shelved", shelved.identity.uid)
    await namespace.site.run_pod(parked)
    await namespace.site.suspend(parked.uid)
    async with policy.client(POLICY_MANAGER_URI) as manager:
        await manager.create_policy_set(
            "github", {"rules": [{"type": "egress", "hosts": ["api.github.com"], "methods": ["GET"]}]}
        )
        for name, subject in (("runner-1-picked", runner), ("elsewhere", shelved)):
            await manager.create_policy_binding(
                name,
                {
                    "subject": {"identity": {"name": subject.identity.name, "uid": subject.identity.uid}},
                    "policySetRefs": [{"name": "github"}],
                },
            )


@pytest.fixture
def event_logs(history: History, namespace: SandboxNamespace) -> SessionHistory:
    return SessionHistory(history, sandbox_namespaces={"runner-1": namespace.name, "shelved": namespace.name})


@pytest.fixture
def egress_admin() -> FakeEgressAdmin:
    return FakeEgressAdmin()


@pytest.fixture
async def app_config(
    namespace: SandboxNamespace, seeded: None, egress_admin: FakeEgressAdmin, tmp_path: Path
) -> AsyncIterator[dict[str, object]]:
    server = grpc.aio.server()
    egress_admin_pb2_grpc.add_EgressAdminServicer_to_server(egress_admin, server)
    tls = app_peer_tls(tmp_path / "egress", EGRESS_PROXY_URI)
    port = server.add_secure_port("127.0.0.1:0", tls.server_credentials)
    await server.start()
    try:
        yield {
            "sandbox_namespace": namespace.name,
            "egress_admin_url": f"http://127.0.0.1:{port}",
            "egress_admin_tls": MessageToDict(tls.client, preserving_proto_field_name=True),
        }
    finally:
        await server.stop(grace=0)


@pytest.fixture
async def gateway_service(
    namespace: SandboxNamespace, api_server: KubernetesApiServer, policy_controllers: PolicyControllers
) -> AsyncIterator[DispatcherProcess]:
    async with run_dispatcher_with_environment(
        api_server.kubeconfig, policy_controller=await policy_controllers.serving(namespace.name)
    ) as service:
        yield service


async def _wait_updates_connected(stream: AsyncIterator[dict[str, object]], *, connected: bool) -> dict[str, object]:
    async for result in stream:
        if result.get("updatesConnected", False) is connected:
            return result
    raise AssertionError(f"watch ended before updatesConnected became {connected}")


async def test_the_streams_need_a_caller(app: AppProcess) -> None:
    async with httpx.AsyncClient(base_url=app.url) as unauthenticated:
        assert (await rpc(unauthenticated, "app", "ListThreadMetadata")).status_code == 401
        for service, method in (
            ("environments", "WatchEnvironments"),
            ("egress", "WatchDecisions"),
            ("policy", "WatchPolicyBindings"),
            ("policy", "WatchPolicySets"),
            ("app", "WatchThreadMetadata"),
            ("history", "WatchSessionSummaries"),
        ):
            async with rpc_stream(unauthenticated, service, method) as response:
                assert response.status_code == 401


async def test_history_summary_watch_does_not_create_app_thread_metadata(
    http: httpx.AsyncClient, event_logs: SessionHistory
) -> None:
    thread_id = uuid4()
    request = {"selected": {"sessionIds": [str(thread_id)], "fieldMask": "committedCursor"}}
    async with asyncio.timeout(10), rpc_stream(http, "history", "WatchSessionSummaries", request) as response:
        stream = results(response)
        assert await anext(stream) == {"snapshot": {}}
        await event_logs.seed("runner-1", str(thread_id))
        assert (await anext(stream))["summary"]["sessionId"] == str(thread_id)

        summary = await rpc(http, "history", "GetSessionSummary", {"sessionId": str(thread_id)})
        assert summary.status_code == 200, summary.text
        metadata = await rpc(http, "app", "GetThreadMetadata", {"threadId": str(thread_id)})
        assert metadata.status_code == 404
        page = (await rpc(http, "app", "ListThreadMetadata")).json()
        assert page.get("threads", []) == []

        await ThreadHTTP(http).rename(thread_id, "Explicit App metadata")
        page = (await rpc(http, "app", "ListThreadMetadata")).json()
        assert [thread["threadId"] for thread in page["threads"]] == [str(thread_id)]


async def test_thread_metadata_list_does_not_depend_on_history(
    db_url: str,
    history_service: GoHistoryService,
    namespace: SandboxNamespace,
    api_server: KubernetesApiServer,
    app_config: dict[str, object],
    refused_address: str,
    gateway_access: GatewayAccess,
) -> None:
    async with (
        app_process(
            db_url,
            history_service,
            sandboxes=SandboxesAccess(api_server.kubeconfig, namespace.name),
            gateway=gateway_access,
            config=app_config | {"history_service_target": refused_address, "history_service_request_timeout": "0.5s"},
        ) as app,
        httpx.AsyncClient(base_url=app.url, cookies=app.cookies, headers={"Origin": app.url}) as http,
        asyncio.timeout(10),
    ):
        thread_id = uuid4()
        await ThreadHTTP(http).rename(thread_id, "Metadata without History")
        response = await rpc(http, "app", "ListThreadMetadata")
        assert response.status_code == 200, response.text
        assert [thread["threadId"] for thread in response.json()["threads"]] == [str(thread_id)]


async def test_thread_metadata_watch_follows_replica_commits(
    http: httpx.AsyncClient,
    namespace: SandboxNamespace,
    event_logs: SessionHistory,
    db_url: str,
    history_service: GoHistoryService,
    api_server: KubernetesApiServer,
    app_config: dict[str, object],
    gateway_access: GatewayAccess,
    session_dispatcher: SessionDispatcherClient,
    policy_controllers: PolicyControllers,
) -> None:
    async with (
        app_process(
            db_url,
            history_service,
            sandboxes=SandboxesAccess(api_server.kubeconfig, namespace.name),
            gateway=gateway_access,
            config=app_config,
        ) as replica,
        httpx.AsyncClient(base_url=replica.url, cookies=replica.cookies, headers={"Origin": replica.url}) as other,
    ):
        store = ThreadHTTP(other)
        async with asyncio.timeout(15), rpc_stream(http, "app", "WatchThreadMetadata") as response:
            stream = results(response)
            initial = await anext(stream)
            assert initial["changed"] == {}
            assert initial["updatesConnected"] is True
            thread_id = await event_logs.seed("shelved", "test-global-thread")
            controller = await policy_controllers.serving(namespace.name)
            identity = await controller.create_identity("test-archive-identity", "Test archive execution Identity")
            sandbox = await namespace.site.find("shelved")
            assert sandbox is not None
            await namespace.site.service.SetEnvironmentIdentity(
                SetEnvironmentIdentityRequest(environment_uid=sandbox.uid, acting_identity_uid=identity.identity.uid),
                timeout=10,
            )
            await session_dispatcher.unary(
                session_dispatcher.stub.CreateSession,
                session_dispatcher_pb2.CreateSessionRequest(
                    session_id=str(thread_id),
                    identity=identity_pb2.Identity(name=identity.identity.name, uid=identity.identity.uid),
                    spec=session_pb2.SessionSpec(
                        placement=session_pb2.SessionPlacement(
                            environment_hosted=session_pb2.EnvironmentHostedPlacement(
                                environment=session_pb2.ExactEnvironment(name="shelved", uid=sandbox.uid),
                                harness=session_pb2.HARNESS_CODEX,
                            )
                        ),
                        cwd="/test-workspace",
                        model="test-model",
                    ),
                ),
            )
            # Archiving requires the Dispatcher's confirmed suspension, even with no Runtime Pod.
            activity_watch = session_dispatcher.stub.WatchSessions(session_dispatcher_pb2.WatchSessionsRequest())
            try:
                async for frame in activity_watch:
                    if frame.session.session_id == str(thread_id) and frame.session.status.activity.HasField(
                        "environment_down"
                    ):
                        assert (
                            frame.session.status.activity.environment_down.cause
                            == session_dispatcher_pb2.SessionActivity.EnvironmentDown.CAUSE_SUSPENDED
                        )
                        break
                else:
                    raise AssertionError("Dispatcher activity watch ended before confirming suspension")
            finally:
                activity_watch.cancel()
            page = (await rpc(http, "app", "ListThreadMetadata")).json()
            assert page.get("threads", []) == []
            await store.rename(thread_id, "Added in another app replica")
            assert (await anext(stream))["changed"] == {}
            page = (await rpc(http, "app", "ListThreadMetadata")).json()
            assert page["threads"][0]["threadId"] == str(thread_id)
            await store.rename(thread_id, "Renamed in another app replica")
            assert (await anext(stream))["changed"] == {}
            page = (await rpc(http, "app", "ListThreadMetadata")).json()
            assert page["threads"][0]["name"] == "Renamed in another app replica"
            await store.archive(thread_id)
            session = (await rpc(http, "dispatcher", "GetSession", {"sessionId": str(thread_id)})).json()["session"]
            assert session["status"]["archived"] is True
            assert session["status"]["admission"] == "ADMISSION_CLOSED"
            reopened = await rpc(http, "dispatcher", "ReopenSession", {"sessionId": str(thread_id)})
            assert reopened.status_code == 400, reopened.text
            unarchived = await rpc(http, "dispatcher", "UnarchiveSession", {"sessionId": str(thread_id)})
            assert unarchived.status_code == 200, unarchived.text
            session = unarchived.json()["session"]
            assert not session["status"].get("archived", False)
            assert session["status"]["admission"] == "ADMISSION_CLOSED"


async def test_thread_metadata_list_returns_newest_page(http: httpx.AsyncClient, store: ThreadHTTP) -> None:
    oldest, middle, newest = uuid4(), uuid4(), uuid4()
    for thread_id, name in zip(
        (oldest, middle, newest), ("Oldest metadata", "Middle metadata", "Newest metadata"), strict=True
    ):
        await store.rename(thread_id, name)
    page = (await rpc(http, "app", "ListThreadMetadata", {"limit": 1})).json()
    assert ([thread["threadId"] for thread in page["threads"]], bool(page["nextPageToken"])) == ([str(newest)], True)
    page = (await rpc(http, "app", "ListThreadMetadata", {"limit": 1, "page_token": page["nextPageToken"]})).json()
    assert ([thread["threadId"] for thread in page["threads"]], bool(page["nextPageToken"])) == ([str(middle)], True)
    page = (await rpc(http, "app", "ListThreadMetadata", {"limit": 1, "page_token": page["nextPageToken"]})).json()
    assert ([thread["threadId"] for thread in page["threads"]], page.get("nextPageToken", "")) == ([str(oldest)], "")


async def test_thread_metadata_watch_reports_listener_loss_and_reconnect(
    engine: AsyncEngine,
    database_reconnect_gate: tuple[str, asyncio.Event],
    history_service: GoHistoryService,
    namespace: SandboxNamespace,
    app_config: dict[str, object],
    gateway_access: GatewayAccess,
) -> None:
    database_url, reconnect = database_reconnect_gate
    async with (
        app_process(
            database_url,
            history_service,
            sandboxes=SandboxesAccess(namespace.kubeconfig, namespace.name),
            gateway=gateway_access,
            config=app_config,
        ) as app,
        httpx.AsyncClient(base_url=app.url, cookies=app.cookies, headers={"Origin": app.url}) as http,
        asyncio.timeout(10),
        rpc_stream(http, "app", "WatchThreadMetadata") as response,
    ):
        stream = results(response)
        assert (await anext(stream))["updatesConnected"] is True
        # Keep the established pool connections alive, but hold the listener's replacement
        # connection until the browser has observed the outage.
        reconnect.clear()
        async with engine.begin() as connection:
            terminated = await connection.execute(
                text(
                    "SELECT pg_terminate_backend(pid) FROM pg_stat_activity "
                    "WHERE datname = current_database() AND state = 'idle' AND query ILIKE '%LISTEN%'"
                )
            )
            assert terminated.scalars().all() == [True]
        # A healthy metadata invalidation may already be buffered before the listener loss.
        # The watch reports current state on each wakeup, not only connection transitions.
        await _wait_updates_connected(stream, connected=False)
        thread_id = uuid4()
        await ThreadHTTP(http).rename(thread_id, "Metadata during listener gap")
        reconnect.set()
        await _wait_updates_connected(stream, connected=True)
        page = (await rpc(http, "app", "ListThreadMetadata")).json()
        assert [thread["threadId"] for thread in page["threads"]] == [str(thread_id)]


@pytest.fixture
async def database_reconnect_gate(db_url: str) -> AsyncIterator[tuple[str, asyncio.Event]]:
    """Hold new TCP connections without interrupting the app's existing PostgreSQL pool."""
    target = make_url(db_url)
    database_host, database_port = target.host, target.port
    assert database_host is not None
    assert database_port is not None
    reconnect = asyncio.Event()
    reconnect.set()
    writers: set[asyncio.StreamWriter] = set()

    async def pipe(reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> None:
        while chunk := await reader.read(65536):
            writer.write(chunk)
            await writer.drain()

    async def relay(reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> None:
        writers.add(writer)
        try:
            await reconnect.wait()
            upstream_reader, upstream_writer = await asyncio.open_connection(database_host, database_port)
            writers.add(upstream_writer)
            try:
                outgoing = asyncio.create_task(pipe(reader, upstream_writer))
                incoming = asyncio.create_task(pipe(upstream_reader, writer))
                try:
                    await asyncio.wait((outgoing, incoming), return_when=asyncio.FIRST_COMPLETED)
                finally:
                    outgoing.cancel()
                    incoming.cancel()
                    await asyncio.gather(outgoing, incoming, return_exceptions=True)
            finally:
                upstream_writer.close()
                writers.discard(upstream_writer)
        finally:
            writer.close()
            writers.discard(writer)

    async with asyncio.TaskGroup() as tasks:
        server = await asyncio.start_server(
            lambda reader, writer: tasks.create_task(relay(reader, writer)), "127.0.0.1", 0
        )
        async with server:
            try:
                yield (
                    target.set(host="127.0.0.1", port=server.sockets[0].getsockname()[1]).render_as_string(
                        hide_password=False
                    ),
                    reconnect,
                )
            finally:
                reconnect.set()
                for writer in tuple(writers):
                    writer.close()


async def test_generated_egress_watch_streams_decisions_with_the_app_svid(
    http: httpx.AsyncClient, namespace: SandboxNamespace, egress_admin: FakeEgressAdmin
) -> None:
    subject = (namespace.name, "runner-1")
    egress_admin.decisions[subject] = [decision("2026-09-02T10:00:01Z", "GET", "api.github.com", "allow")]
    params = {"filter": {"subject": {"namespace": subject[0], "name": subject[1]}}}
    async with asyncio.timeout(10), rpc_stream(http, "egress", "WatchDecisions", params) as response:
        stream = results(response)
        first = ParseDict(await anext(stream), egress_admin_pb2.WatchDecisionsResponse())
        assert first.WhichOneof("frame") == "snapshot"
        (admitted,) = first.snapshot.decisions
        assert (admitted.method, admitted.host) == ("GET", "api.github.com")
        assert admitted.at.ToDatetime(tzinfo=UTC) == datetime(2026, 9, 2, 10, 0, 1, tzinfo=UTC)
        assert admitted.outcome == egress_admin_pb2.Decision.OUTCOME_ALLOW
        assert admitted.HasField("rule")
        assert admitted.rule == 0
        assert not admitted.HasField("reason")
        egress_admin.decisions[subject].append(decision("2026-09-02T10:00:02Z", "POST", "pypi.org", "deny"))
        egress_admin.notify()
        second = ParseDict(await anext(stream), egress_admin_pb2.WatchDecisionsResponse())
        assert second.WhichOneof("frame") == "delta"
        (refused,) = second.delta.added
        assert refused.host == "pypi.org"
        assert refused.outcome == egress_admin_pb2.Decision.OUTCOME_DENY
    assert egress_admin.tokens == [None]


if __name__ == "__main__":
    pytest_bazel.main()
