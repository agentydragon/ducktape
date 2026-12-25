"""Launch and own the built Go egress proxy for the black-box tests."""

from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator
from contextlib import ExitStack, asynccontextmanager
from dataclasses import dataclass
from pathlib import Path
from uuid import uuid4

import grpc
from google.protobuf.json_format import MessageToJson
from python.runfiles import Runfiles

from agentplane.egress.config_pb2 import Settings
from agentplane.egress.settings import CONFIG_FILE_ENV, DATABASE_URL_ENV
from agentplane.testing.go_process import GoProcess, GrpcHealth, go_process
from agentplane.testing.postgres_url import go_postgres_url
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from util.net import Listener, listen_tcp

_PROXY = Runfiles.CreateOrRaise().root() / "ducktape/agentplane/egress/cmd/egress-proxy_/egress-proxy"
_GRACE_SECONDS = 55


@dataclass
class GoReplica:
    proxy_listener: Listener
    process: GoProcess
    admin_listener: Listener


@asynccontextmanager
async def go_replica(
    settings: Settings, *, database_url: str, directory: Path, tunnel_rules: bool = False
) -> AsyncIterator[GoReplica]:
    """The Go proxy on static `settings` and a separate history-database Secret input.

    The database URL stays out of the file and reaches the process through its explicit runtime environment input.
    """
    database_url = go_postgres_url(database_url)
    with ExitStack() as listeners:
        proxy_listener = listeners.enter_context(listen_tcp())
        admin_listener = listeners.enter_context(listen_tcp())
        config = directory / f"go-replica-{proxy_listener.port}.yaml"
        config.touch(mode=0o600)
        replica = Settings()
        replica.CopyFrom(settings)
        if tunnel_rules:
            replica.tls_passthrough_targets.append(f"localhost:{admin_listener.port}")
        replica.forward.listen_address = f"fd:{proxy_listener.socket.fileno()}"
        replica.admin_listen_address = f"fd:{admin_listener.socket.fileno()}"
        config.write_text(MessageToJson(replica, preserving_proto_field_name=True))
        # Every forward listener serves TLS under one SPIFFE trust root.
        root_certificates = await asyncio.to_thread(Path(replica.forward.spiffe.ca_file).read_bytes)
        health_credentials = grpc.ssl_channel_credentials(root_certificates=root_certificates)
        async with go_process(
            _PROXY,
            env={CONFIG_FILE_ENV: str(config), DATABASE_URL_ENV: database_url},
            stderr=undeclared_outputs_dir() / f"egress-proxy-{uuid4().hex}.log",
            readiness=GrpcHealth(port=admin_listener.port, credentials=health_credentials),
            pass_fds=(proxy_listener.socket.fileno(), admin_listener.socket.fileno()),
            grace_s=_GRACE_SECONDS,
        ) as process:
            # The child inherited the listeners and has reported ready. Release the parent copies
            # before yielding so a later replica can safely reuse the descriptor numbers.
            listeners.close()
            yield GoReplica(proxy_listener, process, admin_listener)
