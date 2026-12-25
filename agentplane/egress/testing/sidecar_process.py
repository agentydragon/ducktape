"""Launch and own the built Go egress sidecar in Python end-to-end tests."""

from __future__ import annotations

import ssl
from collections.abc import AsyncIterator, Mapping
from contextlib import ExitStack, asynccontextmanager
from dataclasses import dataclass
from pathlib import Path
from tempfile import TemporaryDirectory
from types import MappingProxyType
from uuid import uuid4

import protovalidate
import yaml
from google.protobuf.duration_pb2 import Duration
from google.protobuf.json_format import MessageToDict
from python.runfiles import Runfiles

from agentplane.egress.sidecar.config_pb2 import (
    PlatformRoute,
    PlatformRoutes,
    Proxy,
    ProxyAuth,
    ProxyTransport,
    RouteTransport,
    Settings,
    WorkloadRoute,
)
from agentplane.egress.sidecar_config import CONFIG_FILE_ENV, READINESS_PATH
from agentplane.net.peertls.config import EGRESS_PROXY_URI
from agentplane.testing.connect_proxy import loopback_connect
from agentplane.testing.go_process import HttpReadiness, go_process
from agentplane.testing.tls import CertificateAuthority, issue_workload_leaf, server_tls_context
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from util.net import Listener, listen_tcp

_BINARY = Runfiles.CreateOrRaise().root() / "ducktape/agentplane/egress/sidecar/cmd/egress-sidecar_/egress-sidecar"
_GRACE_SECONDS = 10


@dataclass(frozen=True)
class SidecarProcess:
    """Addresses of a running sidecar's listeners; they stay readable after it stops."""

    proxy_listener: Listener
    postgres_listener: Listener
    readiness_listener: Listener
    platform_route_listener: Listener


def sidecar_proxy(address: str, *, ca_file: Path, certificate: tuple[Path, Path]) -> Proxy:
    """Configure the sidecar's mTLS hop to a test proxy with the caller's workload SVID."""
    cert_file, key_file = certificate
    return Proxy(
        address=address,
        transport=ProxyTransport(
            ca_file=str(ca_file), auth=ProxyAuth(cert_file=str(cert_file), key_file=str(key_file))
        ),
        connect_handshake_timeout=Duration(seconds=10),
        max_connect_refusal_body_bytes=64 * 1024,
    )


def _fd_address(listener: Listener) -> str:
    return f"fd:{listener.socket.fileno()}"


@asynccontextmanager
async def sidecar_process(
    *,
    proxy: Proxy,
    workload_routes: Mapping[str, WorkloadRoute] = MappingProxyType({}),
    platform_routes: Mapping[str, PlatformRoute] = MappingProxyType({}),
    postgres_listener_host: str = "127.0.0.1",
    extra_settings: Mapping[str, object] = MappingProxyType({}),
) -> AsyncIterator[SidecarProcess]:
    with ExitStack() as listeners, TemporaryDirectory(prefix="egress-sidecar-") as directory:
        sidecar = SidecarProcess(
            proxy_listener=listeners.enter_context(listen_tcp()),
            postgres_listener=listeners.enter_context(listen_tcp(postgres_listener_host)),
            readiness_listener=listeners.enter_context(listen_tcp()),
            platform_route_listener=listeners.enter_context(listen_tcp()),
        )
        settings = Settings(
            idle_timeout=Duration(seconds=120),
            read_header_timeout=Duration(seconds=30),
            proxy=proxy,
            workload_routes=workload_routes,
            platform_routes=PlatformRoutes(
                listen_address=_fd_address(sidecar.platform_route_listener), routes=platform_routes
            ),
            listen_address=_fd_address(sidecar.proxy_listener),
            postgres_listen_address=_fd_address(sidecar.postgres_listener),
            readiness_listen_address=_fd_address(sidecar.readiness_listener),
        )
        settings_path = Path(directory) / "settings.yaml"
        protovalidate.validate(settings)
        settings_values = MessageToDict(settings, preserving_proto_field_name=True)
        settings_values.update(extra_settings)
        settings_path.write_text(yaml.safe_dump(settings_values))
        readiness = sidecar.readiness_listener
        async with go_process(
            _BINARY,
            env={CONFIG_FILE_ENV: str(settings_path)},
            stderr=undeclared_outputs_dir() / f"egress-sidecar-{uuid4().hex}.log",
            readiness=HttpReadiness(url=f"http://{readiness.host}:{readiness.port}{READINESS_PATH}"),
            grace_s=_GRACE_SECONDS,
            pass_fds=[
                listener.socket.fileno()
                for listener in (
                    sidecar.proxy_listener,
                    sidecar.postgres_listener,
                    sidecar.readiness_listener,
                    sidecar.platform_route_listener,
                )
            ],
        ):
            # The child owns the inherited descriptors. Release the parent's copies so the
            # listeners stop accepting once the child exits.
            listeners.close()
            yield sidecar


@asynccontextmanager
async def workload_cli_origin(
    *, ca: CertificateAuthority, ca_file: Path, workload_uri: str, target: str, server_uri: str, service_prefix: str
) -> AsyncIterator[str]:
    """Serve one CLI gRPC route through the real sidecar and a loopback CONNECT proxy."""
    with TemporaryDirectory(prefix="workload-cli-") as directory:

        def leaf(name: str, uri: str) -> tuple[Path, Path]:
            path = Path(directory) / name
            path.mkdir()
            return issue_workload_leaf(ca, uri, path, dns_name="localhost")

        proxy_tls = server_tls_context(*leaf("proxy", EGRESS_PROXY_URI))
        proxy_tls.load_verify_locations(cafile=str(ca_file))
        proxy_tls.verify_mode = ssl.CERT_REQUIRED
        route = PlatformRoute(
            service_prefixes=[service_prefix],
            upstream=target,
            transport=RouteTransport(tls_connect=RouteTransport.TlsConnect(server_uri=server_uri)),
        )
        async with (
            loopback_connect(target, port=int(target.rsplit(":", 1)[1]), proxy_tls=proxy_tls) as address,
            sidecar_process(
                proxy=sidecar_proxy(address, ca_file=ca_file, certificate=leaf("workload", workload_uri)),
                platform_routes={"service": route},
            ) as sidecar,
        ):
            listener = sidecar.platform_route_listener
            yield f"http://{listener.host}:{listener.port}"
