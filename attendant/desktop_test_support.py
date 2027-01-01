"""Interact with the Chrome settings page on the real remote desktop."""

from collections.abc import Iterator
from contextlib import contextmanager
from pathlib import Path

import httpx
from playwright.sync_api import Browser, Locator, Page, sync_playwright

from attendant import image_layout
from devinfra.oci.oci import load_oci_image
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.browser.launcher import CONTAINER_BASE_BROWSER_ARGS, chromium_executable
from testing.container_logs import LoggedContainer
from testing.ryuk import load_ryuk_image

OWNER_TOKEN = "synthetic-owner-token-for-browser-test"
OWNER_HEADERS = {"Authorization": f"Bearer {OWNER_TOKEN}"}
FETCH_TOKEN = "synthetic-fetch-token-for-browser-test"
FETCH_HEADERS = {"Authorization": f"Bearer {FETCH_TOKEN}"}


def attendant_container(config: Path, *, test_name: str, state_dir: str, extra_host: str) -> LoggedContainer:
    load_ryuk_image()
    config.chmod(0o755)
    (config / "owner.token").write_text(OWNER_TOKEN + "\n")
    (config / "fetch.token").write_text(FETCH_TOKEN)
    return (
        LoggedContainer(
            load_oci_image(image_layout.LAYOUT_RLOCATION),
            test_name=test_name,
            init=True,
            extra_hosts={"site.test": "host-gateway", extra_host: "host-gateway"},
            command=[
                "--host",
                "0.0.0.0",
                "--state-dir",
                state_dir,
                "--config",
                "/config/attendant.yaml",
                "--owner-token-file",
                "/config/owner.token",
                "--fetch-token-file",
                "/config/fetch.token",
                "--no-sandbox",
            ],
        )
        .with_volume_mapping(str(config), "/config", mode="ro")
        .with_exposed_ports(8080)
    )


def api_client(container: LoggedContainer) -> httpx.Client:
    host = f"{container.get_container_host_ip()}:{container.get_exposed_port(8080)}"
    return httpx.Client(base_url=f"http://{host}", timeout=10)


@contextmanager
def desktop_browser() -> Iterator[Browser]:
    with (
        sync_playwright() as playwright,
        playwright.chromium.launch(executable_path=chromium_executable(), args=CONTAINER_BASE_BROWSER_ARGS) as browser,
    ):
        yield browser


def connect(client: httpx.Client, desktop: Page) -> None:
    desktop.goto(str(client.base_url))
    desktop.locator('input[name="token"]').fill(OWNER_TOKEN)
    desktop.get_by_role("button", name="Connect", exact=True).click()


def allow_scripts(desktop: Page, name: str) -> Locator:
    permission = desktop.get_by_role("group", name=f"{name} script permission")
    permission.get_by_role("button", name="Open extension settings").click()
    viewer = desktop.get_by_role("region", name="Shared desktop")
    canvas = viewer.locator("canvas")
    canvas.wait_for()
    # Real Chrome settings on the pinned 1280x800 X display. noVNC scales
    # the framebuffer to the viewer. Wait for the gray toggle to render.
    try:
        desktop.wait_for_function(
            """() => {
              const canvas = document.querySelector("canvas");
              if (!canvas) return false;
              const ctx = canvas.getContext("2d");
              const [r, g, b] = ctx.getImageData(974, 646, 1, 1).data;
              return r > 60 && r < 180 && Math.abs(r-g) < 15 && Math.abs(g-b) < 15
                && ctx.getImageData(952, 646, 1, 1).data[0] > 230;
            }""",
            timeout=10000,
        )
    finally:
        canvas.screenshot(path=undeclared_outputs_dir() / f"{name}-extension.png")
    box = canvas.bounding_box()
    assert box is not None
    canvas.click(position={"x": box["width"] * 980 / 1280, "y": box["height"] * 646 / 800})
    return viewer
