"""Run the Go App and its test OIDC issuer with caller-supplied peer settings."""

import asyncio
import json
import os
import socket
import ssl
import time
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import asynccontextmanager, nullcontext
from dataclasses import dataclass, field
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

from agentplane.app import config_pb2
from agentplane.app.oidc import OIDCSecretInputs
from agentplane.app.testing.browser_certificate import browser_certificate
from agentplane.app.testing.model_test_data import TEST_REASONING_EFFORTS
from agentplane.app.testing.peer_tls import app_peer_tls
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this module's config_pb2
from agentplane.net.peertls.config import (
    EGRESS_PROXY_URI,
    ENVIRONMENT_CONTROLLER_URI,
    HISTORY_SERVICE_URI,
    POLICY_CONTROLLER_URI,
    SESSION_DISPATCHER_URI,
)
from agentplane.testing.go_process import GoProcess, HttpReadiness, go_process
from agentplane.testing.postgres_url import go_postgres_url
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.mock_oidc import SigningKey, build_mock_oidc_app
from util.net import Listener, listen_tcp

# gazelle:include_dep @pypi//protobuf


@dataclass
class AppProcess:
    url: str
    process: GoProcess
    cookies: httpx.Cookies = field(default_factory=httpx.Cookies)
    public_url: str | None = None
    login_ca: ssl.SSLContext | None = None
    oidc_issuer: str | None = None
    operator_id_token: str | None = None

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
        "session_dispatcher_request_timeout": "20s",
        "history_service_target": "127.0.0.1:1",
        "history_service_request_timeout": "20s",
        "system_status_timeout": "5s",
        "http_read_header_timeout": "10s",
        "egress_admin_request_timeout": "5s",
        "shutdown_drain_timeout": "5s",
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
        "session_dispatcher_tls": message_dict(_unused_peer_tls(directory, SESSION_DISPATCHER_URI)),
        "history_service_tls": message_dict(_unused_peer_tls(directory, HISTORY_SERVICE_URI)),
        "policy_service_tls": message_dict(_unused_peer_tls(directory, POLICY_CONTROLLER_URI)),
        "egress_admin_tls": message_dict(_unused_peer_tls(directory, EGRESS_PROXY_URI)),
        "environment_service": message_dict(
            config_pb2.EnvironmentServicePeer(
                target="127.0.0.1:1",
                request_timeout=Duration(seconds=10),
                tls=_unused_peer_tls(directory, ENVIRONMENT_CONTROLLER_URI),
            )
        ),
    }


def oidc_settings(*, issuer: str, public_base_url: str) -> config_pb2.Oidc:
    """The App's oidc section with staging's login lifetimes."""
    return config_pb2.Oidc(
        issuer=issuer,
        public_base_url=public_base_url,
        session_max=Duration(seconds=604800),
        session_idle=Duration(seconds=86400),
        session_activity_step=Duration(seconds=300),
        token_renew_before=Duration(seconds=30),
    )


def message_dict(message: Message) -> dict[str, object]:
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
            configured.setdefault("oidc", message_dict(oidc))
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
