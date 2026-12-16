"""Runtime's end-to-end History ingress endpoint, reached through a local CONNECT passthrough."""

from __future__ import annotations

from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from ssl import SSLContext

from agentplane.env import config_pb2
from agentplane.net.peertls.config import HISTORY_SERVICE_URI
from agentplane.testing.connect_proxy import loopback_connect

# The generated protocol stubs' own stub chain, which the mypy aspect resolves for direct deps only.
# gazelle:include_dep @pypi//protobuf


@asynccontextmanager
async def history_ingress(target: str, *, proxy_tls: SSLContext | None = None) -> AsyncIterator[config_pb2.Endpoint]:
    """The Runtime `Endpoint` of the History ingress at `target`.

    Its SVID connection goes through a local proxy that forwards one exact CONNECT authority to
    History and leaves TLS end to end.
    """
    _, port = target.rsplit(":", 1)
    async with loopback_connect(target, port=int(port), proxy_tls=proxy_tls) as proxy_address:
        yield config_pb2.Endpoint(
            target=target, svid=config_pb2.SVIDEndpoint(server_uri=HISTORY_SERVICE_URI, proxy_address=proxy_address)
        )
