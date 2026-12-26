"""Compare four Chrome instances with one browser loading the same four synthetic profiles."""

import json
import shutil
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import httpx
import pytest_bazel
from playwright.sync_api import Page, sync_playwright
from python.runfiles import Runfiles
from tenacity import retry, retry_if_exception_type, stop_after_delay, wait_fixed

from attendant import image_layout
from attendant.desktop_test_support import allow_scripts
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

_NAMES = ("alice", "bob", "carol", "dan")


class Site(BaseHTTPRequestHandler):
    seeding = True

    def do_GET(self) -> None:
        self.send_response(200)
        self.send_header("Cache-Control", "no-store")
        if self.path == "/me":
            self.end_headers()
            self.wfile.write(self.headers.get("Cookie", "").removeprefix("session=").encode())
            return
        self.send_header("Content-Type", "text/html")
        if Site.seeding:
            name = self.path[1:]
            if name in _NAMES:
                self.send_header("Set-Cookie", f"session={name}; HttpOnly; Max-Age=3600; Path=/")
        self.end_headers()
        self.wfile.write(b"<!doctype html><title>Session fixture</title>")

    def log_message(self, format: str, *args: object) -> None:
        pass


@retry(
    stop=stop_after_delay(50),
    wait=wait_fixed(0.3),
    retry=retry_if_exception_type((AssertionError, httpx.TransportError)),
    reraise=True,
)
def _wait(client: httpx.Client, name: str, state: str) -> None:
    assert client.get("/connections", headers=_HEADERS).raise_for_status().json()[name]["state"] == state


def _connect(client: httpx.Client, desktop: Page) -> None:
    desktop.goto(str(client.base_url))
    desktop.locator('input[name="token"]').fill(_TOKEN)
    desktop.get_by_role("button", name="Connect", exact=True).click()


def _allow_scripts(client: httpx.Client, desktop: Page, name: str) -> None:
    _connect(client, desktop)
    viewer = allow_scripts(desktop, name)
    _wait(client, name, "ready")
    viewer.get_by_role("button", name="Exit desktop").click()
    desktop.close()


def _config(path: Path, port: int) -> str:
    path.chmod(0o755)
    (path / "owner").write_text(_TOKEN)
    (path / "fetch").write_text(_FETCH_TOKEN)
    shutil.copyfile(Runfiles.CreateOrRaise().root() / "ducktape/attendant/profile_trial.py", path / "trial.py")
    (path / "provider.js").write_text("""
module.exports.default = async () => ({
  async *observeSession() {
    const accountId = await (await fetch("/me")).text();
    const marker = location.pathname.slice(1);
    const open = indexedDB.open("fixture", 1);
    open.onupgradeneeded = () => open.result.createObjectStore("markers");
    const db = await new Promise((resolve, reject) => {
      open.onsuccess = () => resolve(open.result);
      open.onerror = reject;
    });
    if (marker) {
      localStorage.setItem("fixture", marker);
      db.transaction("markers","readwrite").objectStore("markers").put(marker, "profile");
    }
    const request = db.transaction("markers").objectStore("markers").get("profile");
    const value = await new Promise((resolve, reject) => {
      request.onsuccess = () => resolve(request.result);
      request.onerror = reject;
    });
    yield {state:"ready", accountId, metadata:{local: localStorage.getItem("fixture"), db:value}};
    await new Promise(() => {});
  }
});
""")
    users = {**{name: name for name in _NAMES}, "extra": "alice"}
    providers = {}
    for key, name in users.items():
        origin = f"http://{'other' if key == 'extra' else 'site'}.test:{port}"
        providers[key] = {"url": f"{origin}/{name}", "api_base": origin, "module": "provider.js"}
    (path / "attendant.yaml").write_text(
        json.dumps(
            {
                "profiles": {name: {} for name in _NAMES},
                "providers": providers,
                "connections": {
                    key: {"profile": name, "provider": key, "account_id": name} for key, name in users.items()
                },
            }
        )
    )
    return str(path)


def test_profile_trial(tmp_path: Path) -> None:
    load_ryuk_image()
    image = load_oci_image(image_layout.LAYOUT_RLOCATION)
    with (
        serve_http_in_thread(ThreadingHTTPServer(("0.0.0.0", 0), Site)) as site,
        LoggedContainer(
            image,
            test_name="trial",
            init=True,
            extra_hosts={"site.test": "host-gateway", "other.test": "host-gateway"},
            command=[
                "--host",
                "0.0.0.0",
                "--state-dir",
                "/tmp/trial",
                "--config",
                "/config/attendant.yaml",
                "--owner-token-file",
                "/config/owner",
                "--fetch-token-file",
                "/config/fetch",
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
            for name in _NAMES:
                _wait(client, name, "permission_required")
                _allow_scripts(client, viewer.new_page(), name)
            _wait(client, "extra", "ready")
            for name in _NAMES:
                assert client.get(f"/proxy/{name}/me", headers=_FETCH).text == name
            client.post("/browser/stop", headers=_HEADERS).raise_for_status()
            for name in _NAMES:
                _wait(client, name, "stopped")
        Site.seeding = False
        config = tmp_path / "attendant.yaml"
        data = json.loads(config.read_text())
        for provider in data["providers"].values():
            provider["url"] = provider["api_base"] + "/"
        config.write_text(json.dumps(data))
        code, output = container.exec(["python3", "-u", "/config/trial.py"])
        (undeclared_outputs_dir() / "trial.txt").write_bytes(output)
        assert code == 0, output.decode()
        # Reload the marker-free URLs. The final startup must use the
        # staged roots and cannot sign in or rewrite the storage markers.
        container.get_wrapped_container().restart(timeout=15)
        host = f"{container.get_container_host_ip()}:{container.get_exposed_port(8080)}"
        with httpx.Client(base_url=f"http://{host}", timeout=10) as client:
            _wait(client, "alice", "stopped")
            client.post("/browser/start", headers=_HEADERS).raise_for_status()
            for name in (*_NAMES, "extra"):
                _wait(client, name, "ready")
                expected = "alice" if name == "extra" else name
                status = client.get("/connections", headers=_HEADERS).raise_for_status().json()[name]
                assert status["metadata"] == {"local": expected, "db": expected}
                assert client.get(f"/proxy/{name}/me", headers=_FETCH).text == expected


if __name__ == "__main__":
    pytest_bazel.main()
