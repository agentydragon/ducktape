"""gRPC client for the Environments Runtime proxy reached through the stable Environments Service."""

from collections.abc import Awaitable, Callable

import grpc
from google.protobuf.message import Message

from agentplane.controlplane.session_dispatcher.runtime_proxy_metadata import (
    ENVIRONMENT_UID_HEADER,
    INCARNATION_UID_HEADER,
)
from agentplane.env.api import environment_runtime_pb2_grpc
from agentplane.grpc.calls import ServiceError, call_unary, dial
from agentplane.harness_host import harness_host_pb2, harness_host_pb2_grpc
from agentplane.proto import session_pb2
from agentplane.proto.identity_pb2 import SandboxDestination

# gazelle:include_dep @pypi//grpcio


class EnvironmentControlClient:
    """Calls the Environments Service on a fresh connection for each RPC; the proxy replica
    receiving the call uses the environment UID to select its local runner connection."""

    def __init__(
        self,
        *,
        control_target: str,
        host_target: str | None = None,
        request_timeout_s: float,
        channel_credentials: grpc.ChannelCredentials | None = None,
        server_name: str | None = None,
    ) -> None:
        if "{namespace}" in control_target or (host_target and "{namespace}" in host_target):
            raise ValueError("configure a resolved Runtime proxy endpoint")
        self.control_target = control_target
        self.host_target = host_target or control_target
        self.request_timeout_s = request_timeout_s
        self.channel_credentials = channel_credentials
        self.server_name = server_name

    def runner(self, destination: SandboxDestination) -> EnvironmentRunner:
        return EnvironmentRunner(self, destination)

    def _metadata(
        self, destination: SandboxDestination, expected_incarnation_uid: str | None = None
    ) -> tuple[tuple[str, str], ...]:
        target = destination.target
        if not target.name or not target.uid:
            raise ValueError("an exact Environment name and UID are required")
        legacy = target.namespace or destination.HasField("owner")
        if legacy and (
            not target.namespace
            or destination.owner.namespace != target.namespace
            or destination.owner.name != target.name
        ):
            raise ValueError("inconsistent legacy Environment destination")
        metadata = ((ENVIRONMENT_UID_HEADER, target.uid),)
        if expected_incarnation_uid is not None:
            return (*metadata, (INCARNATION_UID_HEADER, expected_incarnation_uid))
        return metadata

    async def runner_unary[T](
        self,
        destination: SandboxDestination,
        call: Callable[[environment_runtime_pb2_grpc.EnvironmentRuntimeAsyncStub], Callable[..., Awaitable[T]]],
        request: Message,
        *,
        timeout_s: float | None = None,
        expected_incarnation_uid: str | None = None,
    ) -> T:
        return await self._unary(
            destination,
            lambda channel: call(environment_runtime_pb2_grpc.EnvironmentRuntimeStub(channel)),
            request,
            timeout_s=timeout_s,
            expected_incarnation_uid=expected_incarnation_uid,
        )

    async def harness_host_unary[T](
        self,
        destination: SandboxDestination,
        call: Callable[[harness_host_pb2_grpc.HarnessHostStub], Callable[..., Awaitable[T]]],
        request: Message,
        *,
        timeout_s: float | None = None,
        expected_incarnation_uid: str | None = None,
    ) -> T:
        return await self._unary(
            destination,
            lambda channel: call(harness_host_pb2_grpc.HarnessHostStub(channel)),
            request,
            target=self.host_target,
            timeout_s=timeout_s,
            expected_incarnation_uid=expected_incarnation_uid,
        )

    async def _unary[T](
        self,
        destination: SandboxDestination,
        bind_call: Callable[[grpc.aio.Channel], Callable[..., Awaitable[T]]],
        request: Message,
        *,
        target: str | None = None,
        timeout_s: float | None,
        expected_incarnation_uid: str | None,
    ) -> T:
        async with dial(
            target or self.control_target, channel_credentials=self.channel_credentials, server_name=self.server_name
        ) as channel:
            return await call_unary(
                bind_call(channel),
                request,
                timeout_s=timeout_s or self.request_timeout_s,
                metadata=self._metadata(destination, expected_incarnation_uid),
            )

    async def list_sessions(
        self, destination: SandboxDestination, *, expected_incarnation_uid: str | None = None
    ) -> list[harness_host_pb2.Session]:
        """Read live Session-host inventory through the Runtime gateway, fenced to this Sandbox identity."""
        async with dial(
            self.host_target, channel_credentials=self.channel_credentials, server_name=self.server_name
        ) as channel:
            host: harness_host_pb2_grpc.HarnessHostStub = harness_host_pb2_grpc.HarnessHostStub(channel)
            request = harness_host_pb2.ListSessionsRequest()

            async def checked_call(
                _request: Message,
                *,
                metadata: grpc.aio.Metadata,
                timeout: float,  # noqa: ASYNC109 - gRPC callback option supplied by call_unary.
            ) -> harness_host_pb2.ListSessionsResponse:
                call = host.ListSessions(request, metadata=metadata, timeout=timeout)
                headers = await call.initial_metadata()
                version = [value for key, value in headers if key == "x-agentplane-harness-host-session-version"]
                if version != ["1"]:
                    if await call.code() != grpc.StatusCode.OK:
                        return await call
                    raise ServiceError(
                        grpc.StatusCode.FAILED_PRECONDITION,
                        "HarnessHost ListSessions returned an unsupported session version",
                    )
                return await call

            response = await call_unary(
                checked_call,
                request,
                timeout_s=self.request_timeout_s,
                metadata=self._metadata(destination, expected_incarnation_uid),
            )
        return list(response.sessions)


class EnvironmentRunner:
    """One Sandbox's runner, reached through the shared Environments Service."""

    def __init__(
        self,
        control: EnvironmentControlClient,
        destination: SandboxDestination,
        *,
        host_control: EnvironmentControlClient | None = None,
    ) -> None:
        self.control = control
        self.destination = destination
        self.host_control = host_control

    async def list_sessions(self, *, expected_incarnation_uid: str | None = None) -> list[harness_host_pb2.Session]:
        control = self.control if self.host_control is None else self.host_control
        return await control.list_sessions(self.destination, expected_incarnation_uid=expected_incarnation_uid)

    async def status(self, *, expected_incarnation_uid: str | None = None) -> session_pb2.GetStatusResponse:
        return await self.control.runner_unary(
            self.destination,
            lambda stub: stub.GetStatus,
            session_pb2.GetStatusRequest(),
            expected_incarnation_uid=expected_incarnation_uid,
        )
