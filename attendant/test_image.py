"""Exercise the shipped headed browsers, profile storage and tunnel with stock Playwright."""

import json
from contextlib import suppress
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from threading import Event

import httpx
import pytest
import pytest_bazel
from playwright.sync_api import BrowserContext, Error as PlaywrightError, Page, sync_playwright
from prometheus_client.parser import text_string_to_metric_families
from python.runfiles import Runfiles
from tenacity import retry, retry_if_exception_type, stop_after_delay, wait_fixed
from websockets.exceptions import InvalidStatus
from websockets.sync.client import connect

from attendant import image_layout
from devinfra.oci.oci import load_oci_image
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.container_logs import LoggedContainer
from testing.ryuk import load_ryuk_image
from testing.threaded_http import serve_http_in_thread

_TOKEN = "synthetic-owner-token-for-browser-test"
_HEADERS = {"Authorization": f"Bearer {_TOKEN}"}
_EVALUATION_TOKEN = "synthetic-evaluation-token-for-browser-test"
_EVALUATOR = {"Authorization": f"Bearer {_EVALUATION_TOKEN}"}
_FETCH_TOKEN = "synthetic-fetch-token-for-browser-test"
_FETCH = {"Authorization": f"Bearer {_FETCH_TOKEN}"}
_ITEMS = "/proxy/example/items"


_APP = b"""<!doctype html><title>fixture</title><script>
const client = Object.assign(new EventTarget(), {
  verificationRequired: false,
  apiBase: location.origin,
  fetch(request) {
    request.headers.set("X-Client", "fixture");
    return window.fetch(request);
  }
});
window.application = {getClient: async signal => {
  signal.addEventListener("abort", () => localStorage.setItem("retired", "yes"));
  return client;
}};
</script>"""


def _config(directory: Path, port: int) -> str:
    origin = f"http://site.test:{port}"
    directory.chmod(0o755)
    example = Path(str(Runfiles.CreateOrRaise().root() / "ducktape/attendant/example.js"))
    (directory / "provider.js").write_bytes(example.read_bytes())
    (directory / "owner.token").write_text(_TOKEN + "\n")
    (directory / "evaluation.token").write_text(_EVALUATION_TOKEN)
    (directory / "fetch.token").write_text(_FETCH_TOKEN)
    (directory / "attendant.yaml").write_text(f"""\
profiles:
  primary: {{}}
  alternate: {{}}
providers:
  site:
    url: {origin}/app
    login_url: {origin}/signin
    api_base: {origin}
    module: provider.js
connections:
  example: {{profile: primary, provider: site}}
""")
    return str(directory)


_EVALUATE = "/connections/example/evaluate"
_CALL = {"function": "async ({ path }) => (await attendant.fetch(path)).json()", "args": {"path": "/me"}}


@retry(stop=stop_after_delay(15), wait=wait_fixed(0.2), retry=retry_if_exception_type(AssertionError), reraise=True)
def _state(client: httpx.Client, expected: str) -> None:
    assert client.get("/connections", headers=_HEADERS).json()["example"]["state"] == expected


def _exercise_provider(client: httpx.Client, context: BrowserContext, desktop: Page, origin: str) -> None:
    _state(client, "sign_in_needed")
    assert client.post(_EVALUATE, json=_CALL).status_code == 401
    assert client.post(_EVALUATE, headers=_EVALUATOR, json=_CALL).json() == {"error": "not_ready"}
    errors: list[str] = []
    desktop.on("pageerror", lambda exc: errors.append(str(exc)))
    desktop.goto("http://127.0.0.1:8080/")
    assert not errors, errors
    desktop.locator('input[name="token"]').fill(_TOKEN, timeout=5000)
    desktop.get_by_role("button", name="Connect", exact=True).click()
    desktop.get_by_text("Attendant connected", exact=True).first.wait_for()
    desktop.get_by_text("External debugger attached", exact=True).first.wait_for()
    desktop.get_by_role("button", name="Open desktop").first.click()
    viewer = desktop.get_by_role("region", name="primary desktop")
    viewer.get_by_text("primary · Desktop connected").wait_for(timeout=12000)
    controls = viewer.get_by_role("group", name="Browser controls")
    assert controls.get_by_role("combobox", name="Provider").input_value() == "example"
    with context.expect_page() as window:
        controls.get_by_role("button", name="New window").click()
    window.value.close()
    controls.get_by_role("button", name="Focus tab").click()
    with context.expect_page() as login:
        controls.get_by_role("button", name="Open login page").click()
    login.value.wait_for_url(origin + "/signin")
    # A real input event travels through noVNC and X11 to the owner window.
    desktop.locator("canvas").click()
    login.value.wait_for_url(origin + "/login", timeout=8000)
    with context.expect_page() as replacement:
        desktop.get_by_role("button", name="Retry").click()
    page = replacement.value
    page.wait_for_url(origin + "/app")
    _state(client, "ready")
    assert client.post(_EVALUATE, headers=_EVALUATOR, json=_CALL).json() == {"id": "alice"}
    # The page supplies the cookie and client header. The proxy forwards arbitrary bytes.
    response = client.get(_ITEMS, headers={**_FETCH, "X-Client": "untrusted"})
    assert response.status_code == 200
    assert response.content == b"\x00\xff\x01"
    assert response.headers["Content-Type"] == "application/octet-stream"
    assert response.headers["Cache-Control"] == "no-store"
    assert "X-Private" not in response.headers
    assert client.get("/proxy/example/me", headers=_FETCH).json() == {"id": "alice"}
    failure = client.get(_ITEMS + "/missing", headers=_FETCH)
    assert failure.status_code == 404
    assert failure.content == b"not found"
    assert failure.headers["Content-Type"] == "text/plain; charset=us-ascii"
    assert client.get(_ITEMS + "/redirect", headers=_FETCH).status_code == 502
    assert _value(client, "connection_ready", connection="example") == 1
    page.evaluate("client.verificationRequired=true; client.dispatchEvent(new Event('sessionchange'))")
    _state(client, "challenge_required")
    assert client.post(_EVALUATE, headers=_EVALUATOR, json=_CALL).status_code == 409
    page.reload()
    _state(client, "ready")
    assert client.post(_EVALUATE, headers=_EVALUATOR, json=_CALL).json() == {"id": "alice"}
    assert client.post("/profiles/primary/pause", headers=_HEADERS).is_success
    assert client.post(_EVALUATE, headers=_EVALUATOR, json=_CALL).json() == {"error": "paused"}
    assert client.post("/profiles/primary/resume", headers=_HEADERS).is_success
    with page.expect_event("close"):
        assert client.post("/connections/example/disable", headers=_HEADERS).is_success
    _state(client, "disabled")
    assert not login.value.is_closed()
    assert not any(p.url == origin + "/app" for p in context.pages)
    desktop.get_by_role("button", name="Exit desktop").click()
    assert client.post("/connections/example/enable", headers=_HEADERS).is_success
    _state(client, "ready")


@retry(stop=stop_after_delay(10), wait=wait_fixed(0.2), retry=retry_if_exception_type(AssertionError), reraise=True)
def _viewer_left(client: httpx.Client) -> None:
    primary = client.get("/profiles", headers=_HEADERS).json()["primary"]
    assert not primary["viewing"]
    assert primary["controllerConnected"]
    assert _value(client, "browser_restarts_total") == 0


def _sign_in(client: httpx.Client, desktop: Page) -> None:
    Site.logged_in.clear()
    desktop.goto("http://127.0.0.1:8080/")
    desktop.locator('input[name="token"]').fill(_TOKEN)
    desktop.get_by_role("button", name="Connect", exact=True).click()
    desktop.set_viewport_size({"width": 390, "height": 844})
    table = desktop.get_by_role("table", name="primary providers")
    table.get_by_role("rowheader", name="example").wait_for()
    assert desktop.evaluate("document.documentElement.scrollWidth <= innerWidth")
    requests = desktop.get_by_role("group", name="primary requests")
    requests.get_by_role("button", name="Pause requests").click()
    requests.get_by_text("Requests paused").wait_for()
    requests.get_by_role("button", name="Resume requests").click()
    requests.get_by_text("Requests enabled").wait_for()
    table.get_by_role("button", name="Sign in").click()
    desktop.get_by_text("primary · Desktop connected").wait_for(timeout=15000)
    desktop.get_by_role("group", name="Browser controls").wait_for()
    assert client.get("/healthz").is_success
    assert _value(client, "browser_restarts_total") == 0
    for _ in range(8):
        desktop.locator("canvas").click()
        if Site.logged_in.wait(1):
            break
    assert Site.logged_in.is_set()
    desktop.close()
    _viewer_left(client)
    assert client.post("/connections/example/retry", headers=_HEADERS).is_success
    _state(client, "ready")
    assert client.post(_EVALUATE, headers=_EVALUATOR, json=_CALL).json() == {"id": "alice"}


def _manual_login(client: httpx.Client, desktop: Page, url: str) -> None:
    Site.logged_in.clear()
    desktop.goto("http://127.0.0.1:8080/")
    desktop.locator('input[name="token"]').fill(_TOKEN)
    desktop.get_by_role("button", name="Connect", exact=True).click()
    table = desktop.get_by_role("table", name="primary providers")
    table.get_by_role("button", name="Manual sign-in").click()
    desktop.get_by_role("button", name="Restart for sign-in").click()
    desktop.get_by_text("primary · Desktop connected").wait_for(timeout=15000)
    desktop.get_by_role("button", name="Enable local key").click()
    desktop.get_by_role("button", name="Disable local key").wait_for(timeout=10000)
    assert desktop.get_by_role("button", name="Open login page").count() == 0
    profiles = client.get("/profiles", headers=_HEADERS).json()
    assert not profiles["primary"]["controllerConnected"]
    assert profiles["alternate"]["controllerConnected"]
    assert client.get(_ITEMS, headers=_FETCH).json() == {"error": "manual_login"}
    assert client.get("/healthz").is_success
    _state(client, "manual_login")
    _denied(url, _HEADERS, 409)
    assert client.post(_EVALUATE, headers=_EVALUATOR, json=_CALL).json() == {"error": "manual_login"}
    for _ in range(8):
        desktop.locator("canvas").click()
        if Site.logged_in.wait(1):
            break
    assert Site.logged_in.is_set()
    desktop.get_by_role("button", name="Exit desktop").click()
    desktop.get_by_text("Providers resume in", exact=False).wait_for()
    desktop.get_by_role("button", name="Open desktop").first.click()
    desktop.get_by_text("primary · Desktop connected").wait_for()
    assert client.get("/profiles", headers=_HEADERS).json()["primary"]["resumeIn"] is None
    # Close the whole tab. No client remains to tell the server to resume.
    desktop.close()
    _state.retry_with(stop=stop_after_delay(40))(client, "ready")
    assert client.post(_EVALUATE, headers=_EVALUATOR, json=_CALL).json() == {"id": "alice"}


class Site(BaseHTTPRequestHandler):
    logged_in = Event()

    def do_GET(self) -> None:
        if self.path == "/items/redirect":
            self.send_response(302)
            self.send_header("Location", "/me")
            self.end_headers()
            return
        if self.path == "/items/missing":
            self.send_response(404)
            self.send_header("Content-Type", "text/plain; charset=us-ascii")
            self.end_headers()
            self.wfile.write(b"not found")
            return
        if self.path == "/items":
            ok = (
                self.headers.get("Cookie") == "session=alice"
                and self.headers.get("X-Client") == "fixture"
                and not self.headers.get("Authorization")
            )
            self.send_response(200 if ok else 403)
            self.send_header("Content-Type", "application/octet-stream")
            self.send_header("X-Private", "hidden")
            self.end_headers()
            self.wfile.write(b"\x00\xff\x01")
            return
        if self.path == "/me":
            ok = self.headers.get("Cookie") == "session=alice" and self.headers.get("X-Client") == "fixture"
            self.send_response(200 if ok else 401)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(b'{"id":"alice"}' if ok else b"{}")
            return
        if self.path == "/signin":
            self.send_response(200)
            self.send_header("Content-Type", "text/html")
            self.end_headers()
            self.wfile.write(b"""<!doctype html><title>Sign in</title>
                <button style="position:fixed;inset:0" onclick="location.href='/login'">Sign in</button>""")
            return
        if self.path == "/login":
            self.logged_in.set()
            self.send_response(200)
            self.send_header("Set-Cookie", "session=alice; HttpOnly; Path=/; Max-Age=3600")
        elif self.path == "/private" and self.headers.get("Cookie") != "session=alice":
            self.send_response(401)
        else:
            self.send_response(200)
        self.send_header("Content-Type", "text/html")
        self.end_headers()
        self.wfile.write(_APP)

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
    expected = {
        "ready": True,
        "attached": False,
        "viewing": False,
        "busy": False,
        "paused": False,
        "controllerConnected": True,
        "manualLogin": None,
        "resumeIn": None,
    }
    assert client.get("/profiles", headers=_HEADERS).json() == {"primary": expected, "alternate": expected}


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


def test_persistent_profiles(tmp_path: Path) -> None:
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
                "--config",
                "/config/attendant.yaml",
                "--owner-token-file",
                "/config/owner.token",
                "--evaluation-token-file",
                "/config/evaluation.token",
                "--fetch-token-file",
                "/config/fetch.token",
                "--no-sandbox",
            ],
        )
        .with_volume_mapping(_config(tmp_path, site.server_port), "/config", mode="ro")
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
                with attach(f"{base}/alternate/cdp", headers=_HEADERS) as viewer:
                    _exercise_provider(client, browser.contexts[0], viewer.contexts[0].new_page(), origin)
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
            _state(client, "ready")
            assert _value(client, "browser_startup_seconds_count") == 2
            assert _value(client, "cdp_attempts_total", outcome="403") == 1
            assert _value(client, "cdp_connections") == 0
            container.get_wrapped_container().restart(timeout=15)
            host = f"{container.get_container_host_ip()}:{container.get_exposed_port(8080)}"
            with httpx.Client(base_url=f"http://{host}", timeout=2) as restarted:
                try:
                    _ready(restarted)
                    assert b"Application shutdown complete" in container.get_wrapped_container().logs()
                except AssertionError, httpx.TransportError:
                    # LoggedContainer follows the first process. Its stream ends at restart.
                    output = undeclared_outputs_dir() / "attendant"
                    runtime = container.get_wrapped_container()
                    (output / "restart.log").write_bytes(runtime.logs())
                    (output / "processes.json").write_text(json.dumps(runtime.top(ps_args="-eo pid,ppid,state,comm")))
                    (output / "metrics.txt").write_text(restarted.get("/metrics").text)
                    raise
                _state(restarted, "ready")
                with attach(f"ws://{host}/profiles/primary/cdp", headers=_HEADERS) as browser:
                    page = browser.contexts[0].new_page()
                    page.goto(origin)
                    assert page.evaluate("localStorage.getItem('owner')") == "alice"
                    assert page.evaluate("async () => (await fetch('/private')).status") == 200
                    _sampled(restarted)
                    assert restarted.post("/connections/example/manual-login", headers=_HEADERS).status_code == 409
                    browser.contexts[0].clear_cookies()
                with attach(f"ws://{host}/profiles/alternate/cdp", headers=_HEADERS) as viewer:
                    _sign_in(restarted, viewer.contexts[0].new_page())
                    with attach(f"ws://{host}/profiles/primary/cdp", headers=_HEADERS) as primary:
                        primary.contexts[0].clear_cookies()
                    _manual_login(restarted, viewer.contexts[0].new_page(), f"ws://{host}/profiles/primary/cdp")


if __name__ == "__main__":
    pytest_bazel.main()
