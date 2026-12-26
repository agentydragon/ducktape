"""Drive the shipped browsers through the dashboard, desktop and authenticated fetch API."""

import json
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from threading import Event

import httpx
import pytest_bazel
from playwright.sync_api import Page, sync_playwright
from prometheus_client.parser import text_string_to_metric_families
from python.runfiles import Runfiles
from tenacity import retry, retry_if_exception_type, stop_after_delay, wait_fixed

from attendant import image_layout
from devinfra.oci.oci import load_oci_image
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.browser.launcher import CONTAINER_BASE_BROWSER_ARGS, chromium_executable
from testing.container_logs import LoggedContainer
from testing.ryuk import load_ryuk_image
from testing.threaded_http import serve_http_in_thread

_TOKEN = "synthetic-owner-token-for-browser-test"
_HEADERS = {"Authorization": f"Bearer {_TOKEN}"}
_FETCH_TOKEN = "synthetic-fetch-token-for-browser-test"
_FETCH = {"Authorization": f"Bearer {_FETCH_TOKEN}"}
_ITEMS = "/proxy/example/items"


_APP = b"""<!doctype html><title>fixture</title><script>
const client = Object.assign(new EventTarget(), {
  verificationRequired: false,
  apiBase: location.origin,
  fetch(request) {
    if (new URL(request.url).pathname === "/document") return new Response(String(performance.timeOrigin));
    if (new URL(request.url).pathname === "/challenge") {
      this.verificationRequired = true;
      this.dispatchEvent(new Event("sessionchange"));
    }
    request.headers.set("X-Client", "fixture");
    return window.fetch(request);
  }
});
window.application = {getClient: async () => client};
</script>"""


def _config(directory: Path, port: int) -> str:
    origin = f"http://site.test:{port}"
    directory.chmod(0o755)
    example = Path(str(Runfiles.CreateOrRaise().root() / "ducktape/attendant/example.cjs"))
    (directory / "provider.js").write_bytes(example.read_bytes())
    (directory / "unbound.js").write_text("""
module.exports.default = async () => ({
  async *observeSession() {
    yield {state: "ready", metadata: {game: {level: 7, achievements: ["Orchard".repeat(12)]}}};
    await new Promise(() => {});
  }
});
""")
    (directory / "owner.token").write_text(_TOKEN + "\n")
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
  unbound: {{url: {origin}/app, api_base: http://api.site.test:{port}, module: unbound.js}}
connections:
  unbound: {{profile: alternate, provider: unbound, allow_query: true}}
  example: {{profile: primary, provider: site}}
  other: {{profile: alternate, provider: site}}
""")
    return str(directory)


@retry(stop=stop_after_delay(20), wait=wait_fixed(0.2), retry=retry_if_exception_type(AssertionError), reraise=True)
def _state(client: httpx.Client, expected: str, *, name: str = "example") -> None:
    assert client.get("/connections", headers=_HEADERS).json()[name]["state"] == expected


def _connect(client: httpx.Client, desktop: Page) -> None:
    desktop.goto(str(client.base_url))
    desktop.locator('input[name="token"]').fill(_TOKEN)
    desktop.get_by_role("button", name="Connect", exact=True).click()


def _allow_scripts(client: httpx.Client, desktop: Page, name: str) -> None:
    _connect(client, desktop)
    permission = desktop.get_by_role("group", name=f"{name} script permission")
    permission.get_by_role("button", name="Open extension settings").click()
    viewer = desktop.get_by_role("region", name=f"{name} desktop")
    canvas = viewer.locator("canvas")
    canvas.wait_for()
    # Real Chrome settings on the pinned 1280x800 X display. noVNC scales
    # the framebuffer to the viewer. Wait for the gray toggle to render.
    desktop.wait_for_function(
        """() => {
          const canvas = document.querySelector("canvas");
          if (!canvas) return false;
          const ctx = canvas.getContext("2d");
          const [r, g, b] = ctx.getImageData(993, 665, 1, 1).data;
          return r > 60 && r < 180 && Math.abs(r-g) < 15 && Math.abs(g-b) < 15
            && ctx.getImageData(970, 665, 1, 1).data[0] > 230;
        }""",
        timeout=10000,
    )
    box = canvas.bounding_box()
    assert box is not None
    canvas.screenshot(path=undeclared_outputs_dir() / f"{name}-extension.png")
    canvas.click(position={"x": box["width"] * 997 / 1280, "y": box["height"] * 665 / 800})
    _state(client, "sign_in_needed", name="example" if name == "primary" else "other")
    assert client.get("/profiles", headers=_HEADERS).json()[name]["userScriptsAllowed"]
    viewer.get_by_role("button", name="Exit desktop").click()
    _ready(client)
    _tabs(client, name, 1 if name == "primary" else 2)
    desktop.close()


def _sign_in(client: httpx.Client, desktop: Page) -> None:
    Site.sign_in.clear()
    Site.logged_in.clear()
    _connect(client, desktop)
    alternate = desktop.get_by_role("table", name="alternate providers")
    row = alternate.get_by_role("row").filter(has=desktop.get_by_role("rowheader", name="unbound"))
    editor = row.locator(".cm-content")
    editor.wait_for()
    assert editor.get_attribute("contenteditable") == "false"
    assert json.loads(editor.inner_text()) == {"game": {"level": 7, "achievements": ["Orchard" * 12]}}
    assert desktop.evaluate("document.documentElement.scrollWidth <= innerWidth")
    desktop.set_viewport_size({"width": 390, "height": 844})
    assert editor.is_visible()
    table = desktop.get_by_role("table", name="primary providers")
    table.get_by_role("rowheader", name="example").wait_for()
    assert desktop.evaluate("document.documentElement.scrollWidth <= innerWidth")
    requests = desktop.get_by_role("group", name="primary requests")
    requests.get_by_role("button", name="Pause requests").click()
    requests.get_by_text("Requests paused").wait_for()
    assert client.get(_ITEMS, headers=_FETCH).json() == {"error": "paused"}
    requests.get_by_role("button", name="Resume requests").click()
    requests.get_by_text("Requests enabled").wait_for()
    table.get_by_role("button", name="Sign in", exact=True).click()
    viewer = desktop.get_by_role("region", name="primary desktop")
    viewer.get_by_text("primary · Desktop connected").wait_for(timeout=15000)
    controls = viewer.get_by_role("group", name="Browser controls")
    assert controls.get_by_role("combobox", name="Provider").input_value() == "example"
    profile = desktop.get_by_role("group", name="primary profile controls")
    assert profile.get_by_role("button", name="Delete profile data").is_disabled()
    assert client.get("/healthz").is_success
    assert not Site.sign_in.is_set()
    # Click Chrome's local landing link, then the site's sign-in button via noVNC.
    for event in (Site.sign_in, Site.logged_in):
        for _ in range(8):
            viewer.locator("canvas").click()
            if event.wait(1):
                break
        assert event.is_set()
    table.get_by_role("button", name="Retry").click()
    _state(client, "ready")
    assert client.get("/proxy/example/me", headers=_FETCH).json() == {"id": "alice"}
    _tabs(client, "primary", 2)
    document = client.get("/proxy/example/document", headers=_FETCH).raise_for_status().content
    viewer.get_by_role("button", name="Exit desktop").click()
    _ready(client)
    _tabs(client, "primary", 1)
    assert client.get("/proxy/example/document", headers=_FETCH).raise_for_status().content == document
    desktop.close()
    # Retiring the last provider must leave a live browser with a blank tab.
    assert client.post("/connections/example/disable", headers=_HEADERS).is_success
    _tabs(client, "primary", 1)
    assert client.post("/connections/example/enable", headers=_HEADERS).is_success
    _state(client, "ready")
    _tabs(client, "primary", 1)
    assert _value(client, "browser_restarts_total") == 0


def _idle_desktop(client: httpx.Client, page: Page) -> None:
    _connect(client, page)
    controls = page.get_by_role("group", name="alternate desktop controls")
    with page.expect_websocket() as socket:
        controls.get_by_role("button", name="Open desktop").click()
    viewer = page.get_by_role("region", name="alternate desktop")
    viewer.get_by_text("alternate · Desktop connected").wait_for()
    viewer.get_by_role("button", name="New window").click()
    _tabs(client, "alternate", 3)
    dialog = page.get_by_role("dialog", name="Are you still there?")
    dialog.wait_for()
    dialog.get_by_role("button", name="Stay connected").click()
    dialog.wait_for(state="hidden")
    assert client.get("/profiles", headers=_HEADERS).json()["alternate"]["viewing"]
    with socket.value.expect_event("framesent", predicate=lambda frame: frame == "activity", timeout=5000):
        viewer.locator("canvas").hover()
    dialog.wait_for()
    # Pointer movement over the prompt cannot confirm it.
    dialog.hover()
    dialog.wait_for(state="hidden", timeout=10000)
    viewer.wait_for(state="hidden")
    _ready(client)
    _tabs(client, "alternate", 2)
    assert page.get_by_role("button", name="Disconnect", exact=True).is_visible()
    assert client.get("/proxy/example/me", headers=_FETCH).json() == {"id": "alice"}
    page.close()


def _reset(client: httpx.Client, dashboard: Page) -> None:
    _connect(client, dashboard)
    controls = dashboard.get_by_role("group", name="primary profile controls")
    delete = controls.get_by_role("button", name="Delete profile data")
    delete.click()
    dialog = dashboard.get_by_role("dialog", name="Delete profile data for primary?")
    assert "disable example." in dialog.inner_text()
    dialog.get_by_role("button", name="Cancel").click()
    dialog.wait_for(state="hidden")
    assert client.get("/proxy/example/me", headers=_FETCH).json() == {"id": "alice"}
    delete.click()
    with dashboard.expect_response("**/profiles/primary/reset") as result:
        dialog.get_by_role("button", name="Delete data").click()
    assert result.value.ok
    _ready(client)
    _state(client, "disabled")
    connection = client.get("/connections", headers=_HEADERS).json()["example"]
    assert not connection["enabled"]
    assert connection["expected"] is None
    assert client.post("/connections/example/enable", headers=_HEADERS).is_success
    _state(client, "permission_required")
    assert client.get(_ITEMS, headers=_FETCH).status_code == 409
    dashboard.close()


def _exercise_provider(client: httpx.Client) -> None:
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
    client.get("/proxy/example/challenge", headers=_FETCH)
    _state(client, "challenge_required")
    assert client.get(_ITEMS, headers=_FETCH).status_code == 409
    assert client.post("/connections/example/retry", headers=_HEADERS).is_success
    _state(client, "ready")
    # A separate profile sees the same site without the primary login.
    assert client.post("/connections/other/retry", headers=_HEADERS).is_success
    _state(client, "sign_in_needed", name="other")


class Site(BaseHTTPRequestHandler):
    sign_in = Event()
    logged_in = Event()

    def do_GET(self) -> None:
        if self.path == "/public?cursor=a%2Fb%3D&tag=a+b&tag=c":
            self.send_response(200)
            self.send_header("Access-Control-Allow-Origin", "*")
            self.end_headers()
            self.wfile.write(b"public")
            return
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
            self.sign_in.set()
            self.send_response(200)
            self.send_header("Content-Type", "text/html")
            self.end_headers()
            self.wfile.write(b"""<!doctype html><title>Sign in</title>
                <button style="position:fixed;inset:0" onclick="location.href='/login'">Sign in</button>""")
            return
        if self.path == "/login":
            self.send_response(302)
            self.send_header("Set-Cookie", "session=alice; HttpOnly; Path=/; Max-Age=3600")
            self.send_header("Location", "/signed-in")
            self.end_headers()
            return
        if self.path == "/signed-in" and self.headers.get("Cookie") == "session=alice":
            self.logged_in.set()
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
def _ready(client: httpx.Client, *, alternate: bool = True) -> None:
    assert client.get("/healthz").status_code == 200
    expected = {
        "ready": True,
        "running": True,
        "viewing": False,
        "busy": False,
        "paused": False,
        "controllerConnected": True,
        "resetting": False,
        "resetFailed": False,
    }
    profiles = client.get("/profiles", headers=_HEADERS).json()
    for status in profiles.values():
        allowed = status.pop("userScriptsAllowed")
        assert isinstance(allowed, bool) if status["controllerConnected"] else allowed is None
    assert profiles == {
        "primary": expected,
        "alternate": {**expected, "running": alternate, "ready": alternate, "controllerConnected": alternate},
    }


def _value(client: httpx.Client, name: str, *, profile: str = "primary", **labels: str) -> float:
    body = client.get("/metrics").text
    assert _TOKEN not in body
    assert "unconfigured" not in body
    return next(
        sample.value
        for family in text_string_to_metric_families(body)
        for sample in family.samples
        if sample.name == f"attendant_{name}" and sample.labels == {"profile": profile, **labels}
    )


@retry(stop=stop_after_delay(10), wait=wait_fixed(0.2), retry=retry_if_exception_type(AssertionError), reraise=True)
def _tabs(client: httpx.Client, profile: str, count: int) -> None:
    assert _value(client, "tabs", profile=profile) == count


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
            extra_hosts={"site.test": "host-gateway", "api.site.test": "host-gateway"},
            command=[
                "--host",
                "0.0.0.0",
                "--state-dir",
                "/tmp/profiles",
                "--config",
                "/config/attendant.yaml",
                "--owner-token-file",
                "/config/owner.token",
                "--fetch-token-file",
                "/config/fetch.token",
                "--no-sandbox",
            ],
        )
        .with_volume_mapping(_config(tmp_path, site.server_port), "/config", mode="ro")
        .with_exposed_ports(8080) as container,
        sync_playwright() as playwright,
        playwright.chromium.launch(executable_path=chromium_executable(), args=CONTAINER_BASE_BROWSER_ARGS) as viewer,
    ):
        host = f"{container.get_container_host_ip()}:{container.get_exposed_port(8080)}"
        with httpx.Client(base_url=f"http://{host}", timeout=10) as client:
            _ready(client)
            processes = container.get_wrapped_container().top(ps_args="-eo pid,args")["Processes"]
            assert not any("--remote-debugging" in arg for row in processes for arg in row)
            _state(client, "permission_required")
            _allow_scripts(client, viewer.new_page(), "primary")
            _allow_scripts(client, viewer.new_page(), "alternate")
            _state(client, "sign_in_needed")
            assert client.get("/profiles").status_code == 401
            assert client.get(_ITEMS).status_code == 401
            assert client.get(_ITEMS, headers=_HEADERS).status_code == 403
            assert client.get(_ITEMS, headers=_FETCH).json() == {"error": "not_ready"}
            # A ready session may omit accountId and rely on ordinary window.fetch.
            _state(client, "ready", name="unbound")
            # A wildcard CORS response must work even when the API is on a different host.
            assert (
                client.get("/proxy/unbound/public?cursor=a%2Fb%3D&tag=a+b&tag=c", headers=_FETCH).content == b"public"
            )
            _sign_in(client, viewer.new_page())
            _exercise_provider(client)
            _sampled(client)
            assert client.post("/profiles/alternate/stop", headers=_HEADERS).is_success
            _ready(client, alternate=False)
        # Reproduce a replaced pod's stale Chrome links in the stopped profile.
        # Its saved stop must survive and the next explicit start must succeed.
        code, output = container.exec(
            [
                "/bin/bash",
                "-ec",
                """
cd /tmp/profiles/alternate
ln -sfn old-pod-123 SingletonLock
ln -sfn /tmp/gone/SingletonSocket SingletonSocket
""",
            ]
        )
        assert code == 0, output
        # A new managed origin requires an upgraded extension package.
        # Only that package can install the updated script on api.site.test.
        config = tmp_path / "attendant.yaml"
        config.write_text(
            config.read_text()
            .replace("alternate: {}", "alternate: {desktop_timeout: {idle_seconds: 3, confirmation_seconds: 5}}")
            .replace("unbound: {url: http://site.test:", "unbound: {url: http://api.site.test:")
        )
        unbound = tmp_path / "unbound.js"
        unbound.write_text(unbound.read_text().replace("level: 7", "level: 8"))
        container.get_wrapped_container().restart(timeout=15)
        host = f"{container.get_container_host_ip()}:{container.get_exposed_port(8080)}"
        with httpx.Client(base_url=f"http://{host}", timeout=10) as restarted:
            try:
                _ready(restarted, alternate=False)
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
            assert restarted.get("/proxy/example/me", headers=_FETCH).json() == {"id": "alice"}
            assert restarted.post("/profiles/alternate/start", headers=_HEADERS).is_success
            _ready(restarted)
            _state(restarted, "sign_in_needed", name="other")
            _state(restarted, "ready", name="unbound")
            assert restarted.get("/connections", headers=_HEADERS).json()["unbound"]["metadata"]["game"]["level"] == 8
            _tabs(restarted, "primary", 1)
            _tabs(restarted, "alternate", 2)
            _idle_desktop(restarted, viewer.new_page())
            _reset(restarted, viewer.new_page())


if __name__ == "__main__":
    pytest_bazel.main()
