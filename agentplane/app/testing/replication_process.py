"""Real Go app processes and an external HTTP gate holding what History tells a browser past a cursor."""

import asyncio
import json
import logging
import os
import socket
import ssl
import time
from collections.abc import AsyncIterator, Awaitable, Callable, Iterator
from contextlib import AsyncExitStack, ExitStack, asynccontextmanager, contextmanager, nullcontext
from dataclasses import dataclass, field
from enum import StrEnum
from pathlib import Path
from tempfile import TemporaryDirectory
from typing import cast
from urllib.parse import parse_qs
from uuid import uuid4

import httpx
import uvicorn
import yaml
from google.protobuf.duration_pb2 import Duration
from google.protobuf.json_format import MessageToDict
from google.protobuf.message import Message
from playwright.async_api import Page
from python.runfiles import Runfiles
from starlette.middleware.base import BaseHTTPMiddleware
from starlette.requests import Request
from starlette.responses import JSONResponse, Response
from starlette.routing import Route
from starlette.types import Receive, Scope, Send

from agentplane.app import config_pb2
from agentplane.app.oidc import OIDCSecretInputs
from agentplane.app.testing.browser_certificate import BrowserCertificate, browser_certificate
from agentplane.app.testing.connect import procedure
from agentplane.app.testing.model_test_data import TEST_REASONING_EFFORTS
from agentplane.app.testing.peer_tls import app_peer_tls
from agentplane.controlplane.environments.testing.environment_service_process import (
    EnvironmentServiceProcess,
    run_environment_service,
)
from agentplane.history_service.api import history_service_pb2
from agentplane.history_service.testing.go_service import GoHistoryService
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this module's config_pb2
from agentplane.net.peertls.config import (
    APP_URI,
    EGRESS_PROXY_URI,
    HISTORY_SERVICE_URI,
    POLICY_CONTROLLER_URI,
    SANDBOX_CONTROLLER_URI,
    SESSION_DISPATCHER_URI,
)
from agentplane.policy.testing.policy_controller_process import PolicyController
from agentplane.testing.go_process import GoProcess, HttpReadiness, go_process
from agentplane.testing.postgres_url import go_postgres_url
from agentplane.testing.tls import CertificateAuthority
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.asgi import serve_app_in_loop
from testing.mock_oidc import SigningKey, build_mock_oidc_app
from util.net import Listener, listen_tcp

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


@dataclass
class AppProcess:
    url: str
    process: GoProcess
    cookies: httpx.Cookies = field(default_factory=httpx.Cookies)
    gate: ReplayGate | None = None
    public_url: str | None = None
    login_ca: ssl.SSLContext | None = None
    oidc_issuer: str | None = None
    operator_id_token: str | None = None

    async def replay_held(self) -> ReplayHeld:
        assert self.gate is not None
        return await self.gate.observations.get()

    def release_replay(self) -> None:
        assert self.gate is not None
        self.gate.send(ReplayAction.RELEASE)

    def disconnect_replay(self) -> None:
        assert self.gate is not None
        self.gate.send(ReplayAction.DISCONNECT)

    async def authenticate(self) -> None:
        assert self.public_url is not None
        assert self.login_ca is not None
        trace_id = uuid4().hex
        trace_path = undeclared_outputs_dir() / f"auth-login-{trace_id}.jsonl"

        def record(phase: str, request: httpx.Request, status: int | None = None) -> None:
            # Paths identify the redirect hop without retaining codes, states, or cookies.
            entry = {
                "time_ns": time.time_ns(),
                "phase": phase,
                "method": request.method,
                "host": request.url.host,
                "port": request.url.port,
                "path": request.url.path,
                "status": status,
            }
            with trace_path.open("a") as output:
                output.write(json.dumps(entry) + "\n")

        async def request_hook(request: httpx.Request) -> None:
            record("request", request)

        async def response_hook(response: httpx.Response) -> None:
            record("response_headers", response.request, response.status_code)

        async with httpx.AsyncClient(
            verify=self.login_ca,
            # Not httpx's 5 s default: on a starved executor the app's session commit alone took 5.53 s and the
            # login completed 50 ms after the client gave up (agentplane/app/debug/thread_browser_ci/).
            timeout=30,
            follow_redirects=True,
            headers={"X-Agentplane-Auth-Trace": trace_id},
            event_hooks={"request": [request_hook], "response": [response_hook]},
        ) as login:
            try:
                await login.get(self.public_url + "/auth/login")
                response = await login.get(self.public_url + "/auth/me")
                response.raise_for_status()
                assert response.json()["username"] == "test-operator", response.text
                self.cookies = login.cookies
            except Exception:
                with trace_path.open("a") as output:
                    output.write(json.dumps({"time_ns": time.time_ns(), "phase": "failed"}) + "\n")
                raise

    async def login(self, page: Page) -> None:
        """Install the cookie obtained through the real OIDC authorization-code exchange."""
        await self.authenticate()
        assert self.public_url is not None
        for cookie in self.cookies.jar:
            assert cookie.value is not None
            await page.context.add_cookies(
                [
                    {
                        "name": cookie.name,
                        "value": cookie.value,
                        "url": self.public_url,
                        "secure": cookie.secure,
                        "httpOnly": True,
                        "sameSite": "Lax",
                    }
                ]
            )


@dataclass
class OIDCProviderOptions:
    """Optional signed mock-provider behavior for app federation integration tests."""

    authentik_compatible: bool = False
    exchange_token_audience: str | None = None
    expected_exchange_client_id: str | None = None
    reject_refresh: bool = False
    refresh_tokens: list[str] = field(default_factory=list)
    issued_refresh_tokens: list[str] = field(default_factory=list)
    client_assertions: list[str] = field(default_factory=list)


def fixture_config() -> dict[str, object]:
    unused = "http://127.0.0.1:1"
    return {
        "database_pool": {"max_open": 16, "max_idle": 8},
        "models": {
            "models": [
                {
                    "model": name,
                    "display_name": "Test " + name.removeprefix("test-").replace("-", " ").title(),
                    "reasoning_efforts": list(TEST_REASONING_EFFORTS),
                }
                for name in (
                    "test-model-before",
                    "test-model-after",
                    "test-model",
                    "test-claude-model",
                    "test-codex-model",
                )
            ],
            "harnesses": {
                harness: [
                    "test-model-before",
                    "test-model-after",
                    "test-model",
                    "test-claude-model",
                    "test-codex-model",
                ]
                for harness in ("HARNESS_CLAUDE", "HARNESS_CODEX")
            },
        },
        "session_dispatcher_target": "127.0.0.1:1",
        "history_service_target": "127.0.0.1:1",
        "policy_service_target": "127.0.0.1:1",
        "egress_admin_url": unused,
        "connection_service_url": unused,
        "action_federation": {
            "direct": {},
            "service_url": unused,
            "login_jwks_uri": unused + "/jwks",
            "login_profile": "TOKEN_PROFILE_DEX",
            "target": {
                "issuer": unused,
                "audience": "test-agentplane",
                "jwks_uri": unused + "/jwks",
                "profile": "TOKEN_PROFILE_DEX",
            },
            "scope": "test-agentplane",
        },
    }


def _unused_peer_tls(directory: Path, server_uri: str) -> peertls_config_pb2.ClientTLS:
    """App SVID TLS toward `server_uri`, for peers the tests never call."""
    return app_peer_tls(directory / server_uri.rsplit("/", 1)[-1], server_uri).client


def _unused_peers(directory: Path) -> dict[str, object]:
    """App SVID transport for every peer fixture_config names, plus an unreachable EnvironmentService."""
    return {
        "session_dispatcher_tls": _message_dict(_unused_peer_tls(directory, SESSION_DISPATCHER_URI)),
        "history_service_tls": _message_dict(_unused_peer_tls(directory, HISTORY_SERVICE_URI)),
        "policy_service_tls": _message_dict(_unused_peer_tls(directory, POLICY_CONTROLLER_URI)),
        "egress_admin_tls": _message_dict(_unused_peer_tls(directory, EGRESS_PROXY_URI)),
        "environment_service": _message_dict(
            config_pb2.EnvironmentServicePeer(
                target="127.0.0.1:1",
                request_timeout=Duration(seconds=10),
                tls=_unused_peer_tls(directory, SANDBOX_CONTROLLER_URI),
            )
        ),
    }


def _message_dict(message: Message) -> dict[str, object]:
    return MessageToDict(message, preserving_proto_field_name=True)


@asynccontextmanager
async def spawn_go_app(
    config: dict[str, object],
    *,
    oidc: config_pb2.Oidc | None = None,
    oidc_secrets: OIDCSecretInputs | None = None,
    env: dict[str, str] | None = None,
    listener: Listener | None = None,
) -> AsyncIterator[AppProcess]:
    with (
        nullcontext(listener) if listener is not None else listen_tcp() as endpoint,
        TemporaryDirectory(prefix="go-app-") as directory,
    ):
        configured = fixture_config() | _unused_peers(Path(directory)) | config
        database_url = go_postgres_url(str(configured.pop("database_url")))
        url = f"http://{endpoint.host}:{endpoint.port}"
        listener_fd = endpoint.socket.fileno()
        configured["listen_address"] = f"fd:{listener_fd}"
        if oidc is not None:
            configured.setdefault("oidc", _message_dict(oidc))
        config_file = Path(directory) / "config.yaml"
        config_file.write_text(yaml.safe_dump(configured, sort_keys=False))
        process_env = {key: value for key, value in os.environ.items() if not key.startswith("AGENTPLANE_")}
        process_env.update({"AGENTPLANE_CONFIG_FILE": str(config_file), "AGENTPLANE_DATABASE_URL": database_url})
        if oidc_secrets is not None:
            process_env.update(
                {
                    "AGENTPLANE_OIDC_CLIENT_ID": oidc_secrets.client_id,
                    "AGENTPLANE_OIDC_CLIENT_SECRET": oidc_secrets.client_secret,
                    "AGENTPLANE_OIDC_SESSION_SECRET": oidc_secrets.session_secret,
                }
            )
        process_env.update(env or {})
        async with go_process(
            Runfiles.CreateOrRaise().root() / "ducktape/agentplane/app/cmd/agentplane-app_/agentplane-app",
            env=process_env,
            stderr=undeclared_outputs_dir() / f"go-app-{uuid4().hex}.log",
            readiness=HttpReadiness(url=url + "/readyz"),
            grace_s=10,
            pass_fds=(listener_fd,),
        ) as process:
            yield AppProcess(url, process)


class ReadyServer(uvicorn.Server):
    def __init__(self, config: uvicorn.Config) -> None:
        super().__init__(config)
        self.ready = asyncio.Event()

    async def startup(self, sockets: list[socket.socket] | None = None) -> None:
        await super().startup(sockets)
        assert self.started
        self.ready.set()


@asynccontextmanager
async def oidc_provider(
    directory: Path, *, client_id: str = "test-agentplane", options: OIDCProviderOptions | None = None
) -> AsyncIterator[tuple[str, Path, str]]:
    provider_options = options or OIDCProviderOptions()
    # RSA key generation takes seconds on a loaded executor; other in-loop servers keep serving meanwhile.
    certificate = await asyncio.to_thread(browser_certificate, directory)
    certificate.port_reservation.close()
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        issuer_path = "/application/o/agentplane/" if provider_options.authentik_compatible else ""
        url = f"https://127.0.0.1:{listener.getsockname()[1]}{issuer_path}"
        signing_key = await asyncio.to_thread(SigningKey)
        subject = "test-operator"
        app = build_mock_oidc_app(
            issuer_url=url,
            signing_key=signing_key,
            subject=subject,
            extra_id_token_claims={"preferred_username": subject},
            authentik_compatible=provider_options.authentik_compatible,
            exchange_token_audience=provider_options.exchange_token_audience,
            expected_exchange_client_id=provider_options.expected_exchange_client_id,
            on_client_assertion=provider_options.client_assertions.append,
        )
        provider_trace = undeclared_outputs_dir() / f"oidc-provider-{uuid4().hex}.jsonl"

        async def trace_provider(request: Request, call_next: Callable[[Request], Awaitable[Response]]) -> Response:
            trace_id = request.headers.get("X-Agentplane-Auth-Trace")
            path = request.url.path
            origin = {"host": request.url.hostname, "port": request.url.port}
            with provider_trace.open("a") as output:
                output.write(
                    json.dumps(
                        {"time_ns": time.time_ns(), "phase": "request", "trace_id": trace_id, "path": path, **origin}
                    )
                    + "\n"
                )
            try:
                response = await call_next(request)
                with provider_trace.open("a") as output:
                    output.write(
                        json.dumps(
                            {
                                "time_ns": time.time_ns(),
                                "phase": "response_headers",
                                "trace_id": trace_id,
                                "path": path,
                                **origin,
                                "status": response.status_code,
                            }
                        )
                        + "\n"
                    )
                return response
            except Exception:
                with provider_trace.open("a") as output:
                    output.write(
                        json.dumps(
                            {"time_ns": time.time_ns(), "phase": "failed", "trace_id": trace_id, "path": path, **origin}
                        )
                        + "\n"
                    )
                raise

        app.add_middleware(BaseHTTPMiddleware, dispatch=trace_provider)
        token_path = "/application/o/token/" if provider_options.authentik_compatible else "/token"
        token_route = next(route for route in app.routes if isinstance(route, Route) and route.path == token_path)
        issue_token = token_route.endpoint

        async def token(request: Request) -> Response:
            form = parse_qs((await request.body()).decode())
            grant_type = form.get("grant_type", ["authorization_code"])[0]
            if grant_type == "refresh_token":
                provider_options.refresh_tokens.append(form["refresh_token"][0])
                if provider_options.reject_refresh:
                    return JSONResponse({"error": "invalid_grant"}, status_code=400)
            response = cast(Response, await issue_token(request))
            if grant_type in {"authorization_code", "refresh_token"} and response.status_code == 200:
                refresh_token = json.loads(bytes(response.body)).get("refresh_token")
                if isinstance(refresh_token, str):
                    provider_options.issued_refresh_tokens.append(refresh_token)
            return response

        app.routes.remove(token_route)
        app.routes.insert(0, Route(token_path, token, methods=["POST"]))
        ca = certificate.directory / "certificate.pem"
        now = int(time.time())
        operator_id_token = signing_key.sign(
            {
                "iss": url,
                "aud": client_id,
                "azp": client_id,
                "sub": subject,
                "preferred_username": subject,
                "iat": now,
                "exp": now + 3600,
            }
        )
        server = ReadyServer(
            uvicorn.Config(
                app, log_level="warning", ssl_certfile=str(ca), ssl_keyfile=str(certificate.directory / "key.pem")
            )
        )
        task = asyncio.create_task(server.serve(sockets=[listener]))
        try:
            async with asyncio.timeout(10):
                await server.ready.wait()
            yield url, ca, operator_id_token
        finally:
            server.should_exit = True
            await task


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
        if path in (procedure("app", "ListThreadDrafts"), procedure("app", "WriteThreadDraft")):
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
    sandboxes: EnvironmentsAccess,
    gateway: GatewayAccess | None,
    environment_service: EnvironmentServiceProcess | None = None,
    browser_login: bool = False,
    replay_after: int | None = None,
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
                "kubeconfig": str(sandboxes.kubeconfig),
                "sandbox_namespace": sandboxes.namespace,
                "history_service_target": history.read_target,
                "history_service_tls": _message_dict(history.reader_tls),
            }
            if gateway is not None:
                environments = environment_service
                if environments is None:
                    environments = await backends.enter_async_context(
                        run_environment_service(
                            sandboxes.kubeconfig,
                            gateway.policy_controller,
                            caller_uri=APP_URI,
                            environment_runtime_ca=gateway.environment_runtime_ca,
                        )
                    )
                policy_service = gateway.policy_controller.peer(APP_URI)
                settings["policy_service_target"] = policy_service.target
                settings["policy_service_tls"] = _message_dict(policy_service.tls)
                settings["environment_service"] = _message_dict(
                    config_pb2.EnvironmentServicePeer(
                        target=environments.target,
                        request_timeout=Duration(seconds=20),
                        tls=environments.tls_for(APP_URI),
                    )
                )
                settings["session_dispatcher_target"] = gateway.target
                settings["session_dispatcher_tls"] = _message_dict(gateway.tls)
            oidc = config_pb2.Oidc(
                issuer=issuer,
                public_base_url=certificate.url if certificate is not None else f"http://127.0.0.1:{port}",
            )
            settings["oidc"] = _message_dict(oidc)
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
                app.gate = ReplayGate(replay_after) if replay_after is not None else None
                if browser_login or app.gate is not None:
                    async with (
                        httpx.AsyncClient(base_url=app.url, timeout=65) as upstream,
                        serve_app_in_loop(BrowserProxy(upstream, app.gate)) as proxy,
                    ):
                        app.url = proxy
                        yield app
                else:
                    yield app
