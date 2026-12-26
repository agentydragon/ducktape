"""Drive the packaged extension and the real desktop with a virtual USB security key."""

import base64
import hashlib
import json
import secrets
from collections.abc import Iterator
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from queue import Empty, Queue
from threading import Event

import httpx
import pytest_bazel
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import ec
from playwright.sync_api import BrowserContext, Playwright, sync_playwright
from python.runfiles import Runfiles
from tenacity import retry, retry_if_exception_type, stop_after_delay, wait_fixed

from attendant.webauthn import image_layout
from devinfra.oci.oci import load_oci_image
from testing.container_logs import LoggedContainer
from testing.ryuk import load_ryuk_image
from testing.threaded_http import serve_http_in_thread

_ROOT = Runfiles.CreateOrRaise().root() / "ducktape/attendant/webauthn"
_VIEWER_CHROME = "/opt/google/chrome-beta/chrome"
_TOKEN = "synthetic-owner-token-for-browser-test"
_SHOP = "http://localhost"
_VIEWER = "http://viewer.localhost:8080"


@contextmanager
def _chrome(image: str, playwright: Playwright, directory: Path) -> Iterator[BrowserContext]:
    directory.mkdir()
    (directory / "trial.json").write_text(json.dumps({"WebAuthenticationRemoteDesktopAllowedOrigins": [_VIEWER]}))
    with LoggedContainer(
        image,
        test_name=directory.name,
        entrypoint=_VIEWER_CHROME,
        command=[
            "--headless",
            "--no-sandbox",
            "--disable-dev-shm-usage",
            "--no-first-run",
            "--user-data-dir=/tmp/profile",
            "--remote-debugging-port=0",
            "about:blank",
        ],
        network_mode="host",
        init=True,
    ).with_volume_mapping(str(directory), "/etc/opt/chrome/policies/managed", mode="ro") as container:
        code, output = container.exec(
            [
                "/bin/bash",
                "-ec",
                """for ((i=0; i<100; i++)); do
    if test -s /tmp/profile/DevToolsActivePort; then
        head -1 /tmp/profile/DevToolsActivePort
        exit
    fi
    sleep .1
done
exit 1""",
            ]
        )
        assert code == 0, output
        with playwright.chromium.connect_over_cdp(f"http://127.0.0.1:{int(output)}") as browser:
            context = browser.contexts[0]
            yield context


def _decode(value: str) -> bytes:
    return base64.urlsafe_b64decode(value + "==")


class Shop(BaseHTTPRequestHandler):
    """The hosted Chrome gets its challenges and returns its assertions over ordinary HTTP."""

    clicked = Event()
    abort = Event()
    challenges: Queue[dict[str, str]] = Queue()
    results: Queue[bytes] = Queue()

    def do_GET(self) -> None:
        if self.path == "/abort":
            self.abort.wait(10)
            self.send_response(204)
            self.end_headers()
            return
        if self.path == "/challenge":
            # A duplicate desktop click must never wait for the next test step.
            try:
                options = self.challenges.get_nowait()
            except Empty:
                self.send_response(204)
                self.end_headers()
                return
            self.clicked.set()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(json.dumps(options).encode())
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/html")
        self.end_headers()
        script = (_ROOT / "fixture.js").read_text()
        self.wfile.write(
            f"""<!doctype html>
            <button style="position:fixed;inset:0">Sign in</button>
            <script>{script}
            document.querySelector("button").onclick = async () => {{
                const response = await fetch("/challenge", {{cache: "no-store"}});
                if (response.status === 204) return;
                const options = await response.json();
                let result;
                if (options.action === "register") {{
                    result = await fixture.register().catch(error => error.name);
                }} else {{
                    fixture.start(options);
                    if (options.action === "cancel") fetch("/abort").then(() => fixture.controller.abort());
                    result = await fixture.result;
                }}
                await fetch("/", {{method:"POST", body:JSON.stringify(result)}});
            }};
            </script>""".encode()
        )

    def do_POST(self) -> None:
        self.results.put(self.rfile.read(int(self.headers["Content-Length"])))
        self.send_response(204)
        self.end_headers()


def _exercise(local: BrowserContext, origin: str) -> None:
    viewer = local.new_page()
    page = "<title>Fixture</title><script>" + (_ROOT / "fixture.js").read_text() + "</script>"
    local.route("http://localhost/**", lambda route: route.fulfill(content_type="text/html", body=page))
    cdp = local.new_cdp_session(viewer)
    cdp.send("WebAuthn.enable")
    cdp.send(
        "WebAuthn.addVirtualAuthenticator",
        {
            "options": {
                "protocol": "ctap2",
                "transport": "usb",
                "automaticPresenceSimulation": True,
                "hasUserVerification": True,
                "isUserVerified": True,
            }
        },
    )
    viewer.goto(_SHOP)
    registration = viewer.evaluate("fixture.register()")
    # The same machine must reject an origin outside the viewer policy.
    local.route("https://untrusted.test/**", lambda route: route.fulfill(content_type="text/html", body=page))
    viewer.goto("https://untrusted.test")
    assert viewer.evaluate("id => fixture.untrusted(id)", registration["id"]) in {"SecurityError", "NotAllowedError"}
    viewer.goto(_VIEWER)
    viewer.locator('input[name="token"]').fill(_TOKEN)
    viewer.get_by_role("button", name="Connect", exact=True).click()
    viewer.get_by_role("button", name="Sign in", exact=True).click()
    viewer.get_by_text("Shared desktop · Desktop connected").wait_for()
    viewer.get_by_role("button", name="Disable local key").wait_for(timeout=10000)
    # The first click follows the landing link. Stop as soon as the shop
    # receives a click, even if the desktop still shows the previous page.
    canvas = viewer.locator("canvas")
    Shop.challenges.put({"action": "register"})
    for _ in range(8):
        canvas.click()
        if Shop.clicked.wait(1):
            break
    assert Shop.clicked.is_set()
    assert json.loads(Shop.results.get(timeout=10)) == "NotAllowedError"

    dialog = viewer.get_by_role("dialog")

    def start(action: str = "get") -> str:
        challenge = secrets.token_urlsafe(32)
        Shop.challenges.put({"action": action, "challenge": challenge, "id": registration["id"]})
        canvas.click()
        dialog.get_by_text(origin, exact=True).wait_for(timeout=5000)
        dialog.get_by_text("primary", exact=True).wait_for(timeout=5000)
        return challenge

    start()
    viewer.get_by_role("button", name="Decline").click()
    assert json.loads(Shop.results.get(timeout=10)) == "NotAllowedError"
    start("cancel")
    Shop.abort.set()
    assert json.loads(Shop.results.get(timeout=10)) == "AbortError"
    dialog.wait_for(state="hidden")
    challenge = start()
    viewer.get_by_role("button", name="Use local key").click()
    result = json.loads(Shop.results.get(timeout=10))
    assert isinstance(result, dict), (result, viewer.get_by_role("alert").all_text_contents())
    assert result["id"] == registration["id"]
    _verify(result["response"], registration["response"]["publicKey"], challenge, origin)
    viewer.get_by_role("button", name="Disable local key").click()
    viewer.get_by_role("button", name="Enable local key").click()
    viewer.get_by_role("button", name="Disable local key").click()
    # Opting out lasts for this desktop only. A new viewer attaches automatically.
    viewer.get_by_role("button", name="Enable local key").wait_for()
    # Reload drops the transport. Reconnect during the grace period and
    # complete another challenge in the same (unmanaged) sign-in tab.
    viewer.reload()
    viewer.locator('input[name="token"]').fill(_TOKEN)
    viewer.get_by_role("button", name="Connect", exact=True).click()
    viewer.get_by_role("button", name="Open desktop").click()
    viewer.get_by_role("button", name="Disable local key").wait_for(timeout=10000)
    start()
    viewer.close()
    assert json.loads(Shop.results.get(timeout=10)) in {"NotAllowedError", "AbortError"}


def _verify(assertion: dict[str, str], public_key: str, challenge: str, origin: str) -> None:
    client_data = _decode(assertion["clientDataJSON"])
    client = json.loads(client_data)
    assert client["origin"] == origin
    assert client["type"] == "webauthn.get"
    assert client["challenge"] == challenge
    data = _decode(assertion["authenticatorData"])
    assert data[:32] == hashlib.sha256(b"localhost").digest()
    assert data[32] & 1  # WebAuthn user presence flag.
    key = serialization.load_der_public_key(_decode(public_key))
    assert isinstance(key, ec.EllipticCurvePublicKey)
    key.verify(_decode(assertion["signature"]), data + hashlib.sha256(client_data).digest(), ec.ECDSA(hashes.SHA256()))


@retry(
    stop=stop_after_delay(30),
    wait=wait_fixed(0.25),
    retry=retry_if_exception_type((AssertionError, httpx.TransportError)),
    reraise=True,
)
def _ready() -> None:
    assert httpx.get("http://127.0.0.1:8080/healthz").is_success


def test_forwarding(tmp_path: Path) -> None:
    load_ryuk_image()
    image = load_oci_image(image_layout.LAYOUT_RLOCATION)
    tmp_path.chmod(0o755)
    (tmp_path / "owner").write_text(_TOKEN)
    server = ThreadingHTTPServer(("127.0.0.1", 0), Shop)
    origin = f"http://localhost:{server.server_port}"
    (tmp_path / "shop.js").write_text("module.exports.default = async () => ({})")
    (tmp_path / "attendant.yaml").write_text(f"""\
profiles: {{other: {{}}, primary: {{}}}}
providers:
  shop: {{url: {origin}, api_base: {origin}, module: shop.js}}
connections:
  shop: {{profile: primary, provider: shop, enabled: false}}
""")
    with (
        serve_http_in_thread(server),
        LoggedContainer(
            image,
            test_name="attendant",
            network_mode="host",
            init=True,
            command=[
                "--state-dir",
                "/tmp/profiles",
                "--config",
                "/config/attendant.yaml",
                "--owner-token-file",
                "/config/owner",
                "--no-sandbox",
            ],
        ).with_volume_mapping(str(tmp_path), "/config", mode="ro"),
        sync_playwright() as playwright,
    ):
        _ready()
        with _chrome(image, playwright, tmp_path / "viewer") as local:
            _exercise(local, origin)


if __name__ == "__main__":
    pytest_bazel.main()
