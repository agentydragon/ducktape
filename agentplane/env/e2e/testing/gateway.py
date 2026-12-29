"""A direct test client for the Runner's public control listener in subprocess tests."""

from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import asynccontextmanager
from dataclasses import dataclass
from pathlib import Path
from typing import Any
from uuid import UUID

import grpc

from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.env import config_pb2
from agentplane.env.api import environment_runtime_pb2, environment_runtime_pb2_grpc
from agentplane.harness_host import harness_host_pb2, harness_host_pb2_grpc
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this module's config_pb2
from agentplane.proto import environment_runtime_state_pb2, identity_pb2
from agentplane.testing.tls import TEST_SERVER_DNS, CertificateAuthority, issue_workload_leaf, make_ca, write_ca

# The generated protocol stubs' own stub chain, which the mypy aspect resolves for direct deps only.
# gazelle:include_dep @pypi//protobuf


class _RunnerMetadataInterceptor(grpc.aio.UnaryUnaryClientInterceptor):
    def __init__(self, metadata: tuple[tuple[str, str], ...]) -> None:
        self._metadata = metadata

    async def intercept_unary_unary(
        self,
        continuation: Callable[[grpc.aio.ClientCallDetails, Any], Awaitable[Any]],
        call_details: grpc.aio.ClientCallDetails,
        request: Any,
    ) -> Any:
        details = grpc.aio.ClientCallDetails(
            call_details.method,
            call_details.timeout,
            grpc.aio.Metadata(*(tuple(call_details.metadata or ()) + self._metadata)),
            call_details.credentials,
            call_details.wait_for_ready,
        )
        return await continuation(details, request)


@asynccontextmanager
async def observe_incarnation(
    endpoint: config_pb2.EnvironmentRuntimeControl,
    environment_uid: str,
    incarnation_uid: str,
    credentials: grpc.ChannelCredentials,
) -> AsyncIterator[grpc.aio.UnaryStreamCall]:
    """Model the Controller's authenticated observation, independent of Gateway ownership."""
    if endpoint.security.HasField("insecure"):
        raise ValueError("the test Runner must present its Environment workload SVID")
    async with grpc.aio.secure_channel(
        endpoint.listen_address, credentials, options=(("grpc.ssl_target_name_override", TEST_SERVER_DNS),)
    ) as channel:
        watch = environment_runtime_pb2_grpc.EnvironmentRuntimeStub(channel).WatchState(
            environment_runtime_pb2.WatchStateRequest(
                environment_uid=environment_uid, incarnation_uid=incarnation_uid, observe_only=True
            )
        )
        try:
            yield watch
        finally:
            watch.cancel()


async def bind_incarnation(
    endpoint: config_pb2.EnvironmentRuntimeControl,
    environment_uid: str,
    incarnation_uid: str,
    credentials: grpc.ChannelCredentials,
) -> None:
    """Wait for the Runtime to accept its incarnation binding."""
    deadline = asyncio.get_running_loop().time() + 30
    while True:
        try:
            async with observe_incarnation(endpoint, environment_uid, incarnation_uid, credentials) as watch:
                response = await asyncio.wait_for(watch.read(), timeout=2)
                if (
                    not isinstance(response, environment_runtime_pb2.WatchStateResponse)
                    or not response.environment_runtime_boot_id
                ):
                    raise RuntimeError("Controller observation ended before binding the Runtime incarnation")
                return
        except grpc.aio.AioRpcError as error:
            if error.code() != grpc.StatusCode.UNAVAILABLE:
                raise
        except OSError, TimeoutError:
            pass
        remaining = deadline - asyncio.get_running_loop().time()
        if remaining <= 0:
            raise TimeoutError(f"Controller could not observe Runtime at {endpoint.listen_address}")
        await asyncio.sleep(min(0.1, remaining))


class ControlListener:
    """Observe Runner facts and call its RPCs as the test Gateway workload."""

    def __init__(
        self, client_credentials: grpc.ChannelCredentials, controller_credentials: grpc.ChannelCredentials
    ) -> None:
        self._client_credentials = client_credentials
        self._controller_credentials = controller_credentials
        self.connections = 0
        self.facts: list[environment_runtime_state_pb2.EnvironmentRuntimeFacts] = []
        self.facts_published = asyncio.Condition()
        self.incarnation_uid = "test-incarnation"
        self._runner: environment_runtime_pb2_grpc.EnvironmentRuntimeAsyncStub | None = None
        self._host: harness_host_pb2_grpc.HarnessHostStub | None = None
        self._channel: grpc.aio.Channel | None = None
        self._watch_channel: grpc.aio.Channel | None = None
        self._watch: grpc.aio.UnaryStreamCall | None = None
        self._watch_task: asyncio.Task[None] | None = None
        self._connected = asyncio.Condition()
        self._ready_connection = 0

    async def connect(self, endpoint: config_pb2.EnvironmentRuntimeControl, environment_uid: str) -> None:
        """Dial the Runner and establish its state watch, retrying until it is ready."""
        await self.disconnect()
        await bind_incarnation(endpoint, environment_uid, self.incarnation_uid, self._controller_credentials)
        deadline = asyncio.get_running_loop().time() + 30
        while True:
            channel = await self._new_channel(endpoint)
            watch: grpc.aio.UnaryStreamCall | None = None
            try:
                watch = environment_runtime_pb2_grpc.EnvironmentRuntimeStub(channel).WatchState(
                    environment_runtime_pb2.WatchStateRequest(
                        environment_uid=environment_uid, incarnation_uid=self.incarnation_uid
                    )
                )
                first = await asyncio.wait_for(watch.read(), timeout=2)
                if (
                    not isinstance(first, environment_runtime_pb2.WatchStateResponse)
                    or not first.environment_runtime_boot_id
                ):
                    raise RuntimeError("Runner WatchState ended before publishing its boot ID")
            except grpc.aio.AioRpcError, OSError, TimeoutError, RuntimeError:
                if watch is not None:
                    watch.cancel()
                await channel.close()
                remaining = deadline - asyncio.get_running_loop().time()
                if remaining <= 0:
                    raise TimeoutError(f"Runner at {endpoint.listen_address} did not publish WatchState")
                await asyncio.sleep(min(0.1, remaining))
                continue

            metadata = (
                ("agentplane-environment-uid", environment_uid),
                ("agentplane-incarnation-uid", self.incarnation_uid),
                ("agentplane-environment-runtime-boot-id", first.environment_runtime_boot_id),
            )
            fenced_channel = await self._new_channel(endpoint, metadata)
            self._channel = fenced_channel
            self._watch_channel = channel
            self._watch = watch
            self._runner = environment_runtime_pb2_grpc.EnvironmentRuntimeStub(fenced_channel)
            self._host = harness_host_pb2_grpc.HarnessHostStub(fenced_channel)
            self.connections += 1
            await self._record_facts(first.facts)
            self._ready_connection = self.connections
            self._watch_task = asyncio.create_task(self._read_facts(watch))
            async with self._connected:
                self._connected.notify_all()
            return

    async def _new_channel(
        self,
        endpoint: config_pb2.EnvironmentRuntimeControl,
        metadata: tuple[tuple[str, str], ...] = (),
        options: tuple[tuple[str, Any], ...] = (),
        credentials: grpc.ChannelCredentials | None = None,
    ) -> grpc.aio.Channel:
        interceptors = (_RunnerMetadataInterceptor(metadata),) if metadata else ()
        if endpoint.security.HasField("insecure"):
            raise ValueError("the test Runner must present its Environment workload SVID")
        return grpc.aio.secure_channel(
            endpoint.listen_address,
            self._client_credentials if credentials is None else credentials,
            options=(("grpc.ssl_target_name_override", TEST_SERVER_DNS), *options),
            interceptors=interceptors,
        )

    async def open_channel(
        self, endpoint: config_pb2.EnvironmentRuntimeControl, *, options: tuple[tuple[str, Any], ...] = ()
    ) -> grpc.aio.Channel:
        """Open a separately authenticated channel for other Runtime services."""
        return await self._new_channel(endpoint, options=options)

    async def disconnect(self) -> None:
        task, self._watch_task = self._watch_task, None
        watch, self._watch = self._watch, None
        channel, self._channel = self._channel, None
        watch_channel, self._watch_channel = self._watch_channel, None
        self._runner = None
        self._host = None
        if watch is not None:
            watch.cancel()
        if channel is not None and channel is not watch_channel:
            await channel.close()
        if watch_channel is not None:
            await watch_channel.close()
        if task is not None:
            task.cancel()
            await asyncio.gather(task, return_exceptions=True)
        async with self._connected:
            self._connected.notify_all()

    async def _read_facts(self, watch: grpc.aio.UnaryStreamCall) -> None:
        try:
            while True:
                response = await watch.read()
                if response is grpc.aio.EOF:
                    return
                if not isinstance(response, environment_runtime_pb2.WatchStateResponse):
                    raise TypeError("Runner WatchState returned an unexpected response")
                await self._record_facts(response.facts)
        except grpc.aio.AioRpcError:
            pass
        finally:
            async with self._connected:
                if self._watch is watch:
                    self._runner = None
                    self._host = None
                    self._connected.notify_all()

    async def _record_facts(self, facts: environment_runtime_state_pb2.EnvironmentRuntimeFacts) -> None:
        snapshot = environment_runtime_state_pb2.EnvironmentRuntimeFacts()
        snapshot.CopyFrom(facts)
        async with self.facts_published:
            self.facts.append(snapshot)
            self.facts_published.notify_all()

    async def wait_ready(self, connections: int) -> None:
        """Wait until the Runner has published facts after accepting its latest state watch."""
        async with asyncio.timeout(30), self._connected:
            await self._connected.wait_for(
                lambda: (
                    self.connections >= connections
                    and self._runner is not None
                    and self._ready_connection == self.connections
                )
            )

    async def wait_for_facts(self, expected: environment_runtime_state_pb2.EnvironmentRuntimeFacts) -> None:
        """Wait until a state update carries `expected` in every field except `idle_since`."""

        def carried(facts: environment_runtime_state_pb2.EnvironmentRuntimeFacts) -> bool:
            without_idle = environment_runtime_state_pb2.EnvironmentRuntimeFacts()
            without_idle.CopyFrom(facts)
            without_idle.ClearField("idle_since")
            return without_idle == expected

        async with asyncio.timeout(30), self.facts_published:
            await self.facts_published.wait_for(lambda: any(carried(facts) for facts in self.facts))

    async def wait_for_idleness(self, *, idle: bool) -> None:
        """Wait until the newest state update says that the Environment is idle or busy."""
        async with asyncio.timeout(30), self.facts_published:
            await self.facts_published.wait_for(
                lambda: bool(self.facts) and self.facts[-1].HasField("idle_since") == idle
            )

    async def runner(self) -> environment_runtime_pb2_grpc.EnvironmentRuntimeAsyncStub:
        """Return the Runner service stub after its WatchState is ready."""
        await self.wait_ready(1)
        assert self._runner is not None
        return self._runner

    async def host(self) -> harness_host_pb2_grpc.HarnessHostStub:
        """Return the Session host stub after its Runtime WatchState is ready."""
        await self.wait_ready(1)
        assert self._host is not None
        return self._host

    async def list_sessions(self) -> list[harness_host_pb2.Session]:
        host = await self.host()
        call = host.ListSessions(harness_host_pb2.ListSessionsRequest())
        headers = await call.initial_metadata()
        version = [value for key, value in headers if key == "x-agentplane-harness-host-session-version"]
        if version != ["1"]:
            raise RuntimeError("HarnessHost ListSessions returned an unsupported session version")
        return list((await call).sessions)


@dataclass
class Gateway:
    """A direct test Gateway with an Environment identity and the matching workload TLS trust root."""

    control: ControlListener
    target: str
    environment: EnvironmentCluster
    ca: CertificateAuthority
    execution_identity: identity_pb2.Identity
    runtime_tls: peertls_config_pb2.TLS

    @property
    def endpoint(self) -> config_pb2.EnvironmentRuntimeControl:
        return config_pb2.EnvironmentRuntimeControl(
            listen_address=self.target, security=peertls_config_pb2.Security(mtls=self.runtime_tls)
        )


@asynccontextmanager
async def serve_gateway(environment: EnvironmentCluster, directory: Path) -> AsyncIterator[Gateway]:
    """Prepare the test Gateway client and Runner listener with one Environment workload CA."""
    ca = make_ca("session-e2e-workloads")
    tls_directory = directory / "runner-control-tls"
    tls_directory.mkdir()
    ca_file, _ = write_ca(ca, tls_directory, "ca")
    runtime_cert, runtime_key = issue_workload_leaf(ca, environment.environment_runtime_identity_uri, tls_directory)
    runtime_tls = peertls_config_pb2.TLS(
        cert_file=str(runtime_cert), key_file=str(runtime_key), ca_file=str(ca_file), client_ca_file=str(ca_file)
    )
    gateway_directory = directory / "gateway-client-tls"
    gateway_directory.mkdir()
    gateway_cert, gateway_key = issue_workload_leaf(ca, "spiffe://agentplane/runtime-proxy", gateway_directory)
    credentials = grpc.ssl_channel_credentials(
        root_certificates=ca.cert_pem, private_key=gateway_key.read_bytes(), certificate_chain=gateway_cert.read_bytes()
    )
    address = _environment_loopback_address(environment.uid)
    target = f"{address}:9090"
    controller_directory = directory / "controller-client-tls"
    controller_directory.mkdir()
    controller_cert, controller_key = issue_workload_leaf(
        ca, "spiffe://agentplane/sandbox-controller", controller_directory
    )
    controller_credentials = grpc.ssl_channel_credentials(
        root_certificates=ca.cert_pem,
        private_key=controller_key.read_bytes(),
        certificate_chain=controller_cert.read_bytes(),
    )
    control = ControlListener(credentials, controller_credentials)
    try:
        yield Gateway(control, target, environment, ca, environment.execution_identity, runtime_tls)
    finally:
        await control.disconnect()


def _environment_loopback_address(uid: str) -> str:
    value = UUID(uid).int
    octets = (1 + ((value >> 8) % 126), 1 + ((value >> 16) % 254), 1 + ((value >> 24) % 254))
    return f"127.{octets[0]}.{octets[1]}.{octets[2]}"
