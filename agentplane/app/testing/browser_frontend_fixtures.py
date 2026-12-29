"""Shard-local assets for the App's HTTP/2 browser ingress."""

from collections.abc import Iterator

import pytest

from agentplane.app.testing.http2_proxy import BrowserFrontend
from agentplane.frontend.serving.testing.image import LAYOUT_RLOCATION
from devinfra.oci.oci import load_oci_image
from testing.container_logs import LoggedContainer
from testing.ryuk import load_ryuk_image
from third_party.containers import nginx_unprivileged


@pytest.fixture(scope="session")
def browser_frontend() -> Iterator[BrowserFrontend]:
    """Only the static files and ingress image are common to every case in the shard."""
    load_ryuk_image()
    ingress_image = load_oci_image(nginx_unprivileged.LAYOUT_RLOCATION)
    static_image = load_oci_image(LAYOUT_RLOCATION)
    with LoggedContainer(static_image, test_name="conversation-static-frontend").with_exposed_ports(8080) as container:
        upstream = f"http://{container.get_container_host_ip()}:{container.get_exposed_port(8080)}"
        yield BrowserFrontend(upstream, ingress_image)
