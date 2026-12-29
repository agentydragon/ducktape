"""Connect the App to test peers and optionally gate History delivery in front of the browser."""

import asyncio
import json
import logging
import ssl
import time
from collections.abc import AsyncIterator, Callable, Iterator
from contextlib import AsyncExitStack, ExitStack, asynccontextmanager, contextmanager
from dataclasses import dataclass
from enum import StrEnum
from pathlib import Path
from tempfile import TemporaryDirectory
from uuid import uuid4

import httpx
from google.protobuf.duration_pb2 import Duration
from starlette.types import Receive, Scope, Send

from agentplane.app import config_pb2
from agentplane.app.oidc import OIDCSecretInputs
from agentplane.app.testing.browser_certificate import BrowserCertificate
from agentplane.app.testing.connect import procedure
from agentplane.app.testing.go_app import (
    AppProcess,
    OIDCProviderOptions,
    message_dict,
    oidc_provider,
    oidc_settings,
    spawn_go_app,
)
from agentplane.controlplane.environments.testing.environment_service_process import (
    EnvironmentServiceProcess,
    run_environment_service,
)
from agentplane.history_service.api import history_service_pb2
from agentplane.history_service.testing.go_service import GoHistoryService
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this module's config_pb2
from agentplane.net.peertls.config import APP_URI
from agentplane.policy.testing.policy_controller_process import PolicyController
from agentplane.testing.tls import CertificateAuthority
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.asgi import serve_app_in_loop
from util.net import listen_tcp

# gazelle:include_dep @pypi//protobuf


@dataclass(frozen=True)
class EnvironmentsAccess:
    kubeconfig: Path
    namespace: str


@dataclass(frozen=True)
class GatewayAccess:
    target: str
    policy_controller: PolicyController
    tls: peertls_config_pb2.ClientTLS
    environment_runtime_ca: CertificateAuthority | None = None


@dataclass(frozen=True)
class ReplayHeld:
    cursor: int


class ReplayAction(StrEnum):
    RELEASE = "release"
    DISCONNECT = "disconnect"


class ReplayGate:
    def __init__(self, after_cursor: int) -> None:
        self.after_cursor = after_cursor
        self.observations: asyncio.Queue[ReplayHeld] = asyncio.Queue()
        self.release: asyncio.Future[ReplayAction] | None = None
        # Reads wait out a disconnect: only a release lets them through.
        self.released = asyncio.Event()

    async def hold(self, cursor: int) -> ReplayAction:
        if self.release is None:
            self.release = asyncio.get_running_loop().create_future()
        if not self.release.done():
            self.observations.put_nowait(ReplayHeld(cursor))
        pending = self.release
        action = await asyncio.shield(pending)
        if action is ReplayAction.DISCONNECT and self.release is pending:
            self.release = None
        return action

    def send(self, action: ReplayAction) -> None:
        assert self.release is not None
        assert not self.release.done()
        self.release.set_result(action)
        if action is ReplayAction.RELEASE:
            self.released.set()


class BrowserProxy:
    """Forward real app HTTP bytes; hold History's frames and reads past the test's delivery fence."""

    def __init__(self, client: httpx.AsyncClient, gate: ReplayGate | None) -> None:
        self.client, self.gate = client, gate
        self.trace_path = undeclared_outputs_dir() / f"browser-proxy-{uuid4().hex}.jsonl"

    def _record(self, request_id: str, path: str, phase: str, status: int | None = None) -> None:
        with self.trace_path.open("a") as output:
            output.write(
                json.dumps(
                    {
                        "time_ns": time.time_ns(),
                        "request_id": request_id,
                        "path": path,
                        "phase": phase,
                        "status": status,
                    }
                )
                + "\n"
            )

    async def __call__(self, scope: Scope, receive: Receive, send: Send) -> None:
        assert scope["type"] == "http"
        path = scope["path"]
        request_id = uuid4().hex
        self._record(request_id, path, "received")
        if path == "/upstream/actions/agentplane.action_service.ActionService/WatchActionRequests":
            await send(
                {
                    "type": "http.response.start",
                    "status": 200,
                    "headers": [(b"content-type", b"application/connect+proto")],
                }
            )
            await send(
                {
                    "type": "http.response.body",
                    # Recorded binary Connect messages for an empty snapshot and caught_up.
                    "body": bytes.fromhex("00 00000002 0a00 00 00000002 1200"),
                    "more_body": True,
                }
            )
            while (await receive())["type"] != "http.disconnect":
                pass
            return
        body = bytearray()
        while True:
            message = await receive()
            if message["type"] == "http.disconnect":
                return
            body.extend(message.get("body", b""))
            if not message.get("more_body", False):
                break
        forwarding = asyncio.create_task(self._forward(scope, bytes(body), send, request_id))
        disconnected = asyncio.create_task(_disconnected(receive))
        try:
            done, _ = await asyncio.wait((forwarding, disconnected), return_when=asyncio.FIRST_COMPLETED)
            for finished in done:
                finished.result()
        finally:
            forwarding.cancel()
            disconnected.cancel()
            await asyncio.gather(forwarding, disconnected, return_exceptions=True)
            self._record(request_id, path, "finished")

    async def _forward(self, scope: Scope, body: bytes, send: Send, request_id: str) -> None:
        path = scope["path"]
        headers = [
            (key, value) for key, value in scope["headers"] if key not in (b"host", b"connection", b"accept-encoding")
        ]
        if path in (procedure("app", "ListDrafts"), procedure("app", "WriteDraft")):
            # Match a pending draft request to App's auth and session phases, even if the
            # browser closes before upstream headers arrive or a Dispatcher span finishes.
            headers.append((b"x-agentplane-auth-trace", request_id.encode("ascii")))
        query = scope["query_string"].decode()
        async with self.client.stream(
            scope["method"], path + ("?" + query if query else ""), headers=headers, content=bytes(body)
        ) as response:
            self._record(request_id, path, "upstream_headers", response.status_code)
            outgoing = [
                (key, value)
                for key, value in response.headers.raw
                if key.lower() not in (b"transfer-encoding", b"connection")
            ]
            streaming = response.headers.get("content-type", "").startswith(
                ("text/event-stream", "application/connect+json", "application/connect+proto")
            )
            selected = self.gate is not None and path == procedure("history", "FollowSession")
            read = (
                self.gate is not None
                and path == procedure("history", "ReadSessionEvents")
                and response.status_code == httpx.codes.OK
            )
            started = False
            if streaming and not selected:
                await send({"type": "http.response.start", "status": response.status_code, "headers": outgoing})
                started = True
            chunks = response.aiter_raw() if streaming else _whole_body(response)
            async for chunk in _envelopes(chunks) if selected else chunks:
                if selected:
                    assert self.gate is not None
                    cursor = _covered_through(chunk)
                    if cursor > self.gate.after_cursor and await self.gate.hold(cursor) is ReplayAction.DISCONNECT:
                        if not started:
                            await send({"type": "http.response.start", "status": 503, "headers": []})
                        await send({"type": "http.response.body", "body": b"", "more_body": False})
                        return
                if read:
                    assert self.gate is not None
                    # A read tells the browser nothing past the fence before the replay does.
                    if _read_through(chunk) > self.gate.after_cursor:
                        await self.gate.released.wait()
                if not started:
                    await send({"type": "http.response.start", "status": response.status_code, "headers": outgoing})
                    started = True
                await send({"type": "http.response.body", "body": chunk, "more_body": True})
            if not started:
                await send({"type": "http.response.start", "status": response.status_code, "headers": outgoing})
            await send({"type": "http.response.body", "body": b"", "more_body": False})


async def _envelopes(chunks: AsyncIterator[bytes]) -> AsyncIterator[bytes]:
    """Regroup a Connect stream's bytes into its enveloped messages: a flags byte, a 4-byte length, the message."""
    buffer = bytearray()
    async for chunk in chunks:
        buffer.extend(chunk)
        while len(buffer) >= 5 and len(buffer) >= 5 + (length := int.from_bytes(buffer[1:5])):
            yield bytes(buffer[: 5 + length])
            del buffer[: 5 + length]
    assert not buffer, f"Connect stream ended inside an envelope: {bytes(buffer[:5])!r}"


def _covered_through(envelope: bytes) -> int:
    """The cursor a FollowSession envelope brings the browser through; zero for the end of the stream."""
    end_of_stream = 0x02
    if envelope[0] & end_of_stream:
        return 0
    assert envelope[0] == 0, f"compressed FollowSession envelope: {envelope[:5]!r}"
    return history_service_pb2.FollowSessionResponse.FromString(envelope[5:]).through_cursor


def _read_through(body: bytes) -> int:
    """The last cursor a ReadSessionEvents page tells the browser of."""
    page = history_service_pb2.ReadSessionEventsResponse.FromString(body)
    return max((entry.cursor for entry in [*page.entries, *page.context.entries]), default=0)


async def _disconnected(receive: Receive) -> None:
    while (await receive())["type"] != "http.disconnect":
        pass


async def _whole_body(response: httpx.Response) -> AsyncIterator[bytes]:
    yield b"".join([chunk async for chunk in response.aiter_raw()])


@contextmanager
def _asyncio_debug_log(loop: asyncio.AbstractEventLoop, output: Path) -> Iterator[None]:
    """Run the loop in asyncio debug mode and keep its warnings, slow callbacks included, in `output`.

    The mock OIDC provider and browser proxy serve on this loop: a callback holding it for seconds surfaces
    as an app timeout, and debug mode names that callback and the task's creation site."""
    previous_debug, previous_slow = loop.get_debug(), loop.slow_callback_duration
    handler = logging.FileHandler(output, delay=True)
    handler.setLevel(logging.WARNING)
    asyncio_logger = logging.getLogger("asyncio")
    with ExitStack() as restore:
        loop.set_debug(True)
        loop.slow_callback_duration = 0.5
        restore.callback(setattr, loop, "slow_callback_duration", previous_slow)
        restore.callback(loop.set_debug, previous_debug)
        asyncio_logger.addHandler(handler)
        restore.callback(asyncio_logger.removeHandler, handler)
        restore.callback(handler.close)
        yield


@asynccontextmanager
async def app_process(
    database_url: str,
    history: GoHistoryService,
    *,
    environments: EnvironmentsAccess,
    gateway: GatewayAccess | None,
    environment_service: EnvironmentServiceProcess | None = None,
    browser_login: bool = False,
    replay_gate: ReplayGate | None = None,
    config: dict[str, object] | None = None,
    certificate: BrowserCertificate | None = None,
    oidc_provider_options: OIDCProviderOptions | None = None,
    config_for_oidc_issuer: Callable[[str], dict[str, object]] | None = None,
) -> AsyncIterator[AppProcess]:
    """Run the real App with an optional caller-owned Environments peer for its gateway."""
    if environment_service is not None and gateway is None:
        raise ValueError("Supplying an Environments peer requires a gateway")
    with (
        _asyncio_debug_log(asyncio.get_running_loop(), undeclared_outputs_dir() / f"asyncio-debug-{uuid4().hex}.log"),
        TemporaryDirectory(prefix="app-oidc-") as directory,
        listen_tcp() as listener,
    ):
        port = listener.port
        oidc_secrets = OIDCSecretInputs(
            client_id="test-agentplane", client_secret="test-secret", session_secret="test-session-secret"
        )
        async with (
            AsyncExitStack() as backends,
            oidc_provider(Path(directory) / "tls", client_id=oidc_secrets.client_id, options=oidc_provider_options) as (
                issuer,
                ca,
                operator_id_token,
            ),
        ):
            settings: dict[str, object] = {
                "database_url": database_url,
                "kubeconfig": str(environments.kubeconfig),
                "kubevirt_console_namespace": environments.namespace,
                "history_service_target": history.read_target,
                "history_service_tls": message_dict(history.reader_tls),
            }
            if gateway is not None:
                service = environment_service
                if service is None:
                    service = await backends.enter_async_context(
                        run_environment_service(
                            environments.kubeconfig,
                            gateway.policy_controller,
                            caller_uri=APP_URI,
                            environment_runtime_ca=gateway.environment_runtime_ca,
                        )
                    )
                policy_service = gateway.policy_controller.peer(APP_URI)
                settings["policy_service_target"] = policy_service.target
                settings["policy_service_tls"] = message_dict(policy_service.tls)
                settings["environment_service"] = message_dict(
                    config_pb2.EnvironmentServicePeer(
                        target=service.target, request_timeout=Duration(seconds=20), tls=service.tls_for(APP_URI)
                    )
                )
                settings["session_dispatcher_target"] = gateway.target
                settings["session_dispatcher_tls"] = message_dict(gateway.tls)
            oidc = oidc_settings(
                issuer=issuer,
                public_base_url=certificate.url if certificate is not None else f"http://127.0.0.1:{port}",
            )
            settings["oidc"] = message_dict(oidc)
            configured = settings.copy()

            def merge_overrides(overrides: dict[str, object]) -> None:
                oidc_override = overrides.get("oidc")
                if isinstance(oidc_override, dict):
                    configured_oidc = configured.get("oidc", {})
                    assert isinstance(configured_oidc, dict)
                    configured["oidc"] = {**configured_oidc, **oidc_override}
                configured.update({key: value for key, value in overrides.items() if key != "oidc"})

            if config_for_oidc_issuer is not None:
                merge_overrides(config_for_oidc_issuer(issuer))
            merge_overrides(config or {})
            async with spawn_go_app(
                configured, oidc=oidc, oidc_secrets=oidc_secrets, env={"SSL_CERT_FILE": str(ca)}, listener=listener
            ) as app:
                app.public_url = oidc.public_base_url
                app.login_ca = ssl.create_default_context(cafile=str(ca))
                app.oidc_issuer = issuer
                app.operator_id_token = operator_id_token
                if certificate is None:
                    await app.authenticate()
                else:
                    app.login_ca.load_verify_locations(cafile=str(certificate.directory / "certificate.pem"))
                if browser_login or replay_gate is not None:
                    async with (
                        httpx.AsyncClient(base_url=app.url, timeout=65) as upstream,
                        serve_app_in_loop(BrowserProxy(upstream, replay_gate)) as proxy,
                    ):
                        app.url = proxy
                        yield app
                else:
                    yield app
