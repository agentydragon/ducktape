"""HTTP client for the Go app and its EnvironmentService Connect facade.

Session events arrive as shared `EventEntry` messages; consumers dispatch on
`entry.event.WhichOneof("observation")`.
"""

from __future__ import annotations

import asyncio
import time
from collections.abc import AsyncGenerator, AsyncIterator
from contextlib import aclosing, asynccontextmanager
from http import HTTPStatus
from typing import Self
from uuid import UUID

import grpc
import httpx
from google.protobuf import field_mask_pb2
from google.protobuf.json_format import MessageToDict
from google.protobuf.message import Message
from opentelemetry.trace.propagation.tracecontext import TraceContextTextMapPropagator
from tenacity import AsyncRetrying, retry_if_exception, stop_after_attempt, stop_after_delay, wait_fixed

from agentplane.app.api import app_service_pb2
from agentplane.app.testing.connect import procedure
from agentplane.app.testing.connect_stream import ConnectStreamError, data_frames, rpc_stream
from agentplane.app.testing.models import SessionView, session_view_from_proto_json
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.environments.runtimeconfig.model_catalog import ModelCatalog
from agentplane.controlplane.environments.testing.environment_inventory import EnvironmentInventory
from agentplane.controlplane.environments.testing.environment_ref import EnvironmentRef
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.grpc.calls import ServiceError
from agentplane.history_service.api import history_service_pb2
from agentplane.proto import identity_pb2, session_pb2

# The generated protocol stubs' own stub chain, which the mypy aspect resolves for direct deps only.

REQUEST_SECONDS = 30.0


# How long idempotent History reads may retry while the app has no ready replica.
RECONNECT_SECONDS = 600.0
RECONNECT_PAUSE_SECONDS = 2.0
_ROLLING_STATUSES = frozenset({HTTPStatus.BAD_GATEWAY, HTTPStatus.SERVICE_UNAVAILABLE, HTTPStatus.GATEWAY_TIMEOUT})


def _no_app_answered(response: httpx.Response) -> bool:
    """Whether the response came from something in front of the app rather than the app: a
    502/503/504, or a `403` with a plain-text body such as a proxy's "Access denied". The app's own
    refusals are JSON, so a JSON `403` is a verdict, not a gap."""
    return response.status_code in _ROLLING_STATUSES or (
        response.status_code == HTTPStatus.FORBIDDEN
        and response.headers.get("content-type", "").startswith("text/plain")
    )


def _session_not_found(error: BaseException) -> bool:
    """The Dispatcher Session or History summary is not available yet."""
    return (isinstance(error, httpx.HTTPStatusError) and error.response.status_code == HTTPStatus.NOT_FOUND) or (
        isinstance(error, ServiceError) and error.code == grpc.StatusCode.NOT_FOUND
    )


class Client:
    """App API methods over an existing authenticated HTTP client."""

    def __init__(self, http: httpx.AsyncClient, *, dispatcher: SessionDispatcherClient | None = None) -> None:
        self.opened_environment_uids: set[str] = set()
        self._http = http
        self._dispatcher = dispatcher

    @classmethod
    @asynccontextmanager
    async def connect(
        cls, *, base_url: str, token: str, dispatcher: SessionDispatcherClient | None = None
    ) -> AsyncIterator[Self]:
        """Own a bearer-authenticated transport for the lifetime of the context."""
        async with httpx.AsyncClient(
            base_url=base_url.rstrip("/"),
            headers={"Authorization": f"Bearer {token}"},
            timeout=httpx.Timeout(REQUEST_SECONDS),
            follow_redirects=False,
            event_hooks={"request": [cls._inject_trace_context]},
        ) as http:
            yield cls(http, dispatcher=dispatcher)

    @staticmethod
    async def _inject_trace_context(request: httpx.Request) -> None:
        TraceContextTextMapPropagator().inject(request.headers)

    async def _rpc(self, service: str, method: str, request: Message) -> bytes:
        response = await self._http.post(
            procedure(service, method),
            content=request.SerializeToString(),
            headers={
                "Connect-Protocol-Version": "1",
                "Content-Type": "application/proto",
                "Accept": "application/proto",
            },
        )
        response.raise_for_status()
        return response.content

    async def models(self) -> ModelCatalog:
        """Which models each harness may be opened with, as this deployment is configured."""
        response = MessageToDict(
            app_service_pb2.ListModelsResponse.FromString(
                await self._rpc("app", "ListModels", app_service_pb2.ListModelsRequest())
            )
        )
        grouping = response.get("grouping") or {}
        return ModelCatalog.model_validate(
            {
                "route_groups": [
                    {"id": group["id"], "display_name": group["displayName"], "models": group["models"]}
                    for group in grouping.get("groups", [])
                ],
                "models": [
                    {
                        "model": model["model"],
                        "display_name": model["displayName"],
                        "reasoning_efforts": model["reasoningEfforts"],
                    }
                    for model in response.get("models", [])
                ],
                "harnesses": {offer["harness"]: offer["models"] for offer in response.get("harnesses", [])},
            }
        )

    async def presets(self) -> app_service_pb2.ListEnvironmentPresetsResponse:
        response = await self._rpc("app", "ListEnvironmentPresets", app_service_pb2.ListEnvironmentPresetsRequest())
        return app_service_pb2.ListEnvironmentPresetsResponse.FromString(response)

    async def create_environment(
        self, spec: environment_service_pb2.CreateEnvironmentRequest
    ) -> identity_pb2.EnvironmentTarget:
        """Create once and return the exact incarnation acknowledged by the app."""
        created = environment_service_pb2.CreateEnvironmentResponse.FromString(
            await self._rpc("environments", "CreateEnvironment", spec)
        )
        if created.name != spec.name or not created.uid:
            raise RuntimeError("EnvironmentService returned an invalid created target")
        self.opened_environment_uids.add(created.uid)
        return identity_pb2.EnvironmentTarget(name=created.name, uid=created.uid)

    async def get_environment(self, target: EnvironmentRef) -> environment_service_pb2.EnvironmentDescriptor:
        """Read one authorized Environment target, fenced by its UID."""
        # The Dispatcher and EnvironmentService roll together. Only retry this read,
        # with the original UID, even if a proxy lost the response after forwarding it.
        request = environment_service_pb2.GetEnvironmentRequest(environment_uid=self._environment_uid(target))
        read = AsyncRetrying(
            retry=retry_if_exception(
                lambda e: (
                    isinstance(e, httpx.HTTPStatusError) and e.response.status_code == HTTPStatus.SERVICE_UNAVAILABLE
                )
            ),
            stop=stop_after_attempt(3),
            wait=wait_fixed(1),
            reraise=True,
        )
        response: bytes = await read(self._rpc, "environments", "GetEnvironment", request)
        environment = environment_service_pb2.GetEnvironmentResponse.FromString(response).environment
        if environment.uid != request.environment_uid:
            raise RuntimeError("EnvironmentService returned a different Environment UID")
        return environment

    async def runtime_diagnostics(self, target: EnvironmentRef) -> session_pb2.GetStatusResponse:
        response = environment_service_pb2.GetRuntimeDiagnosticsResponse.FromString(
            await self._rpc(
                "environments",
                "GetRuntimeDiagnostics",
                environment_service_pb2.GetRuntimeDiagnosticsRequest(environment_uid=self._environment_uid(target)),
            )
        ).diagnostics
        if (
            response.environment_uid != target.uid
            or not response.incarnation_uid
            or not response.HasField("observed_at")
            or not response.status.environment_runtime_boot_id
        ):
            raise RuntimeError("EnvironmentService returned incomplete or mismatched Runtime evidence")
        return response.status

    async def environment_snapshots(self) -> AsyncGenerator[list[environment_service_pb2.EnvironmentDescriptor]]:
        """Yield complete inventories reconstructed from the EnvironmentService watch."""

        while True:
            inventory = EnvironmentInventory()
            reconnect = False
            async with rpc_stream(
                self._http,
                "environments",
                "WatchEnvironments",
                environment_service_pb2.WatchEnvironmentsRequest(),
                binary=True,
                timeout=httpx.Timeout(REQUEST_SECONDS, read=None),
            ) as response:
                response.raise_for_status()
                try:
                    async for result in data_frames(response):
                        frame = environment_service_pb2.WatchEnvironmentsResponse.FromString(result)
                        if (environments := inventory.apply(frame)) is not None:
                            yield environments
                except ConnectStreamError as error:
                    if error.code == "unavailable":
                        reconnect = True
                    else:
                        raise RuntimeError(f"Environment watch failed: {error.error}") from error
            if not reconnect:
                raise RuntimeError("the Environment inventory stream ended")
            await asyncio.sleep(RECONNECT_PAUSE_SECONDS)

    async def suspend_environment(self, target: EnvironmentRef) -> None:
        await self._rpc(
            "environments",
            "SuspendEnvironment",
            environment_service_pb2.SuspendEnvironmentRequest(environment_uid=self._environment_uid(target)),
        )

    async def resume_environment(self, target: EnvironmentRef) -> environment_service_pb2.ResumeEnvironmentResponse:
        data = await self._rpc(
            "environments",
            "ResumeEnvironment",
            environment_service_pb2.ResumeEnvironmentRequest(environment_uid=self._environment_uid(target)),
        )
        response = environment_service_pb2.ResumeEnvironmentResponse.FromString(data)
        if response.environment_uid != target.uid or response.outcome not in (
            environment_service_pb2.RESUME_OUTCOME_REQUESTED,
            environment_service_pb2.RESUME_OUTCOME_ALREADY_RUNNING,
        ):
            raise RuntimeError(f"Environment resume was not accepted: {response}")
        return response

    async def delete_environment(self, target: EnvironmentRef) -> None:
        await self._rpc(
            "environments",
            "DeleteEnvironment",
            environment_service_pb2.DeleteEnvironmentRequest(environment_uid=self._environment_uid(target)),
        )

    @staticmethod
    def _environment_uid(target: EnvironmentRef) -> str:
        if not target.uid:
            raise ValueError("an Environment UID is required")
        return target.uid

    async def create_session_and_wait(
        self,
        session_id: UUID,
        *,
        dispatcher: SessionDispatcherClient,
        environment_uid: str,
        identity_uid: str,
        overrides: dict[str, object] | None = None,
        setup_script: str | None = None,
    ) -> None:
        """Create a Session, then wait for the Dispatcher admission by its global ID.

        Retrying with the same Session ID and overrides answers the same Session.
        """
        session = await self.create_session(
            session_id,
            environment_uid=environment_uid,
            identity_uid=identity_uid,
            overrides=overrides,
            setup_script=setup_script,
        )
        await self.wait_for_session_acceptance(dispatcher, session_id, session=session)

    async def create_session(
        self,
        session_id: UUID,
        *,
        environment_uid: str,
        identity_uid: str,
        overrides: dict[str, object] | None = None,
        setup_script: str | None = None,
    ) -> session_dispatcher_pb2.Session:
        """Create once and return its first durable materialization state."""
        if not environment_uid or not identity_uid:
            raise ValueError("Environment and Identity UIDs are required")
        body = app_service_pb2.CreateSessionRequest(
            session_id=str(session_id), environment_uid=environment_uid, identity_uid=identity_uid, spec=overrides or {}
        )
        if setup_script is not None:
            body.setup_script.string_value = setup_script
        answered = await self._rpc("app", "CreateSession", body)
        response = app_service_pb2.CreateSessionResponse.FromString(answered)
        session = response.session
        match session.placement.WhichOneof("kind"):
            case "environment_hosted":
                target = session.placement.environment_hosted.environment_uid
            case "central_sampler_v1":
                target = session.placement.central_sampler_v1.executor_environment_uid
            case _:
                raise RuntimeError("Session omitted its exact Environment placement")
        if target != environment_uid:
            raise RuntimeError("Session creation acknowledged a different Environment identity")
        self.opened_environment_uids.add(target)
        return session

    async def wait_for_session_acceptance(
        self,
        dispatcher: SessionDispatcherClient,
        session_id: UUID,
        *,
        session: session_dispatcher_pb2.Session,
        timeout_s: float = REQUEST_SECONDS,
    ) -> None:
        """Wait until the Dispatcher observes acceptance by the placement owner."""
        deadline = time.monotonic() + timeout_s
        while True:
            if session.status.materialization == session_dispatcher_pb2.SessionStatus.MATERIALIZATION_ACCEPTED:
                return
            if session.status.materialization in (
                session_dispatcher_pb2.SessionStatus.MATERIALIZATION_FAILED,
                session_dispatcher_pb2.SessionStatus.MATERIALIZATION_UNKNOWN,
            ):
                raise RuntimeError(
                    f"Session {session.session_id} ended in {session.status.materialization}: {session.status.reason}"
                )
            if time.monotonic() >= deadline:
                raise TimeoutError(
                    f"Session {session.session_id} remained in {session.status.materialization}: {session.status.reason}"
                )
            await asyncio.sleep(0.2)
            try:
                session = await dispatcher.get_session(str(session_id))
                if session.session_id != str(session_id):
                    raise RuntimeError(
                        f"Dispatcher returned Session {session.session_id} while waiting for Session {session_id}"
                    )
            except ServiceError as error:
                if error.code != grpc.StatusCode.UNAVAILABLE:
                    raise

    async def wait_for_session_feed(self, session_id: UUID, *, timeout_s: float) -> SessionView:
        """Wait until History has folded the runner's first feed announcement into the Session view."""
        async for attempt in AsyncRetrying(
            stop=stop_after_delay(timeout_s),
            wait=wait_fixed(0.2),
            retry=retry_if_exception(lambda error: isinstance(error, AssertionError) or _session_not_found(error)),
            reraise=True,
        ):
            with attempt:
                view = await self.session_view(session_id)
                assert view.feed_status is not None, f"Session {session_id} has no runner feed yet"
        return view

    async def wait_for_session_view(self, session_id: UUID, *, timeout_s: float) -> SessionView:
        """Wait for Dispatcher membership and a History summary; App metadata is optional."""
        return await AsyncRetrying(
            stop=stop_after_delay(timeout_s),
            wait=wait_fixed(0.2),
            retry=retry_if_exception(_session_not_found),
            reraise=True,
        )(self.session_view, session_id)

    async def session_views(self, *, environment_uid: str) -> AsyncGenerator[SessionView]:
        """Enumerate Dispatcher Sessions for artifact capture, including those without App metadata."""
        page_token = ""
        while True:
            request = session_dispatcher_pb2.ListSessionsRequest(limit=100, page_token=page_token)
            if self._dispatcher is not None:
                page = await self._dispatcher.unary(self._dispatcher.stub.ListSessions, request)
            else:
                page = session_dispatcher_pb2.ListSessionsResponse.FromString(
                    await self._rpc("dispatcher", "ListSessions", request)
                )
            for session in page.sessions:
                placement = session.placement
                environment = (
                    placement.environment_hosted.environment_uid
                    if placement.WhichOneof("kind") == "environment_hosted"
                    else placement.central_sampler_v1.executor_environment_uid
                )
                if environment != environment_uid:
                    continue
                try:
                    yield await self._session_view(session)
                except httpx.HTTPStatusError as error:
                    if error.response.status_code == HTTPStatus.NOT_FOUND:
                        continue
                    raise
            if not page.next_page_token:
                return
            page_token = page.next_page_token

    async def session(self, session_id: UUID) -> session_dispatcher_pb2.Session:
        """Use an injected native test transport or an operator's Connect handler."""
        if self._dispatcher is not None:
            return await self._dispatcher.get_session(str(session_id))
        response = session_dispatcher_pb2.GetSessionResponse.FromString(
            await self._rpc(
                "dispatcher", "GetSession", session_dispatcher_pb2.GetSessionRequest(session_id=str(session_id))
            )
        )
        return response.session

    async def session_view(self, session_id: UUID) -> SessionView:
        """Compose Dispatcher membership, optional App metadata and History in this client."""
        return await self._session_view(await self.session(session_id))

    async def _session_view(self, session: session_dispatcher_pb2.Session) -> SessionView:
        session_id = session.session_id
        summary = MessageToDict(
            history_service_pb2.GetSessionSummaryResponse.FromString(
                await self._rpc(
                    "history",
                    "GetSessionSummary",
                    history_service_pb2.GetSessionSummaryRequest(session_id=str(session_id)),
                )
            ).summary
        )
        try:
            metadata = MessageToDict(
                app_service_pb2.GetSessionMetadataResponse.FromString(
                    await self._rpc(
                        "app",
                        "GetSessionMetadata",
                        app_service_pb2.GetSessionMetadataRequest(session_id=str(session_id)),
                    )
                ).metadata
            )
        except httpx.HTTPStatusError as error:
            if error.response.status_code != HTTPStatus.NOT_FOUND:
                raise
            metadata = {"sessionId": session_id}
        metadata["createdAt"] = session.created_at.ToJsonString()
        return session_view_from_proto_json(metadata, summary, archived=session.status.archived)

    async def read_session_events(
        self, session_id: UUID, *, after_cursor: int = 0, limit: int = 128
    ) -> history_service_pb2.ReadSessionEventsResponse:
        """Read one typed History page through the authenticated App facade."""
        if after_cursor < 0 or not 1 <= limit <= 1000:
            raise ValueError("invalid session history page")
        data = await self._rpc(
            "history",
            "ReadSessionEvents",
            history_service_pb2.ReadSessionEventsRequest(
                session_id=str(session_id), after_cursor=after_cursor, limit=limit
            ),
        )
        return history_service_pb2.ReadSessionEventsResponse.FromString(data)

    async def follow_session(
        self, session_id: UUID, *, after_cursor: int
    ) -> AsyncGenerator[history_service_pb2.FollowSessionResponse]:
        """Follow History's raw entries after `after_cursor`, connecting again from the covered cursor at each
        planned renewal."""
        while True:
            request = history_service_pb2.FollowSessionRequest(
                session_id=str(session_id), after_cursor=after_cursor, follow=True
            )
            async with (
                rpc_stream(
                    self._http,
                    "history",
                    "FollowSession",
                    request,
                    binary=True,
                    timeout=httpx.Timeout(REQUEST_SECONDS, read=None),
                ) as response,
                aclosing(data_frames(response.raise_for_status())) as frames,
            ):
                async for data in frames:
                    frame = history_service_pb2.FollowSessionResponse.FromString(data)
                    after_cursor = max(after_cursor, frame.through_cursor)
                    if frame.HasField("reconnect_required"):
                        break
                    yield frame
                else:
                    raise ConnectionError("History ended the follow without planned renewal")

    async def wait_for_history_session(self, session_id: UUID) -> None:
        """Return once History has recorded the Session."""
        request = history_service_pb2.WatchSessionSummariesRequest(
            selected=history_service_pb2.SelectedSessionSummaries(
                session_ids=[str(session_id)], field_mask=field_mask_pb2.FieldMask(paths=["session_id"])
            )
        )
        while True:
            async with (
                rpc_stream(
                    self._http,
                    "history",
                    "WatchSessionSummaries",
                    request,
                    binary=True,
                    timeout=httpx.Timeout(REQUEST_SECONDS, read=None),
                ) as response,
                aclosing(data_frames(response.raise_for_status())) as frames,
            ):
                async for data in frames:
                    frame = history_service_pb2.WatchSessionSummariesResponse.FromString(data)
                    # A Session without history has no upsert in the opening; one follows once it is recorded.
                    if frame.HasField("upsert"):
                        return
                    if frame.HasField("reconnect_required"):
                        break
                else:
                    raise ConnectionError("History ended the summary watch without planned renewal")

    async def session_summary(self, session_id: UUID) -> history_service_pb2.SessionSummary:
        """Read History's raw commit and feed state, without substituting the folded Session view."""
        data = await self._rpc(
            "history", "GetSessionSummary", history_service_pb2.GetSessionSummaryRequest(session_id=str(session_id))
        )
        return history_service_pb2.GetSessionSummaryResponse.FromString(data).summary
