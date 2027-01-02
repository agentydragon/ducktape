"""Compare four Chrome instances with one browser loading the same four synthetic profiles."""

import json
import shutil
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import httpx
import pytest_bazel
from playwright.sync_api import Page
from python.runfiles import Runfiles
from tenacity import retry, retry_if_exception_type, stop_after_delay, wait_fixed

from attendant.desktop_test_support import (
    FETCH_HEADERS,
    OWNER_HEADERS,
    allow_scripts,
    api_client,
    attendant_container,
    connect,
    desktop_browser,
)
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.threaded_http import serve_http_in_thread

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
    assert client.get("/connections", headers=OWNER_HEADERS).raise_for_status().json()[name]["state"] == state


def _allow_scripts(client: httpx.Client, desktop: Page, name: str) -> None:
    connect(client, desktop)
    viewer = allow_scripts(desktop, name)
    _wait(client, name, "ready")
    viewer.get_by_role("button", name="Exit desktop").click()
    desktop.close()


def _config(path: Path, port: int) -> Path:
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
    return path


def test_profile_trial(tmp_path: Path) -> None:
    with (
        serve_http_in_thread(ThreadingHTTPServer(("0.0.0.0", 0), Site)) as site,
        attendant_container(
            _config(tmp_path, site.server_port), test_name="trial", state_dir="/tmp/trial", extra_host="other.test"
        ) as container,
        desktop_browser() as viewer,
    ):
        with api_client(container) as client:
            for name in _NAMES:
                _wait(client, name, "permission_required")
                _allow_scripts(client, viewer.new_page(), name)
            _wait(client, "extra", "ready")
            for name in _NAMES:
                assert client.get(f"/proxy/{name}/me", headers=FETCH_HEADERS).text == name
            client.post("/browser/stop", headers=OWNER_HEADERS).raise_for_status()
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
        with api_client(container) as client:
            _wait(client, "alice", "stopped")
            client.post("/browser/start", headers=OWNER_HEADERS).raise_for_status()
            for name in (*_NAMES, "extra"):
                _wait(client, name, "ready")
                expected = "alice" if name == "extra" else name
                status = client.get("/connections", headers=OWNER_HEADERS).raise_for_status().json()[name]
                assert status["metadata"] == {"local": expected, "db": expected}
                assert client.get(f"/proxy/{name}/me", headers=FETCH_HEADERS).text == expected


if __name__ == "__main__":
    pytest_bazel.main()
