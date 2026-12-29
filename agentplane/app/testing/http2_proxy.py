"""TLS/HTTP2 browser ingress for concurrent History streams in acceptance tests."""

import asyncio
import ssl
from collections.abc import AsyncIterator
from contextlib import AsyncExitStack, ExitStack, asynccontextmanager
from dataclasses import dataclass
from uuid import uuid4

import httpx
from jinja2 import Template
from python.runfiles import Runfiles

from agentplane.app.testing.browser_certificate import BrowserCertificate
from agentplane.app.testing.frontend_readiness import wait_for_frontend
from testing.container_logs import LoggedContainer

# HTTPX loads its optional HTTP/2 transport lazily.
# gazelle:include_dep @pypi//h2


@dataclass(frozen=True)
class Ingress:
    url: str
    container: LoggedContainer

    async def drop_connections(self) -> None:
        """End every open connection, as a network drop does, while still accepting new ones.

        Browser offline emulation fails requests still waiting for a response, but not one
        already streaming, such as a live shape's SSE response.
        """
        exit_code, output = await asyncio.to_thread(self.container.exec, "nginx -c /test/nginx.conf -s reload")
        assert exit_code == 0, output


@dataclass(frozen=True)
class BrowserFrontend:
    static_upstream: str
    ingress_image: str


@asynccontextmanager
async def http2_proxy(
    upstream: str, certificate: BrowserCertificate, frontend: BrowserFrontend
) -> AsyncIterator[Ingress]:
    await wait_for_frontend(frontend.static_upstream)
    # Each case owns its TLS origin, App upstream and connection drops.
    log_id = f"{certificate.port}-{uuid4().hex}"
    async with AsyncExitStack() as stack:
        # Keep Docker start and stop off the event loop serving the mock OIDC provider and browser proxy.
        containers = ExitStack()
        stack.push_async_callback(asyncio.to_thread, containers.close)
        port = certificate.port
        template = (Runfiles.CreateOrRaise().root() / "ducktape/agentplane/app/testing/http2_proxy.conf.j2").read_text()
        (certificate.directory / "nginx.conf").write_text(
            Template(template).render(port=port, upstream=upstream, static_upstream=frontend.static_upstream) + "\n"
        )
        container = (
            LoggedContainer(frontend.ingress_image, test_name=f"conversation-http2-ingress-{log_id}")
            .with_kwargs(network_mode="host")
            .with_volume_mapping(str(certificate.directory), "/test", mode="ro")
            .with_command("nginx -c /test/nginx.conf -g 'daemon off;'")
        )
        url = f"https://127.0.0.1:{port}"
        context = ssl.create_default_context(cafile=str(certificate.directory / "certificate.pem"))
        certificate.port_reservation.close()
        await asyncio.to_thread(containers.enter_context, container)
        async with asyncio.timeout(30), httpx.AsyncClient(verify=context, http2=True, timeout=2) as client:
            while True:
                try:
                    response = await client.get(f"{url}/readyz")
                # A slow first answer is not a failed start: the 30 s budget decides that.
                except httpx.ConnectError, httpx.TimeoutException:
                    await asyncio.sleep(0.1)
                    continue
                response.raise_for_status()
                assert response.http_version == "HTTP/2"
                break
        yield Ingress(url, container)
