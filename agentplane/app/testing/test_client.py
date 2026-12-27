"""App client contracts and event-driven Sandbox inventory subscriptions."""

from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import asynccontextmanager
from types import SimpleNamespace
from unittest.mock import create_autospec
from urllib.parse import parse_qs, urlsplit
from uuid import uuid4

import grpc
import httpx
import pytest
import pytest_bazel
import tenacity
from google.protobuf import empty_pb2
from google.protobuf.json_format import MessageToDict, ParseDict
from google.protobuf.message import DecodeError, Message
from opentelemetry import trace
from opentelemetry.trace import NonRecordingSpan, SpanContext, TraceFlags, TraceState

from agentplane.app.api import app_service_pb2
from agentplane.app.testing import history_reads as history_reads_module
from agentplane.app.testing.client import Client
from agentplane.app.testing.connect import procedure
from agentplane.app.testing.connect_stream import ConnectStreamError, encode_frame, frame
from agentplane.app.testing.history_reads import SessionEventReader
from agentplane.app.testing.models import thread_view_from_proto_json
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.grpc.calls import ServiceError
from agentplane.history_service.api import history_service_pb2
from agentplane.history_service.testing.session_events import covered_cursor
from agentplane.proto import event_log_pb2, identity_pb2, session_pb2

# A server answers one connection per call: `(after_cursor, writer)`. Raw sockets let the tests
# observe the exact Connect request and response.
Connection = Callable[[int, asyncio.StreamWriter], Awaitable[None]]


def _connect_stream(*messages: dict[str, object], error: dict[str, object] | None = None) -> bytes:
    end = {"metadata": {}} if error is None else {"error": error}
    return b"".join(
        frame(ParseDict(message, environment_service_pb2.WatchEnvironmentsResponse()).SerializeToString())
        for message in messages
    ) + encode_frame(end, flags=2)


@pytest.mark.parametrize(
    ("spec", "historical_harness", "want"),
    [
        (
            {
                "placement": {
                    "environmentHosted": {"environment": {"name": "sandbox", "uid": "uid"}, "harness": "HARNESS_CODEX"}
                }
            },
            None,
            session_pb2.HARNESS_CODEX,
        ),
        (
            {"placement": {"centralSamplerV1": {"executorEnvironment": {"name": "sandbox", "uid": "uid"}}}},
            None,
            session_pb2.HARNESS_CENTRAL_SAMPLER,
        ),
        ({}, "HARNESS_CLAUDE", session_pb2.HARNESS_CLAUDE),
        ({}, None, None),
    ],
)
def test_thread_view_preserves_typed_or_historical_harness(
    spec: dict[str, object], historical_harness: str | None, want: session_pb2.Harness | None
) -> None:
    attachment: dict[str, object] = {"spec": spec}
    if historical_harness is not None:
        attachment["historicalHarness"] = historical_harness
    view = thread_view_from_proto_json(
        {"threadId": str(uuid4()), "createdAt": "2026-11-04T00:00:00Z"},
        {"attached": attachment, "sandbox": {"name": "sandbox", "uid": "uid"}},
    )
    assert view.harness == want


@pytest.mark.parametrize("has_metadata", [False, True])
async def test_thread_projection_uses_dispatcher_membership_with_optional_metadata(has_metadata: bool) -> None:
    session_id = uuid4()

    def respond(request: httpx.Request) -> httpx.Response:
        match request.url.path:
            case path if path == procedure("dispatcher", "GetSession"):
                return httpx.Response(
                    200,
                    content=ParseDict(
                        {
                            "session": {
                                "sessionId": str(session_id),
                                "createdAt": "2026-11-01T00:00:00Z",
                                "status": {"archived": True, "admission": "ADMISSION_CLOSED"},
                            }
                        },
                        session_dispatcher_pb2.GetSessionResponse(),
                    ).SerializeToString(),
                    headers={"Content-Type": "application/proto"},
                )
            case path if path == procedure("history", "GetSessionSummary"):
                return httpx.Response(
                    200,
                    content=ParseDict(
                        {"summary": {"sessionId": str(session_id), "foldedThrough": "7"}},
                        history_service_pb2.GetSessionSummaryResponse(),
                    ).SerializeToString(),
                    headers={"Content-Type": "application/proto"},
                )
            case path if path == procedure("app", "GetThreadMetadata"):
                return httpx.Response(
                    200 if has_metadata else 404,
                    content=ParseDict(
                        {
                            "metadata": {
                                "threadId": str(session_id),
                                "createdAt": "2026-11-02T00:00:00Z",
                                "name": "Test title",
                            }
                        }
                        if has_metadata
                        else {},
                        app_service_pb2.GetThreadMetadataResponse(),
                    ).SerializeToString(),
                    headers={"Content-Type": "application/proto"},
                )
            case _:
                raise AssertionError(f"unexpected request {request.url}")

    async with httpx.AsyncClient(base_url="https://app.test", transport=httpx.MockTransport(respond)) as http:
        view = await Client(http).wait_for_thread_projection(session_id, timeout_s=1)
    assert view.id == session_id
    assert view.created_at.isoformat() == "2026-11-01T00:00:00+00:00"
    assert view.last_cursor == 7
    assert view.name == ("Test title" if has_metadata else None)
    assert view.archived


async def test_thread_projection_propagates_metadata_authorization_failure() -> None:
    session_id = uuid4()

    def respond(request: httpx.Request) -> httpx.Response:
        if request.url.path == procedure("dispatcher", "GetSession"):
            return httpx.Response(
                200,
                content=ParseDict(
                    {"session": {"sessionId": str(session_id)}}, session_dispatcher_pb2.GetSessionResponse()
                ).SerializeToString(),
                headers={"Content-Type": "application/proto"},
            )
        if request.url.path == procedure("history", "GetSessionSummary"):
            return httpx.Response(200, content=b"", headers={"Content-Type": "application/proto"})
        return httpx.Response(403, json={"message": "denied"})

    async with httpx.AsyncClient(base_url="https://app.test", transport=httpx.MockTransport(respond)) as http:
        with pytest.raises(httpx.HTTPStatusError) as caught:
            await Client(http).thread(session_id)
    assert caught.value.response.status_code == 403


async def test_artifact_inventory_pages_dispatcher_sessions_without_app_metadata() -> None:
    first, second, pending, other = (str(uuid4()) for _ in range(4))

    def session(session_id: str, uid: str, *, central: bool = False) -> dict[str, object]:
        placement = (
            {"centralSamplerV1": {"executorEnvironment": {"name": "test-box", "uid": uid}}}
            if central
            else {"environmentHosted": {"environment": {"name": "test-box", "uid": uid}}}
        )
        return {"sessionId": session_id, "createdAt": "2026-11-01T00:00:00Z", "placement": placement}

    def respond(request: httpx.Request) -> httpx.Response:
        if request.url.path == procedure("dispatcher", "ListSessions"):
            body = MessageToDict(session_dispatcher_pb2.ListSessionsRequest.FromString(request.content))
            assert body["limit"] == 100
            if body.get("pageToken") == "next":
                return httpx.Response(
                    200,
                    content=ParseDict(
                        {"sessions": [session(second, "test-uid", central=True)]},
                        session_dispatcher_pb2.ListSessionsResponse(),
                    ).SerializeToString(),
                    headers={"Content-Type": "application/proto"},
                )
            return httpx.Response(
                200,
                content=ParseDict(
                    {
                        "sessions": [
                            session(first, "test-uid"),
                            session(pending, "test-uid"),
                            session(other, "other-uid"),
                        ],
                        "nextPageToken": "next",
                    },
                    session_dispatcher_pb2.ListSessionsResponse(),
                ).SerializeToString(),
                headers={"Content-Type": "application/proto"},
            )
        if request.url.path == procedure("history", "GetSessionSummary"):
            session_id = history_service_pb2.GetSessionSummaryRequest.FromString(request.content).session_id
            return httpx.Response(
                404 if session_id == pending else 200, content=b"", headers={"Content-Type": "application/proto"}
            )
        if request.url.path == procedure("app", "GetThreadMetadata"):
            return httpx.Response(404, json={})
        raise AssertionError(f"unexpected request {request.url}")

    async with httpx.AsyncClient(base_url="https://app.test", transport=httpx.MockTransport(respond)) as http:
        views = [view async for view in Client(http).threads(sandbox_uid="test-uid")]
    assert [str(view.id) for view in views] == [first, second]


async def test_native_dispatcher_transport_avoids_operator_only_http_facade() -> None:
    session_id = uuid4()
    session = session_dispatcher_pb2.Session(
        session_id=str(session_id),
        placement=session_pb2.SessionPlacement(
            environment_hosted=session_pb2.EnvironmentHostedPlacement(
                environment=session_pb2.ExactEnvironment(name="test-box", uid="test-uid")
            )
        ),
    )
    session.created_at.FromJsonString("2026-11-01T00:00:00Z")
    dispatcher = create_autospec(SessionDispatcherClient, instance=True)
    dispatcher.stub = SimpleNamespace(ListSessions=object())
    dispatcher.get_session.return_value = session
    dispatcher.unary.return_value = session_dispatcher_pb2.ListSessionsResponse(sessions=[session])

    def respond(request: httpx.Request) -> httpx.Response:
        if request.url.path == procedure("history", "GetSessionSummary"):
            return httpx.Response(200, content=b"", headers={"Content-Type": "application/proto"})
        if request.url.path == procedure("app", "GetThreadMetadata"):
            return httpx.Response(404, json={})
        raise AssertionError(f"native client must not use the operator HTTP facade: {request.url}")

    async with httpx.AsyncClient(base_url="https://app.test", transport=httpx.MockTransport(respond)) as http:
        client = Client(http, dispatcher=dispatcher)
        assert (await client.thread(session_id)).id == session_id
        assert [view.id async for view in client.threads(sandbox_uid="test-uid")] == [session_id]
    dispatcher.get_session.assert_awaited_once_with(str(session_id))
    dispatcher.unary.assert_awaited_once_with(
        dispatcher.stub.ListSessions, session_dispatcher_pb2.ListSessionsRequest(limit=100)
    )


async def _respond(
    writer: asyncio.StreamWriter, status: str, body: bytes = b"", content_type: str = "application/json"
) -> None:
    writer.write(f"HTTP/1.1 {status}\r\nContent-Type: {content_type}\r\nConnection: close\r\n\r\n".encode() + body)
    await writer.drain()


@asynccontextmanager
async def _app(
    *connections: Connection, port: int = 0, requests: list[tuple[str, bytes]] | None = None
) -> AsyncIterator[tuple[Client, asyncio.Server]]:
    remaining = list(connections)

    async def serve(reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> None:
        request = (await reader.readuntil(b"\r\n\r\n")).decode()
        request_target = request.splitlines()[0].split()[1]
        if requests is not None:
            length = next(
                (
                    int(line.split(":", 1)[1])
                    for line in request.splitlines()
                    if line.lower().startswith("content-length:")
                ),
                0,
            )
            body = await reader.readexactly(length)
            requests.append((request, body))
        after = int(parse_qs(urlsplit(request_target).query).get("after_cursor", ["0"])[0])
        try:
            await remaining.pop(0)(after, writer)
        finally:
            writer.close()

    server = await asyncio.start_server(serve, "127.0.0.1", port)
    bound = server.sockets[0].getsockname()[1]
    async with server, Client.connect(base_url=f"http://127.0.0.1:{bound}", token="test-token") as client:
        yield client, server


async def test_client_propagates_active_trace_context() -> None:
    observed: list[tuple[str, bytes]] = []

    async def accepted(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(
            writer,
            "200 OK",
            ParseDict({"presets": []}, app_service_pb2.ListSandboxPresetsResponse()).SerializeToString(),
            "application/proto",
        )

    span_context = SpanContext(
        trace_id=0x1234567890ABCDEF1234567890ABCDEF,
        span_id=0x1234567890ABCDEF,
        is_remote=False,
        trace_flags=TraceFlags(TraceFlags.SAMPLED),
        trace_state=TraceState(),
    )
    with trace.use_span(NonRecordingSpan(span_context)):
        async with _app(accepted, requests=observed) as (client, _):
            await client.presets()
    assert "traceparent: 00-1234567890abcdef1234567890abcdef-1234567890abcdef-01\r\n" in observed[0][0].lower()


async def test_client_uses_the_callers_authentication_and_lifetime() -> None:
    observed: list[httpx.Request] = []

    def respond(request: httpx.Request) -> httpx.Response:
        observed.append(request)
        return httpx.Response(200, content=b"", headers={"Content-Type": "application/proto"})

    async with httpx.AsyncClient(
        base_url="https://app.test", cookies={"operator": "cookie-token"}, transport=httpx.MockTransport(respond)
    ) as http:
        client = Client(http)
        await client.presets()
        assert observed[0].headers.get("cookie") == "operator=cookie-token"
        assert "authorization" not in observed[0].headers
        assert not http.is_closed


@pytest.mark.parametrize(("overrides", "setup_script"), [(None, None), ({"model": "", "instructions": None}, "")])
async def test_create_session_preserves_override_presence(
    overrides: dict[str, object] | None, setup_script: str | None
) -> None:
    observed: list[tuple[str, bytes]] = []
    session_id, sandbox_uid = uuid4(), str(uuid4())

    async def opened(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(
            writer,
            "200 OK",
            ParseDict(
                {
                    "session": {
                        "sessionId": str(session_id),
                        "status": {"materialization": "MATERIALIZATION_WAITING"},
                        "placement": {"environmentHosted": {"environment": {"name": "demo", "uid": sandbox_uid}}},
                    }
                },
                app_service_pb2.CreateSessionResponse(),
            ).SerializeToString(),
            "application/proto",
        )

    async with _app(opened, requests=observed) as (client, _):
        await client.create_session(
            session_id,
            sandbox_uid=sandbox_uid,
            identity_uid="demo-identity-uid",
            overrides=overrides,
            setup_script=setup_script,
        )

    assert observed[0][0].startswith(f"POST {procedure('app', 'CreateSession')} ")
    assert "content-type: application/proto\r\n" in observed[0][0].lower()
    body = MessageToDict(app_service_pb2.CreateSessionRequest.FromString(observed[0][1]))
    assert body == {
        "sessionId": str(session_id),
        "environmentUid": sandbox_uid,
        "identityUid": "demo-identity-uid",
        "spec": overrides or {},
        **({"setupScript": setup_script} if setup_script is not None else {}),
    }


async def test_app_config_client_decodes_generated_protobuf() -> None:
    async def models(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(
            writer,
            "200 OK",
            ParseDict(
                {
                    "grouping": {"groups": [{"id": "local", "displayName": "Local", "models": ["model-a"]}]},
                    "models": [{"model": "model-a", "displayName": "Model A", "reasoningEfforts": ["low"]}],
                    "harnesses": [{"harness": "HARNESS_CODEX", "models": ["model-a"]}],
                },
                app_service_pb2.ListModelsResponse(),
            ).SerializeToString(),
            "application/proto",
        )

    async def presets(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(
            writer,
            "200 OK",
            ParseDict(
                {
                    "presets": [
                        {
                            "name": "work",
                            "title": "Work",
                            "template": "linux",
                            "policySets": [],
                            "inboxTags": [],
                            "threadPreset": "default",
                        }
                    ],
                    "threadPresets": {
                        "default": {
                            "title": "Default",
                            "harness": "HARNESS_CODEX",
                            "model": "model-a",
                            "cwd": "/workspace",
                            "reasoningEffort": None,
                            "instructions": "",
                            "setupScript": "",
                        }
                    },
                },
                app_service_pb2.ListSandboxPresetsResponse(),
            ).SerializeToString(),
            "application/proto",
        )

    async with _app(models, presets) as (client, _):
        catalog = await client.models()
        presets_response = await client.presets()

    (group,) = catalog.route_groups
    assert (group.id, group.display_name, group.models) == ("local", "Local", ["model-a"])
    assert catalog.models[0].display_name == "Model A"
    assert catalog.harnesses == {session_pb2.HARNESS_CODEX: ["model-a"]}
    (preset,) = presets_response.presets
    thread = presets_response.thread_presets[preset.thread_preset]
    assert thread.harness == session_pb2.HARNESS_CODEX
    assert not thread.HasField("reasoning_effort")


async def test_runtime_diagnostics_decodes_protobuf_and_preserves_optional_and_64_bit_fields() -> None:
    async def status(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(
            writer,
            "200 OK",
            ParseDict(
                {
                    "diagnostics": {
                        "environmentUid": "sandbox-uid",
                        "incarnationUid": "fixture-incarnation",
                        "observedAt": "2026-01-01T00:00:00Z",
                        "status": {
                            "processes": [
                                {
                                    "process_id": "process-1",
                                    "pid": "9223372036854775807",
                                    "harness": "HARNESS_CODEX",
                                    "state": 99,
                                    "assigned_session_ids": ["session-1"],
                                }
                            ],
                            "environment_runtime_boot_id": "boot-1",
                            "lifecycle": {
                                "desired_mode": "ENVIRONMENT_RUNTIME_LIFECYCLE_MODE_RUNNING",
                                "desired_generation": "18446744073709551615",
                                "progress_generation": "9223372036854775808",
                                "progress_available": True,
                                "progress_current": True,
                                "stage": "ENVIRONMENT_RUNTIME_LIFECYCLE_STAGE_RUNNING",
                            },
                        },
                    }
                },
                environment_service_pb2.GetRuntimeDiagnosticsResponse(),
            ).SerializeToString(),
            "application/proto",
        )

    observed: list[tuple[str, bytes]] = []
    async with _app(status, requests=observed) as (client, _):
        result = await client.runtime_diagnostics(
            identity_pb2.EnvironmentTarget(name="test-sandbox", uid="sandbox-uid")
        )

    assert f"POST {procedure('environments', 'GetRuntimeDiagnostics')} HTTP/1.1" in observed[0][0]
    (process,) = result.processes
    assert process.pid == 9223372036854775807
    assert process.harness == session_pb2.HARNESS_CODEX
    assert process.state == 99
    assert list(process.assigned_session_ids) == ["session-1"]
    assert "authorization: bearer test-token\r\n" in observed[0][0].lower()
    assert result.lifecycle.desired_generation == 18446744073709551615
    assert result.lifecycle.progress_generation == 9223372036854775808


async def test_runtime_diagnostics_rejects_malformed_protobuf() -> None:
    async def status(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(writer, "200 OK", b"\x80", "application/proto")

    async with _app(status) as (client, _):
        with pytest.raises(DecodeError):
            await client.runtime_diagnostics(identity_pb2.EnvironmentTarget(name="test-sandbox", uid="sandbox-uid"))


@pytest.mark.parametrize(
    "invalid",
    [
        {"environmentUid": "replacement-uid"},
        {"environmentUid": None},
        {"incarnationUid": ""},
        {"observedAt": None},
        {"status": {}},
    ],
    ids=["uid", "missing-uid", "missing-incarnation", "missing-observation", "missing-boot"],
)
async def test_runtime_diagnostics_refuses_mismatched_or_incomplete_evidence(invalid: dict[str, object]) -> None:
    async def status(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(
            writer,
            "200 OK",
            ParseDict(
                {
                    "diagnostics": {
                        "environmentUid": "sandbox-uid",
                        "incarnationUid": "fixture-incarnation",
                        "observedAt": "2026-01-01T00:00:00Z",
                        "status": {"environmentRuntimeBootId": "boot-1"},
                        **invalid,
                    }
                },
                environment_service_pb2.GetRuntimeDiagnosticsResponse(),
            ).SerializeToString(),
            "application/proto",
        )

    async with _app(status) as (client, _):
        with pytest.raises(RuntimeError, match="Runtime evidence"):
            await client.runtime_diagnostics(identity_pb2.EnvironmentTarget(name="test-sandbox", uid="sandbox-uid"))


def _entry(cursor: int) -> event_log_pb2.EventEntry:
    return event_log_pb2.EventEntry(cursor=cursor)


def _unavailable_error(status: int = 503) -> httpx.HTTPStatusError:
    request = httpx.Request("GET", "https://app.test.invalid/history")
    response = httpx.Response(status, request=request)
    return httpx.HTTPStatusError(f"History returned {status}", request=request, response=response)


def test_covered_cursor_does_not_skip_the_tail_of_a_full_page() -> None:
    page = history_service_pb2.ReadSessionEventsResponse(last_cursor=100)
    page.entries.add(cursor=1)
    page.entries.add(cursor=5)
    page.settlements.add().ranges.add(first=2, last=4)

    assert covered_cursor(0, 2, page) == 5


def test_covered_cursor_accepts_a_large_removed_range_without_enumerating_it() -> None:
    page = history_service_pb2.ReadSessionEventsResponse(last_cursor=2**63)
    page.removed.add(first=1, last=2**63)

    assert covered_cursor(0, 1, page) == 2**63


def test_covered_cursor_rejects_an_unreported_gap() -> None:
    page = history_service_pb2.ReadSessionEventsResponse(last_cursor=4)
    page.entries.add(cursor=1)
    page.entries.add(cursor=4)

    with pytest.raises(ValueError, match="cursor 2"):
        covered_cursor(0, 2, page)


async def test_client_reads_generated_history_pages_with_the_exact_facade_route() -> None:
    observed: list[tuple[str, bytes]] = []
    thread_id = uuid4()

    async def history(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(
            writer,
            "200 OK",
            ParseDict(
                {"lastCursor": "18446744073709551615", "entries": [{"cursor": "9223372036854775808"}]},
                history_service_pb2.ReadSessionEventsResponse(),
            ).SerializeToString(),
            "application/proto",
        )

    async with _app(history, requests=observed) as (client, _):
        page = await client.read_session_events(thread_id, after_cursor=9223372036854775807, limit=1)

    assert page.last_cursor == 18446744073709551615
    assert page.entries[0].cursor == 9223372036854775808
    request = observed[0][0].split("\r\n", 1)[0]
    assert request == f"POST {procedure('history', 'ReadSessionEvents')} HTTP/1.1"
    assert MessageToDict(history_service_pb2.ReadSessionEventsRequest.FromString(observed[0][1])) == {
        "sessionId": str(thread_id),
        "afterCursor": "9223372036854775807",
        "limit": 1,
    }
    assert "authorization: bearer test-token\r\n" in observed[0][0].lower()


async def test_client_reads_raw_summary_cursors_without_collapsing_folded_and_committed() -> None:
    thread_id = uuid4()

    async def summary(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(
            writer,
            "200 OK",
            ParseDict(
                {"summary": {"committedCursor": "22", "foldedThrough": "19"}},
                history_service_pb2.GetSessionSummaryResponse(),
            ).SerializeToString(),
            "application/proto",
        )

    async with _app(summary) as (client, _):
        result = await client.session_summary(thread_id)

    assert result.committed_cursor == 22
    assert result.folded_through == 19


async def test_history_reader_applies_settlement_and_removal_corrections() -> None:
    client = create_autospec(Client, instance=True)
    first = history_service_pb2.ReadSessionEventsResponse(last_cursor=2)
    first.entries.extend([_entry(1), _entry(2)])
    second = history_service_pb2.ReadSessionEventsResponse(last_cursor=3)
    second.entries.append(_entry(3))
    second.settlements.add(item_id="item", completion_cursor=3).ranges.add(first=1, last=1)
    second.removed.add(first=2, last=2)
    client.read_session_events.side_effect = [first, second]
    reader = SessionEventReader(client, uuid4(), limit=2)

    assert [entry.cursor for entry in await reader.read_page()] == [1, 2]
    assert [entry.cursor for entry in await reader.read_page()] == [3]
    assert [entry.cursor for entry in reader.entries] == [3]


async def test_history_reader_rejects_page_without_mutating_reader_state() -> None:
    client = create_autospec(Client, instance=True)
    first = history_service_pb2.ReadSessionEventsResponse(last_cursor=4)
    first.entries.extend([_entry(1), _entry(2)])
    invalid = history_service_pb2.ReadSessionEventsResponse(last_cursor=4)
    invalid.entries.append(_entry(4))
    invalid.removed.add(first=1, last=1)
    client.read_session_events.side_effect = [first, invalid]
    reader = SessionEventReader(client, uuid4(), limit=2)

    assert [entry.cursor for entry in await reader.read_page()] == [1, 2]
    assert reader.cursor == 2
    assert reader.more_available

    with pytest.raises(ValueError, match="did not account for cursor 3"):
        await reader.read_page()

    assert [entry.cursor for entry in reader.entries] == [1, 2]
    assert reader.cursor == 2
    assert reader.more_available


async def test_history_reader_returns_one_page_so_callers_can_evaluate_predicates() -> None:
    client = create_autospec(Client, instance=True)
    first = history_service_pb2.ReadSessionEventsResponse(last_cursor=3)
    first.entries.extend([_entry(1), _entry(2)])
    second = history_service_pb2.ReadSessionEventsResponse(last_cursor=10)
    second.entries.extend([_entry(3), _entry(4)])
    client.read_session_events.side_effect = [first, second]
    reader = SessionEventReader(client, uuid4(), limit=2)

    assert [entry.cursor for entry in await reader.read_page()] == [1, 2]
    # A full page ending at cursor 2 must not jump to the first response's global watermark 3.
    assert reader.cursor == 2
    assert reader.more_available
    assert [entry.cursor for entry in await reader.read_page()] == [3, 4]
    assert reader.cursor == 4
    assert client.read_session_events.await_count == 2


@pytest.mark.parametrize("healthy_kind", ["empty_page", "pending_attachment"])
async def test_history_reader_resets_outage_budget_after_a_healthy_response(
    healthy_kind: str, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr(history_reads_module, "RECONNECT_PAUSE_SECONDS", 0)
    monkeypatch.setattr(history_reads_module, "RECONNECT_SECONDS", 10)
    elapsed = [0.0]
    monkeypatch.setattr(tenacity, "time", SimpleNamespace(monotonic=lambda: elapsed[0]))
    client = create_autospec(Client, instance=True)
    reader = SessionEventReader(client, uuid4())
    healthy = history_service_pb2.ReadSessionEventsResponse()
    if healthy_kind == "empty_page":
        responses: list[BaseException | history_service_pb2.ReadSessionEventsResponse] = [
            _unavailable_error(),
            healthy,
            _unavailable_error(),
            healthy,
        ]
        advances = [9.0, 100.0, 0.5, 0.0]
    else:
        missing_request = httpx.Request("GET", "https://app.test.invalid/history")
        missing = httpx.HTTPStatusError(
            "pending", request=missing_request, response=httpx.Response(404, request=missing_request)
        )
        responses = [_unavailable_error(), missing, _unavailable_error(), healthy]
        advances = [9.0, 0.0, 0.5, 0.0]

        async def session(_thread_id: object) -> object:
            elapsed[0] += 100
            return object()

        client.session.side_effect = session

    async def read(_thread_id: object, *, after_cursor: int, limit: int) -> object:
        del after_cursor, limit
        elapsed[0] += advances.pop(0)
        response = responses.pop(0)
        if isinstance(response, BaseException):
            raise response
        return response

    client.read_session_events.side_effect = read

    assert await reader.read_page() == []
    if healthy_kind == "pending_attachment":
        assert reader.pending_attachment
    # The healthy response ends the first outage window. A later brief outage gets a fresh budget.
    assert await reader.read_page() == []
    assert client.read_session_events.await_count == 4


async def test_history_reader_retries_proxy_outage_but_not_real_authorization_refusal(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(history_reads_module, "RECONNECT_PAUSE_SECONDS", 0)
    requests: list[tuple[str, bytes]] = []

    async def unavailable(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(writer, "503 Service Unavailable")

    async def proxy_denied(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(writer, "403 Forbidden", b"Access denied\r\n", "text/plain")

    async def healthy(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(
            writer,
            "200 OK",
            ParseDict({"lastCursor": "0"}, history_service_pb2.ReadSessionEventsResponse()).SerializeToString(),
            "application/proto",
        )

    async with _app(unavailable, proxy_denied, healthy, requests=requests) as (client, _):
        assert await SessionEventReader(client, uuid4()).read_page() == []
    assert len(requests) == 3

    async def app_refused(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(writer, "403 Forbidden", b"{}", "application/json")

    async with _app(app_refused, requests=requests) as (client, _):
        with pytest.raises(httpx.HTTPStatusError):
            await SessionEventReader(client, uuid4()).read_page()
    assert len(requests) == 4


async def test_history_reader_bounds_a_prolonged_outage(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(history_reads_module, "RECONNECT_SECONDS", 10)
    monkeypatch.setattr(history_reads_module, "RECONNECT_PAUSE_SECONDS", 0)
    elapsed = [0.0]
    monkeypatch.setattr(tenacity, "time", SimpleNamespace(monotonic=lambda: elapsed[0]))
    client = create_autospec(Client, instance=True)

    async def unavailable(*_args: object, **_kwargs: object) -> None:
        elapsed[0] += 6
        raise _unavailable_error()

    client.read_session_events.side_effect = unavailable

    with pytest.raises(TimeoutError, match="stayed unavailable"):
        await SessionEventReader(client, uuid4()).read_page()
    assert client.read_session_events.await_count == 2


async def test_history_reader_treats_only_initial_history_404_as_pending_attachment() -> None:
    thread_id = uuid4()
    client = create_autospec(Client, instance=True)
    client.read_session_events.return_value = history_service_pb2.ReadSessionEventsResponse()
    reader = SessionEventReader(client, thread_id)
    await reader.read_page()
    missing_request = httpx.Request("GET", f"https://app.test.invalid/sessions/{thread_id}/events")
    missing = httpx.HTTPStatusError(
        "missing", request=missing_request, response=httpx.Response(404, request=missing_request)
    )
    client.read_session_events.side_effect = missing

    with pytest.raises(httpx.HTTPStatusError) as caught:
        await reader.read_page()

    assert caught.value is missing
    client.session.assert_not_awaited()


async def test_history_reader_waits_for_history_attachment_when_dispatcher_session_exists() -> None:
    client = create_autospec(Client, instance=True)
    request = httpx.Request("GET", "https://app.test.invalid/history")
    missing = httpx.HTTPStatusError("missing", request=request, response=httpx.Response(404, request=request))
    client.read_session_events.side_effect = missing
    client.session.return_value = object()
    reader = SessionEventReader(client, uuid4())

    assert await reader.read_page() == []
    assert reader.pending_attachment
    assert client.session.await_count == 1


async def test_history_reader_propagates_unknown_initial_session() -> None:
    client = create_autospec(Client, instance=True)
    request = httpx.Request("GET", "https://app.test.invalid/history")
    missing = httpx.HTTPStatusError("missing", request=request, response=httpx.Response(404, request=request))
    client.read_session_events.side_effect = missing
    client.session.side_effect = missing

    with pytest.raises(httpx.HTTPStatusError) as caught:
        await SessionEventReader(client, uuid4()).read_page()

    assert caught.value is missing


@pytest.mark.parametrize("code", [grpc.StatusCode.NOT_FOUND, grpc.StatusCode.PERMISSION_DENIED])
async def test_history_reader_preserves_native_dispatcher_refusals(code: grpc.StatusCode) -> None:
    client = create_autospec(Client, instance=True)
    request = httpx.Request("GET", "https://app.test.invalid/history")
    missing = httpx.HTTPStatusError("missing", request=request, response=httpx.Response(404, request=request))
    refusal = ServiceError(code, "test refusal")
    client.read_session_events.side_effect = missing
    client.session.side_effect = refusal

    with pytest.raises((httpx.HTTPStatusError, ServiceError)) as caught:
        await SessionEventReader(client, uuid4()).read_page()
    assert caught.value is (missing if code == grpc.StatusCode.NOT_FOUND else refusal)


def _caught_up(through_cursor: int) -> history_service_pb2.FollowSessionResponse:
    return history_service_pb2.FollowSessionResponse(through_cursor=through_cursor, caught_up=empty_pb2.Empty())


def _entries(through_cursor: int) -> history_service_pb2.FollowSessionResponse:
    entries = history_service_pb2.Entries()
    entries.entries.append(_entry(through_cursor))
    return history_service_pb2.FollowSessionResponse(through_cursor=through_cursor, entries=entries)


def _history_stream(*messages: Message) -> bytes:
    return b"".join(frame(message.SerializeToString()) for message in messages) + encode_frame(
        {"metadata": {}}, flags=2
    )


async def test_history_reader_waits_for_a_commit_only_after_reading_to_the_tail() -> None:
    thread_id = uuid4()
    client = create_autospec(Client, instance=True)
    full = history_service_pb2.ReadSessionEventsResponse(last_cursor=3)
    full.entries.extend([_entry(1), _entry(2)])
    tail = history_service_pb2.ReadSessionEventsResponse(last_cursor=3)
    tail.entries.append(_entry(3))
    client.read_session_events.side_effect = [full, tail]
    sent: list[int] = []

    async def follow(_thread_id: object, *, after_cursor: int) -> AsyncIterator[object]:
        assert after_cursor == 3
        for through in (3, 5, 6):
            sent.append(through)
            yield _caught_up(through) if through == 3 else _entries(through)

    client.follow_session.side_effect = follow
    reader = SessionEventReader(client, thread_id, limit=2)

    await reader.read_page()
    await reader.wait_for_next_page()
    client.follow_session.assert_not_called()
    await reader.read_page()
    await reader.wait_for_next_page()
    # The opening catch-up at the read cursor is not a commit; the first frame past it is.
    assert sent == [3, 5]


async def test_history_reader_waits_for_history_to_record_a_pending_session() -> None:
    thread_id = uuid4()
    client = create_autospec(Client, instance=True)
    request = httpx.Request("GET", "https://app.test.invalid/history")
    client.read_session_events.side_effect = httpx.HTTPStatusError(
        "missing", request=request, response=httpx.Response(404, request=request)
    )
    client.session.return_value = object()
    reader = SessionEventReader(client, thread_id)

    await reader.read_page()
    await reader.wait_for_next_page()

    client.wait_for_history_session.assert_awaited_once_with(thread_id)
    client.follow_session.assert_not_called()


@pytest.mark.parametrize(
    ("code", "read_first", "raises"),
    [
        # Before the first read, the read decides whether History has yet to record the Session.
        ("not_found", False, False),
        ("not_found", True, True),
        ("unavailable", True, False),
        ("permission_denied", True, True),
    ],
)
async def test_history_reader_reads_again_only_after_a_transient_wakeup_failure(
    code: str, read_first: bool, raises: bool, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr(history_reads_module, "RECONNECT_PAUSE_SECONDS", 0)
    client = create_autospec(Client, instance=True)
    client.read_session_events.return_value = history_service_pb2.ReadSessionEventsResponse()

    async def follow(_thread_id: object, *, after_cursor: int) -> AsyncIterator[object]:
        del after_cursor
        raise ConnectStreamError({"code": code, "message": "test refusal"})
        yield

    client.follow_session.side_effect = follow
    reader = SessionEventReader(client, uuid4())
    if read_first:
        await reader.read_page()

    if raises:
        with pytest.raises(ConnectStreamError):
            await reader.wait_for_next_page()
    else:
        await reader.wait_for_next_page()


async def test_follow_session_resumes_after_planned_renewal_and_rejects_a_bare_end() -> None:
    thread_id = uuid4()
    bodies: list[history_service_pb2.FollowSessionRequest] = []
    streams = [
        _history_stream(
            _caught_up(4),
            history_service_pb2.FollowSessionResponse(through_cursor=4, reconnect_required=empty_pb2.Empty()),
        ),
        _history_stream(_entries(6)),
    ]

    def respond(request: httpx.Request) -> httpx.Response:
        assert request.url.path == procedure("history", "FollowSession")
        bodies.append(history_service_pb2.FollowSessionRequest.FromString(request.content[5:]))
        return httpx.Response(200, content=streams.pop(0), headers={"Content-Type": "application/connect+proto"})

    async with httpx.AsyncClient(base_url="https://app.test", transport=httpx.MockTransport(respond)) as http:
        frames = Client(http).follow_session(thread_id, after_cursor=2)
        assert (await anext(frames)).HasField("caught_up")
        assert (await anext(frames)).through_cursor == 6
        with pytest.raises(ConnectionError):
            await anext(frames)

    assert [(body.session_id, body.after_cursor, body.follow) for body in bodies] == [
        (str(thread_id), 2, True),
        (str(thread_id), 4, True),
    ]


async def test_history_session_wait_returns_once_the_summary_appears() -> None:
    thread_id = uuid4()
    bodies: list[history_service_pb2.WatchSessionSummariesRequest] = []
    empty = history_service_pb2.WatchSessionSummariesResponse(caught_up=empty_pb2.Empty())
    renewal = history_service_pb2.WatchSessionSummariesResponse(reconnect_required=empty_pb2.Empty())
    recorded = history_service_pb2.WatchSessionSummariesResponse(
        upsert=history_service_pb2.SessionSummary(session_id=str(thread_id))
    )
    streams = [_history_stream(empty, renewal), _history_stream(empty, recorded)]

    def respond(request: httpx.Request) -> httpx.Response:
        assert request.url.path == procedure("history", "WatchSessionSummaries")
        bodies.append(history_service_pb2.WatchSessionSummariesRequest.FromString(request.content[5:]))
        return httpx.Response(200, content=streams.pop(0), headers={"Content-Type": "application/connect+proto"})

    async with httpx.AsyncClient(base_url="https://app.test", transport=httpx.MockTransport(respond)) as http:
        await Client(http).wait_for_history_session(thread_id)

    assert not streams
    assert [(list(body.selected.session_ids), list(body.selected.field_mask.paths)) for body in bodies] == [
        ([str(thread_id)], ["session_id"])
    ] * 2


async def test_sandbox_subscription_assembles_the_opening_upserts() -> None:
    async def snapshots(after: int, writer: asyncio.StreamWriter) -> None:
        del after
        body = _connect_stream(
            {"upsert": {"name": "one", "uid": "u1"}}, {"upsert": {"name": "two", "uid": "u2"}}, {"caughtUp": {}}
        )
        await _respond(writer, "200 OK", body, "application/connect+proto")

    async with _app(snapshots) as (client, _):
        updates = client.sandbox_snapshots()
        snapshot = await anext(updates)
        assert [(row.name, row.uid) for row in snapshot] == [("one", "u1"), ("two", "u2")]
        with pytest.raises(RuntimeError, match="inventory stream ended"):
            await anext(updates)


async def test_sandbox_subscription_applies_upserts_and_removals_by_uid() -> None:
    async def updates(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(
            writer,
            "200 OK",
            _connect_stream(
                {"upsert": {"name": "box", "uid": "old"}},
                {"caughtUp": {}},
                {"removed": {"uid": "old"}},
                {"upsert": {"name": "box", "uid": "new"}},
                {"removed": {"uid": "old"}},
                {"upsert": {"name": "other", "uid": "u2"}},
                {"removed": {"uid": "new"}},
            ),
            "application/connect+proto",
        )

    async with _app(updates) as (client, _):
        stream = client.sandbox_snapshots()
        assert [(row.name, row.uid) for row in await anext(stream)] == [("box", "old")]
        assert [(row.name, row.uid) for row in await anext(stream)] == []
        assert [(row.name, row.uid) for row in await anext(stream)] == [("box", "new")]
        assert [(row.name, row.uid) for row in await anext(stream)] == [("box", "new"), ("other", "u2")]
        assert [(row.name, row.uid) for row in await anext(stream)] == [("other", "u2")]
        await stream.aclose()


async def test_sandbox_subscription_reconnects_with_a_fresh_complete_snapshot() -> None:
    async def interrupted(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(
            writer,
            "200 OK",
            _connect_stream(
                {"upsert": {"name": "box", "uid": "old"}},
                {"caughtUp": {}},
                error={"code": "unavailable", "message": "reconnect for a current snapshot"},
            ),
            "application/connect+proto",
        )

    async def restarted(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(
            writer,
            "200 OK",
            _connect_stream({"upsert": {"name": "box", "uid": "new"}}, {"caughtUp": {}}),
            "application/connect+proto",
        )

    async with _app(interrupted, restarted) as (client, _):
        stream = client.sandbox_snapshots()
        assert [(row.name, row.uid) for row in await anext(stream)] == [("box", "old")]
        assert [(row.name, row.uid) for row in await anext(stream)] == [("box", "new")]
        await stream.aclose()


async def test_sandbox_subscription_does_not_reconnect_after_grpc_denial() -> None:
    async def refused(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(
            writer,
            "200 OK",
            _connect_stream(error={"code": "permission_denied", "message": "permission denied"}),
            "application/connect+proto",
        )

    async with _app(refused) as (client, _):
        with pytest.raises(RuntimeError, match="permission denied"):
            await anext(client.sandbox_snapshots())


async def test_sandbox_subscription_rejects_a_removal_before_caught_up() -> None:
    async def early(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(
            writer,
            "200 OK",
            _connect_stream({"upsert": {"name": "opening", "uid": "u"}}, {"removed": {"uid": "u"}}),
            "application/connect+proto",
        )

    async with _app(early) as (client, _):
        with pytest.raises(RuntimeError, match="before caught_up"):
            await anext(client.sandbox_snapshots())


@pytest.mark.parametrize("status", ["401 Unauthorized", "403 Forbidden"])
async def test_sandbox_subscription_does_not_retry_any_authorization_refusal(status: str) -> None:
    requests = 0

    async def refused(after: int, writer: asyncio.StreamWriter) -> None:
        nonlocal requests
        del after
        requests += 1
        await _respond(writer, status, b"Access denied\r\n", "text/plain")

    async with _app(refused) as (client, _):
        with pytest.raises(httpx.HTTPStatusError):
            await anext(client.sandbox_snapshots())
    assert requests == 1


async def test_get_environment_uses_the_exact_generated_route_and_uid_query() -> None:
    observed: list[tuple[str, bytes]] = []

    async def descriptor(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(
            writer,
            "200 OK",
            ParseDict(
                {
                    "environment": {
                        "name": "box",
                        "uid": "target-uid",
                        "observedState": {
                            "operatingMode": "OPERATING_MODE_RUNNING",
                            "readiness": {"state": "READINESS_STATE_READY"},
                        },
                    }
                },
                environment_service_pb2.GetEnvironmentResponse(),
            ).SerializeToString(),
            "application/proto",
        )

    async with _app(descriptor, requests=observed) as (client, _):
        environment = await client.get_environment(identity_pb2.EnvironmentTarget(name="box", uid="target-uid"))

    assert (environment.name, environment.uid) == ("box", "target-uid")
    assert environment.observed_state.operating_mode == environment_service_pb2.OPERATING_MODE_RUNNING
    assert environment.observed_state.readiness.state == environment_service_pb2.READINESS_STATE_READY
    assert f"POST {procedure('environments', 'GetEnvironment')} HTTP/1.1" in observed[0][0]
    assert MessageToDict(environment_service_pb2.GetEnvironmentRequest.FromString(observed[0][1])) == {
        "environmentUid": "target-uid"
    }


async def test_get_environment_retries_a_roll_with_the_original_uid() -> None:
    target = identity_pb2.EnvironmentTarget(name="box", uid="original")
    seen: list[str] = []

    def respond(request: httpx.Request) -> httpx.Response:
        seen.append(environment_service_pb2.GetEnvironmentRequest.FromString(request.content).environment_uid)
        if len(seen) == 1:
            target.uid = "replacement"
            return httpx.Response(503)
        response = environment_service_pb2.GetEnvironmentResponse()
        response.environment.uid = "original"
        return httpx.Response(200, content=response.SerializeToString())

    async with httpx.AsyncClient(base_url="https://app.test", transport=httpx.MockTransport(respond)) as http:
        assert (await Client(http).get_environment(target)).uid == "original"
    assert seen == ["original", "original"]


@pytest.mark.parametrize(("status", "attempts"), [(503, 3), (403, 1), (404, 1)])
async def test_get_environment_bounds_retries_and_preserves_refusals(status: int, attempts: int) -> None:
    observed: list[tuple[str, bytes]] = []

    async def unavailable(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(writer, f"{status} Error")

    async with _app(*([unavailable] * attempts), requests=observed) as (client, _):
        with pytest.raises(httpx.HTTPStatusError) as failure:
            await client.get_environment(identity_pb2.EnvironmentTarget(uid="target-uid"))
    assert failure.value.response.status_code == status
    assert len(observed) == attempts


async def test_create_sandbox_does_not_replay_a_lost_response() -> None:
    observed: list[tuple[str, bytes]] = []

    async def unavailable(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(writer, "503 Service Unavailable")

    async with _app(unavailable, requests=observed) as (client, _):
        with pytest.raises(httpx.HTTPStatusError) as failure:
            await client.create_sandbox(environment_service_pb2.CreateEnvironmentRequest(name="box"))
    assert failure.value.response.status_code == 503
    assert len(observed) == 1


async def test_create_sandbox_captures_the_exact_complete_ack_without_retrying() -> None:
    observed: list[tuple[str, bytes]] = []
    uid = "opaque-sandbox-uid"

    async def created(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(
            writer,
            "200 OK",
            ParseDict(
                {"name": "box", "uid": str(uid)}, environment_service_pb2.CreateEnvironmentResponse()
            ).SerializeToString(),
            "application/proto",
        )

    async with _app(created, requests=observed) as (client, _):
        target = await client.create_sandbox(
            environment_service_pb2.CreateEnvironmentRequest(name="box", template="test-template")
        )

    assert target == identity_pb2.EnvironmentTarget(name="box", uid=str(uid))
    assert client.opened_sandbox_uids == {uid}
    assert len(observed) == 1
    assert f"POST {procedure('environments', 'CreateEnvironment')} HTTP/1.1" in observed[0][0]


async def test_create_session_rejects_a_different_sandbox_uid() -> None:
    async def opened(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(
            writer,
            "200 OK",
            ParseDict(
                {
                    "session": {
                        "placement": {"environmentHosted": {"environment": {"name": "box", "uid": "different-uid"}}}
                    }
                },
                app_service_pb2.CreateSessionResponse(),
            ).SerializeToString(),
            "application/proto",
        )

    async with _app(opened) as (client, _):
        with pytest.raises(RuntimeError, match="different Environment identity"):
            await client.create_session(uuid4(), sandbox_uid="expected-uid", identity_uid="box-identity")
        assert not client.opened_sandbox_uids


async def test_sandbox_mutations_carry_the_expected_uid() -> None:
    observed: list[tuple[str, bytes]] = []
    uid = str(uuid4())

    target = identity_pb2.EnvironmentTarget(name="box", uid=uid)

    async def accepted(_after: int, writer: asyncio.StreamWriter) -> None:
        await _respond(writer, "200 OK", b"", "application/proto")

    async def resumed(_after: int, writer: asyncio.StreamWriter) -> None:
        body = {"environmentUid": uid, "outcome": "RESUME_OUTCOME_REQUESTED", "wakeGeneration": "8"}
        await _respond(
            writer,
            "200 OK",
            ParseDict(body, environment_service_pb2.ResumeEnvironmentResponse()).SerializeToString(),
            "application/proto",
        )

    async with _app(accepted, resumed, accepted, requests=observed) as (client, _):
        await client.suspend_sandbox(target)
        response = await client.resume_sandbox(target)
        await client.delete_sandbox(target)

    assert response.environment_uid == uid
    assert response.outcome == environment_service_pb2.RESUME_OUTCOME_REQUESTED
    assert response.HasField("wake_generation")
    assert response.wake_generation == 8

    paths_and_methods = [request.split("\r\n", 1)[0] for request, _ in observed]
    assert paths_and_methods == [
        f"POST {procedure('environments', 'SuspendEnvironment')} HTTP/1.1",
        f"POST {procedure('environments', 'ResumeEnvironment')} HTTP/1.1",
        f"POST {procedure('environments', 'DeleteEnvironment')} HTTP/1.1",
    ]
    assert environment_service_pb2.SuspendEnvironmentRequest.FromString(observed[0][1]).environment_uid == uid
    assert environment_service_pb2.ResumeEnvironmentRequest.FromString(observed[1][1]).environment_uid == uid
    assert environment_service_pb2.DeleteEnvironmentRequest.FromString(observed[2][1]).environment_uid == uid


if __name__ == "__main__":
    pytest_bazel.main()
