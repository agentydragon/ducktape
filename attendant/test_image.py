"""Exercise the shipped headed browsers, profile storage and tunnel with stock Playwright."""

from contextlib import suppress
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import httpx
import pytest
import pytest_bazel
from playwright.sync_api import Error as PlaywrightError, sync_playwright
from prometheus_client.parser import text_string_to_metric_families
from tenacity import retry, retry_if_exception_type, stop_after_delay, wait_fixed
from websockets.exceptions import InvalidStatus
from websockets.sync.client import connect

from attendant import image_layout
from devinfra.oci.oci import load_oci_image
from testing.container_logs import LoggedContainer
from testing.ryuk import load_ryuk_image
from testing.threaded_http import serve_http_in_thread

_TOKEN = "synthetic-owner-token-for-browser-test"
_HEADERS = {"Authorization": f"Bearer {_TOKEN}"}


class Site(BaseHTTPRequestHandler):
    def do_GET(self) -> None:
        if self.path == "/login":
            self.send_response(200)
            self.send_header("Set-Cookie", "session=alice; HttpOnly; Path=/; Max-Age=3600")
        elif self.path == "/private" and self.headers.get("Cookie") != "session=alice":
            self.send_response(401)
        else:
            self.send_response(200)
        self.send_header("Content-Type", "text/html")
        self.end_headers()
        self.wfile.write(b"<!doctype html><title>fixture</title>")

    def log_message(self, format: str, *args: object) -> None:
        pass


@retry(
    stop=stop_after_delay(30),
    wait=wait_fixed(0.2),
    retry=retry_if_exception_type((AssertionError, httpx.TransportError)),
    reraise=True,
)
def _ready(client: httpx.Client, *, restarts: int = 0) -> None:
    assert client.get("/healthz").status_code == 200
    assert _value(client, "browser_restarts_total") == restarts
    assert client.get("/profiles", headers=_HEADERS).json() == {
        "primary": {"ready": True, "attached": False},
        "alternate": {"ready": True, "attached": False},
    }


def _value(client: httpx.Client, name: str, **labels: str) -> float:
    body = client.get("/metrics").text
    assert _TOKEN not in body
    assert "unconfigured" not in body
    return next(
        sample.value
        for family in text_string_to_metric_families(body)
        for sample in family.samples
        if sample.name == f"attendant_{name}" and sample.labels == {"profile": "primary", **labels}
    )


def _denied(url: str, headers: dict[str, str], status: int) -> None:
    with pytest.raises(InvalidStatus) as exc, connect(url, additional_headers=headers, proxy=None):
        pytest.fail("unexpected CDP access")
    assert exc.value.response.status_code == status


@retry(stop=stop_after_delay(10), wait=wait_fixed(0.2), retry=retry_if_exception_type(AssertionError), reraise=True)
def _sampled(client: httpx.Client) -> None:
    for metric in ("browser_up", "tabs", "browser_rss_bytes", "browser_cpu_seconds_total", "browser_uptime_seconds"):
        assert _value(client, metric) > 0


def test_persistent_profiles() -> None:
    load_ryuk_image()
    image = load_oci_image(image_layout.LAYOUT_RLOCATION)
    with (
        serve_http_in_thread(ThreadingHTTPServer(("0.0.0.0", 0), Site)) as site,
        LoggedContainer(
            image,
            test_name="attendant",
            init=True,
            extra_hosts={"site.test": "host-gateway"},
            command=[
                "--host",
                "0.0.0.0",
                "--state-dir",
                "/tmp/profiles",
                "--profile",
                "primary",
                "--profile",
                "alternate",
                "--no-sandbox",
            ],
        )
        .with_env("ATTENDANT_OWNER_TOKEN", _TOKEN)
        .with_exposed_ports(8080) as container,
        sync_playwright() as playwright,
    ):
        origin = f"http://site.test:{site.server_port}"
        host = f"{container.get_container_host_ip()}:{container.get_exposed_port(8080)}"
        base = f"ws://{host}/profiles"
        url = f"{base}/primary/cdp"
        attach = playwright.chromium.connect_over_cdp
        with httpx.Client(base_url=f"http://{host}", timeout=2) as client:
            _ready(client)
            assert client.get("/profiles").status_code == 401
            _denied(url, {}, 401)
            _denied(url, {"Authorization": "Bearer wrong"}, 403)
            _denied(f"{base}/unconfigured/cdp", _HEADERS, 404)
            with attach(url, headers=_HEADERS) as browser:
                _denied(url, _HEADERS, 409)
                page = browser.contexts[0].new_page()
                page.goto(origin + "/login")
                page.evaluate("localStorage.setItem('owner', 'alice')")
                assert page.evaluate("async () => (await fetch('/private')).status") == 200
                assert _value(client, "cdp_connections") == 1
                for direction in ("to_browser", "from_browser"):
                    assert _value(client, "cdp_bytes_total", direction=direction) > 0
            _ready(client)
            with attach(f"{base}/alternate/cdp", headers=_HEADERS) as alternate:
                other = alternate.contexts[0].new_page()
                other.goto(origin)
                assert other.evaluate("localStorage.getItem('owner')") is None
                assert other.evaluate("async () => (await fetch('/private')).status") == 401
                with attach(url, headers=_HEADERS) as browser:
                    assert any(p.url == origin + "/login" for p in browser.contexts[0].pages)
                    with suppress(PlaywrightError):
                        browser.new_browser_cdp_session().send("Browser.close")
                assert other.title() == "fixture"
            _ready(client, restarts=1)
            assert _value(client, "browser_startup_seconds_count") == 2
            assert _value(client, "cdp_attempts_total", outcome="403") == 1
            assert _value(client, "cdp_connections") == 0
            container.get_wrapped_container().restart(timeout=15)
            host = f"{container.get_container_host_ip()}:{container.get_exposed_port(8080)}"
            with httpx.Client(base_url=f"http://{host}", timeout=2) as restarted:
                _ready(restarted)
                with attach(f"ws://{host}/profiles/primary/cdp", headers=_HEADERS) as browser:
                    page = browser.contexts[0].new_page()
                    page.goto(origin)
                    assert page.evaluate("localStorage.getItem('owner')") == "alice"
                    assert page.evaluate("async () => (await fetch('/private')).status") == 200
                    _sampled(restarted)


if __name__ == "__main__":
    pytest_bazel.main()
