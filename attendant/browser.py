"""One independent, supervised Chrome and X display per persistent profile."""

import asyncio
import logging
import math
import os
import re
import signal
import time
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager, suppress
from pathlib import Path

import psutil
from filelock import FileLock
from websockets.exceptions import WebSocketException

from attendant.cdp import Browser, CDPError
from attendant.config import Preferences
from attendant.connection import Connection
from attendant.metrics import Metrics, Usage
from attendant.webauthn.relay import KeyRelay

logger = logging.getLogger(__name__)


@asynccontextmanager
async def _process(
    *args: str, display: str | None = None, key_socket: str | None = None
) -> AsyncIterator[asyncio.subprocess.Process]:
    env = os.environ.copy()
    if key_socket:
        env["ATTENDANT_KEY_SOCKET"] = key_socket
    if display is not None:
        env["DISPLAY"] = display
    process = await asyncio.create_subprocess_exec(
        *args,
        env=env,
        start_new_session=True,
        stdout=asyncio.subprocess.PIPE if display is None else asyncio.subprocess.DEVNULL,
        stderr=asyncio.subprocess.DEVNULL,
    )
    try:
        yield process
    finally:
        # Let Chrome flush the profile first. Reap stragglers even if the parent crashed.
        if process.returncode is None:
            with suppress(ProcessLookupError):
                process.terminate()
            with suppress(TimeoutError):
                await asyncio.wait_for(process.wait(), 5)
        with suppress(ProcessLookupError):
            os.killpg(process.pid, signal.SIGKILL)
        await process.wait()


async def _endpoint(port_file: Path, chrome: asyncio.subprocess.Process) -> str:
    while chrome.returncode is None:
        with suppress(FileNotFoundError):
            match = re.fullmatch(
                rb"(\d+)\n(/devtools/browser/[a-f0-9-]+)\s*", await asyncio.to_thread(port_file.read_bytes)
            )
            if match:
                return f"ws://127.0.0.1:{int(match[1])}{match[2].decode('ascii')}"
        await asyncio.sleep(0.05)
    raise RuntimeError(f"Chrome exited before CDP startup ({chrome.returncode})")


class Profile:
    def __init__(self, name: str, directory: Path, metrics: Metrics) -> None:
        self.name = name
        self.directory = directory
        self.metrics = metrics
        self.endpoint: str | None = None
        self.attached = False
        self.viewing = False
        # A sign-in is scoped to a live desktop. Never persist it as an owner preference.
        self.manual_login: str | None = None
        self._resume_at: float | None = None
        self.restarting = False
        self.keys = KeyRelay()
        self.ticket: tuple[str, float] | None = None
        self.busy = False
        self.preference_path = directory / ".attendant.json"
        self.preferences = Preferences.load(self.preference_path)
        self.connections: dict[str, Connection] = {}
        self.browser: Browser | None = None
        self.display: str | None = None
        metrics.active.labels(name)
        metrics.restarts.labels(name)
        metrics.up.labels(name)

    @property
    def ready(self) -> bool:
        return self.display is not None and not self.restarting

    @property
    def exclusive(self) -> bool:
        return self.manual_login is not None or self.restarting

    @property
    def resume_in(self) -> int | None:
        if self._resume_at is None:
            return None
        return max(0, math.ceil(self._resume_at - time.monotonic()))

    def set_viewing(self, active: bool) -> None:
        self.viewing = active
        if self.manual_login is not None:
            # Give a disconnected viewer time to reconnect without losing a popup.
            self._resume_at = None if active else time.monotonic() + 15

    def start_login(self, name: str) -> bool:
        # Reserve the profile before yielding to the supervisor or a new caller.
        if not self.ready or self.exclusive or self.viewing or self.attached or self.busy:
            return False
        self.ticket = None
        self.manual_login = name
        self.restarting = True
        return True

    async def window(self, url: str) -> None:
        if self.browser is None:
            raise CDPError("Browser unavailable")
        async with asyncio.timeout(10):
            await self.browser.send("Target.createTarget", url=url, newWindow=True)

    def claim(self) -> FileLock:
        self.directory.mkdir(mode=0o700, parents=True, exist_ok=True)
        return FileLock(self.directory / ".attendant.lock", timeout=0)

    async def supervise(self, *, sandbox: bool) -> None:
        while True:
            try:
                await self._run(sandbox=sandbox)
            except (OSError, RuntimeError, psutil.Error) as exc:
                logger.warning("profile=%s browser failure=%s", self.name, type(exc).__name__)
            if not self.restarting:
                await asyncio.sleep(2)
            self.metrics.restarts.labels(self.name).inc()

    async def _run(self, *, sandbox: bool) -> None:
        self.restarting = False
        manual = self.manual_login
        url = "about:blank"
        debugging = ["--remote-debugging-address=127.0.0.1", "--remote-debugging-port=0"]
        if manual is not None:
            provider = self.connections[manual].provider
            url = str(provider.login_url or provider.url)
            debugging = []
        started = time.monotonic()
        port_file = self.directory / "DevToolsActivePort"
        await asyncio.to_thread(port_file.unlink, missing_ok=True)
        async with _process("Xvfb", "-displayfd", "1", "-nolisten", "tcp", "-screen", "0", "1280x800x24") as x:
            assert x.stdout is not None
            number = (await asyncio.wait_for(x.stdout.readline(), 10)).strip()
            if not number.isdigit():
                raise RuntimeError("Xvfb failed to allocate a display")
            async with (
                self.keys.listen() as key_socket,
                _process(
                    "/opt/google/chrome/chrome",
                    f"--user-data-dir={self.directory}",
                    *debugging,
                    "--no-first-run",
                    "--window-size=1260,760",
                    "--no-default-browser-check",
                    "--disable-dev-shm-usage",
                    *([] if sandbox else ["--no-sandbox"]),
                    url,
                    display=f":{number.decode('ascii')}",
                    key_socket=key_socket,
                ) as chrome,
            ):
                endpoint = await asyncio.wait_for(_endpoint(port_file, chrome), 20) if debugging else None
                # The desktop and debugger belong to Chrome. Replacing the
                # CDP client must not close owner windows or drop VNC.
                usage = Usage(chrome.pid)
                ready = time.monotonic()
                self.metrics.startup.labels(self.name).observe(ready - started)
                self.metrics.up.labels(self.name).set(1)
                self.endpoint = endpoint
                self.display = f":{number.decode('ascii')}"
                controller = asyncio.create_task(self._manage(endpoint)) if endpoint else None
                if manual is not None and self._resume_at is None:
                    # Recover if the viewer never connects.
                    self._resume_at = time.monotonic() + 120
                try:
                    while not self.restarting and chrome.returncode is None and x.returncode is None:
                        if self.resume_in == 0:
                            self.ticket = None
                            self.manual_login = None
                            self._resume_at = None
                            self.restarting = True
                            break
                        if controller and controller.done():
                            await controller
                        self.metrics.uptime.labels(self.name).set(time.monotonic() - ready)
                        rss, cpu = await asyncio.to_thread(usage.sample)
                        self.metrics.memory.labels(self.name).set(rss)
                        self.metrics.cpu.labels(self.name).inc(cpu)
                        await asyncio.sleep(1)
                finally:
                    self.endpoint = None
                    self.display = None
                    self.ticket = None
                    for gauge in (self.metrics.up, self.metrics.uptime, self.metrics.memory):
                        gauge.labels(self.name).set(0)
                    if controller:
                        controller.cancel()
                        with suppress(asyncio.CancelledError):
                            await controller
                    if endpoint and chrome.returncode is None:
                        with suppress(CDPError, WebSocketException, OSError):
                            async with asyncio.timeout(4), Browser.connect(endpoint) as browser:
                                await browser.send("Browser.close")
                                await chrome.wait()

    async def _manage(self, endpoint: str) -> None:
        while True:
            try:
                async with Browser.connect(endpoint) as browser:
                    self.browser = browser
                    try:
                        for connection in self.connections.values():
                            await connection.bind(browser)
                        while not browser.disconnected.is_set():
                            async with asyncio.timeout(10):
                                targets = (await browser.send("Target.getTargets"))["targetInfos"]
                            self.metrics.tabs.labels(self.name).set(sum(t["type"] == "page" for t in targets))
                            await asyncio.sleep(1)
                    finally:
                        self.browser = None
                        for connection in self.connections.values():
                            await connection.bind(None)
                        self.metrics.tabs.labels(self.name).set(0)
            except CDPError, WebSocketException, OSError:
                logger.warning("profile=%s lost Chrome connection", self.name)
            await asyncio.sleep(1)
