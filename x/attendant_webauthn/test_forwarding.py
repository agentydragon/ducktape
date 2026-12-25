"""Trial of Chrome's remote desktop WebAuthn APIs with synthetic origins."""

import base64
import hashlib
import json
import os
import secrets
import shutil
from collections.abc import Iterator
from contextlib import contextmanager
from functools import partial
from http.server import SimpleHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from queue import Queue
from threading import Event, Thread

import pytest_bazel
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import ec, rsa
from playwright.sync_api import BrowserContext, Playwright, sync_playwright
from python.runfiles import Runfiles
from websockets.sync.server import ServerConnection, serve

from devinfra.oci.oci import load_oci_image
from testing.container_logs import LoggedContainer
from testing.ryuk import load_ryuk_image
from testing.threaded_http import serve_http_in_thread
from x.attendant_webauthn import image_layout

_ROOT = Runfiles.CreateOrRaise().root() / "ducktape/x/attendant_webauthn"
_VIEWER_CHROME = "/opt/google/chrome-beta/chrome"
_CHROME = "/opt/google/chrome/chrome"
_SHOP = "http://localhost"
_VIEWER = "https://viewer.test"


def _pack(image: str, directory: Path, endpoint: str) -> str:
    source = directory / "extension"
    source.mkdir()
    (source / "endpoint.js").write_text(f"const endpoint = {json.dumps(endpoint)};")
    for name in ("manifest.json", "bridge.js"):
        shutil.copyfile(_ROOT / name, source / name)
    with LoggedContainer(
        image,
        user=f"{os.getuid()}:{os.getgid()}",
        test_name="pack",
        entrypoint="/bin/sleep",
        command=["infinity"],
        init=True,
    ).with_volume_mapping(str(directory), "/work", mode="rw") as container:
        code, output = container.exec([_CHROME, "--no-sandbox", "--pack-extension=/work/extension"])
        assert code == 0, output
    # Chrome derives the extension ID from the public half of the CRX signing key.
    # This throwaway key is unrelated to the WebAuthn credential.
    key = serialization.load_pem_private_key((directory / "extension.pem").read_bytes(), password=None)
    assert isinstance(key, rsa.RSAPrivateKey)
    der = key.public_key().public_bytes(serialization.Encoding.DER, serialization.PublicFormat.SubjectPublicKeyInfo)
    return hashlib.sha256(der).hexdigest()[:32].translate(str.maketrans("0123456789abcdef", "abcdefghijklmnop"))


@contextmanager
def _chrome(
    image: str, playwright: Playwright, directory: Path, executable: str, policy: dict[str, list[str]]
) -> Iterator[BrowserContext]:
    directory.mkdir()
    (directory / "trial.json").write_text(json.dumps(policy))
    with LoggedContainer(
        image,
        test_name=directory.name,
        entrypoint=executable,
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
            page = "<title>Fixture</title><script>" + (_ROOT / "fixture.js").read_text() + "</script>"
            for pattern in ("http://localhost/**", "http://other.localhost/**", "https://*.test/**"):
                context.route(pattern, lambda route: route.fulfill(content_type="text/html", body=page))
            yield context


def _decode(value: str) -> bytes:
    return base64.urlsafe_b64decode(value + "==")


def _exercise(remote: BrowserContext, local: BrowserContext, bridge: ServerConnection) -> None:
    viewer = local.new_page()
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
    shop = remote.new_page()

    # Reject other relying parties and registration attempts.
    shop.goto("http://other.localhost")
    shop.evaluate("args => fixture.start(args)", {"challenge": secrets.token_urlsafe(32), "id": registration["id"]})
    assert shop.evaluate("fixture.result") == "NotAllowedError"
    assert json.loads(bridge.recv(timeout=5)) == {"type": "denied", "rpId": "other.localhost"}
    shop.goto(_SHOP)
    assert shop.evaluate("fixture.register().catch(error=>error.name)") == "NotAllowedError"

    # Cancel before presenting the request to the local authenticator.
    shop.evaluate("args => fixture.start(args)", {"challenge": secrets.token_urlsafe(32), "id": registration["id"]})
    canceled = json.loads(bridge.recv(timeout=5))
    assert canceled["type"] == "get"
    shop.evaluate("fixture.controller.abort()")
    assert shop.evaluate("fixture.result") == "AbortError"
    assert json.loads(bridge.recv(timeout=5)) == {"type": "canceled", "requestId": canceled["requestId"]}

    # Deliver a late response while another request is pending.
    challenge = secrets.token_urlsafe(32)
    shop.evaluate("args => fixture.start(args)", {"challenge": challenge, "id": registration["id"]})
    request = json.loads(bridge.recv(timeout=5))
    assert request["type"] == "get"
    assert request["options"]["challenge"] == challenge
    assert request["requestId"] != canceled["requestId"]
    bridge.send(json.dumps({"requestId": canceled["requestId"], "responseJson": "{}"}))
    assert json.loads(bridge.recv(timeout=5)) == {"type": "stale", "requestId": canceled["requestId"]}

    # The same request must fail outside the managed viewer origin.
    viewer.goto("https://untrusted.test")
    denied = viewer.evaluate(
        "options => fixture.sign(options).then(() => 'signed', error => error.name)", request["options"]
    )
    assert denied in {"NotAllowedError", "SecurityError"}
    viewer.goto(_VIEWER)
    response = viewer.evaluate("options => fixture.sign(options)", request["options"])
    bridge.send(json.dumps({"requestId": request["requestId"], "responseJson": response}))
    result = shop.evaluate("fixture.result")
    assert isinstance(result, dict), result
    assert result["id"] == registration["id"]
    _verify(result["response"], registration["response"]["publicKey"], challenge)


def _verify(assertion: dict[str, str], public_key: str, challenge: str) -> None:
    client_data = _decode(assertion["clientDataJSON"])
    client = json.loads(client_data)
    assert client["origin"] == _SHOP
    assert client["type"] == "webauthn.get"
    assert client["challenge"] == challenge
    data = _decode(assertion["authenticatorData"])
    assert data[:32] == hashlib.sha256(b"localhost").digest()
    assert data[32] & 1  # WebAuthn user presence flag.
    key = serialization.load_der_public_key(_decode(public_key))
    assert isinstance(key, ec.EllipticCurvePublicKey)
    key.verify(_decode(assertion["signature"]), data + hashlib.sha256(client_data).digest(), ec.ECDSA(hashes.SHA256()))


@contextmanager
def _relay() -> Iterator[tuple[str, Queue[ServerConnection]]]:
    connections: Queue[ServerConnection] = Queue()
    done = Event()

    def accept(socket: ServerConnection) -> None:
        connections.put(socket)
        done.wait(timeout=60)

    with serve(accept, "127.0.0.1", 0) as server:
        thread = Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield f"ws://127.0.0.1:{server.socket.getsockname()[1]}", connections
        finally:
            done.set()


def test_forwarding(tmp_path: Path) -> None:
    load_ryuk_image()
    image = load_oci_image(image_layout.LAYOUT_RLOCATION)
    public = tmp_path / "public"
    public.mkdir()
    handler = partial(SimpleHTTPRequestHandler, directory=str(public))
    with (
        _relay() as (endpoint, connections),
        serve_http_in_thread(ThreadingHTTPServer(("127.0.0.1", 0), handler)) as server,
        sync_playwright() as playwright,
    ):
        extension = _pack(image, tmp_path, endpoint)
        (tmp_path / "extension.crx").rename(public / "extension.crx")
        origin = f"http://127.0.0.1:{server.server_port}"
        (public / "update.xml").write_text(f"""<?xml version="1.0" encoding="UTF-8"?>
<gupdate xmlns="http://www.google.com/update2/response" protocol="2.0">
<app appid="{extension}"><updatecheck codebase="{origin}/extension.crx" version="1.0"/></app>
</gupdate>""")
        with _chrome(
            image,
            playwright,
            tmp_path / "remote",
            _CHROME,
            {"ExtensionInstallForcelist": [f"{extension};{origin}/update.xml"]},
        ) as remote:
            bridge = connections.get(timeout=15)
            assert bridge.request is not None
            assert bridge.request.headers["Origin"] == f"chrome-extension://{extension}"
            assert json.loads(bridge.recv(timeout=5)) == {"type": "ready"}
            with _chrome(
                image,
                playwright,
                tmp_path / "local",
                _VIEWER_CHROME,
                {"WebAuthenticationRemoteDesktopAllowedOrigins": [_VIEWER]},
            ) as local:
                _exercise(remote, local, bridge)


if __name__ == "__main__":
    pytest_bazel.main()
