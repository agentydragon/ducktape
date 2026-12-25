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
from playwright.async_api import Browser, Error as PlaywrightError, Playwright

from attendant.config import Preferences
from attendant.connection import Connection
from attendant.metrics import Metrics, Usage

logger = logging.getLogger(__name__)


@asynccontextmanager
async def _process(*args: str, display: str | None = None) -> AsyncIterator[asyncio.subprocess.Process]:
    env = os.environ.copy()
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
        self._resume_at: float | None = None
        self.ticket: tuple[str, float] | None = None
        self.busy = False
        self.restarting = False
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
    def resume_in(self) -> int | None:
        if self._resume_at is None:
            return None
        return max(0, math.ceil(self._resume_at - time.monotonic()))

    def set_viewing(self, active: bool) -> None:
        self.viewing = active
        if self.preferences.manual_login is not None:
            # A reload or a short network loss should leave time to reconnect.
            self._resume_at = None if active else time.monotonic() + 15

    def switch_login(self, connection: str | None) -> bool:
        # Do not interrupt a desktop, debugger or in-flight request. Block new
        # work immediately, before the supervisor starts draining the browser.
        if self.restarting or self.viewing or self.attached or self.busy:
            return False
        if (self.preferences.manual_login is None) == (connection is None):
            return False
        updated = self.preferences.model_copy(update={"manual_login": connection})
        updated.save(self.preference_path)
        self.preferences.manual_login = connection
        self._resume_at = None
        self.ticket = None
        self.restarting = True
        return True

    async def window(self, url: str) -> None:
        if self.browser is None:
            raise RuntimeError("Unavailable browser")
        session = await self.browser.new_browser_cdp_session()
        try:
            await session.send("Target.createTarget", {"url": url, "newWindow": True})
        finally:
            await session.detach()

    def claim(self) -> FileLock:
        self.directory.mkdir(mode=0o700, parents=True, exist_ok=True)
        return FileLock(self.directory / ".attendant.lock", timeout=0)

    async def supervise(self, playwright: Playwright, *, sandbox: bool) -> None:
        while True:
            try:
                await self._run(playwright, sandbox=sandbox)
            except (OSError, RuntimeError, PlaywrightError, psutil.Error) as exc:
                # Playwright exceptions can include the private websocket URL.
                reason = type(exc).__name__ if isinstance(exc, PlaywrightError) else repr(exc)
                logger.warning("profile=%s browser failure=%s", self.name, reason)
            if not self.restarting:
                await asyncio.sleep(2)
            self.metrics.restarts.labels(self.name).inc()

    async def _run(self, playwright: Playwright, *, sandbox: bool) -> None:
        self.restarting = False
        started = time.monotonic()
        manual = self.preferences.manual_login
        url = "about:blank"
        if manual is not None and manual in self.connections:
            cfg = self.connections[manual].provider
            url = str(cfg.login_url or cfg.url)
        debugging = ["--remote-debugging-address=127.0.0.1", "--remote-debugging-port=0"]
        port_file = self.directory / "DevToolsActivePort"
        await asyncio.to_thread(port_file.unlink, missing_ok=True)
        async with _process("Xvfb", "-displayfd", "1", "-nolisten", "tcp", "-screen", "0", "1280x800x24") as x:
            assert x.stdout is not None
            number = (await asyncio.wait_for(x.stdout.readline(), 10)).strip()
            if not number.isdigit():
                raise RuntimeError("Xvfb failed to allocate a display")
            async with _process(
                "/opt/google/chrome/chrome",
                f"--user-data-dir={self.directory}",
                *(debugging if manual is None else []),
                "--no-first-run",
                "--window-size=1260,760",
                "--no-default-browser-check",
                "--disable-dev-shm-usage",
                *([] if sandbox else ["--no-sandbox"]),
                url,
                display=f":{number.decode('ascii')}",
            ) as chrome:
                endpoint = await asyncio.wait_for(_endpoint(port_file, chrome), 20) if manual is None else None
                # The desktop and debugger belong to Chrome. Replacing the
                # Playwright client must not close owner windows or drop VNC.
                usage = Usage(chrome.pid)
                ready = time.monotonic()
                self.metrics.startup.labels(self.name).observe(ready - started)
                self.metrics.up.labels(self.name).set(1)
                # Recover without operator intervention if a viewer never arrives,
                # including a service restart during manual sign-in.
                if manual is not None and self._resume_at is None and not self.viewing:
                    self._resume_at = time.monotonic() + 120
                self.endpoint = endpoint
                self.display = f":{number.decode('ascii')}"
                controller = asyncio.create_task(self._manage(playwright, endpoint)) if endpoint else None
                try:
                    while not self.restarting and chrome.returncode is None and x.returncode is None:
                        if self.resume_in == 0 and self.switch_login(None):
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
                    # Close the process only when the whole profile is stopping.
                    # Chrome must flush its writes and release its singleton.
                    if endpoint and chrome.returncode is None:
                        with suppress(PlaywrightError, TimeoutError, OSError):
                            async with asyncio.timeout(4):
                                async with await playwright.chromium.connect_over_cdp(endpoint, no_defaults=True) as b:
                                    session = await b.new_browser_cdp_session()
                                    await session.send("Browser.close")
                                    await chrome.wait()

    async def _manage(self, playwright: Playwright, endpoint: str) -> None:
        while True:
            try:
                async with await playwright.chromium.connect_over_cdp(
                    endpoint, no_defaults=True, timeout=10000
                ) as browser:
                    context = browser.contexts[0]
                    self.browser = browser
                    try:
                        for connection in self.connections.values():
                            await connection.bind(context)
                        while browser.is_connected():
                            self.metrics.tabs.labels(self.name).set(len(context.pages))
                            await asyncio.sleep(1)
                    finally:
                        self.browser = None
                        for connection in self.connections.values():
                            await connection.bind(None)
                        self.metrics.tabs.labels(self.name).set(0)
            except PlaywrightError:
                # Playwright exceptions can include the private websocket URL.
                logger.warning("profile=%s could not attach to Chrome", self.name)
            await asyncio.sleep(1)
