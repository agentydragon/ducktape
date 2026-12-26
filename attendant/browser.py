"""One independent, supervised Chrome and X display per persistent profile."""

import asyncio
import logging
import os
import shutil
import signal
import time
from collections.abc import AsyncIterator, Iterator
from contextlib import asynccontextmanager, contextmanager, suppress
from pathlib import Path

import psutil
from filelock import FileLock

from attendant.config import Preferences
from attendant.connection import Connection
from attendant.metrics import Metrics, Usage
from attendant.webauthn.relay import KeyRelay, listen

logger = logging.getLogger(__name__)

_TICKET_SECONDS = 20
_RECONNECT_SECONDS = 30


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


class Profile:
    def __init__(self, name: str, directory: Path, metrics: Metrics) -> None:
        self.name = name
        self.directory = directory
        self.metrics = metrics
        self.viewing = False
        self._handback: asyncio.TimerHandle | None = None
        self.keys = KeyRelay(self._event)
        self.ticket: tuple[str, float] | None = None
        self.busy = False
        self.preference_path = directory / ".attendant.json"
        self.preferences = Preferences.load(self.preference_path)
        self.connections: dict[str, Connection] = {}
        self.display: str | None = None
        self.changed = asyncio.Event()
        self.reset_failed = False
        metrics.running.labels(name).set_function(lambda: float(self.preferences.running))
        metrics.controller.labels(name).set_function(lambda: float(self.keys.connected.is_set()))
        metrics.restarts.labels(name)
        metrics.up.labels(name)

    @property
    def ready(self) -> bool:
        return (
            self.display is not None
            and self.preferences.running
            and not self.preferences.reset_pending
            and not self.changed.is_set()
        )

    def _event(self, event: dict[str, object]) -> None:
        match event:
            case {"type": "permission" | "disconnected"}:
                for connection in self.connections.values():
                    connection.configure()
                self.reconcile_tabs()
            case {"type": "state", "name": str(name)} if name in self.connections and self.ready:
                self.connections[name].observe(event)
            case {"type": "tabs", "count": int(count)}:
                self.metrics.tabs.labels(self.name).set(count)

    def reconcile_tabs(self) -> None:
        # Queue this after all configure commands, including on extension reconnect.
        if not self.viewing and self._handback is None and self.keys.scripts_allowed is not None:
            self.keys.notify("reconcile")

    def _cancel_handback(self) -> None:
        if self._handback is not None:
            self._handback.cancel()
            self._handback = None
        self.ticket = None

    def reserve_desktop(self, ticket: str) -> None:
        # Sign in can open a window before the WebSocket connects.
        self._defer_handback(_TICKET_SECONDS)
        self.ticket = ticket, time.monotonic() + _TICKET_SECONDS

    def _defer_handback(self, seconds: int) -> None:
        self._cancel_handback()
        self._handback = asyncio.get_running_loop().call_later(seconds, self._hand_back)

    def _hand_back(self) -> None:
        self._handback = None
        self.ticket = None
        self.reconcile_tabs()

    def attach_desktop(self) -> None:
        self._cancel_handback()
        self.viewing = True

    def detach_desktop(self, *, finished: bool) -> None:
        self.keys.disconnect()
        self.viewing = False
        if finished:
            self._hand_back()
        else:
            self._defer_handback(_RECONNECT_SECONDS)

    def change(self, action: str) -> bool:
        if (
            self.busy
            or self.viewing
            or (self.preferences.reset_pending and not (action == "reset" and self.reset_failed))
        ):
            return False
        if action == "reset":
            self.preferences.reset_pending = True
            self.reset_failed = False
            for name in self.connections:
                self.preferences.enabled[name] = False
        else:
            running = action == "start"
            if running == self.preferences.running:
                return True
            self.preferences.running = running
        self.preferences.save(self.preference_path)
        self._cancel_handback()
        self.changed.set()
        return True

    def _erase(self) -> None:
        # The supervisor has reaped the entire process group and still owns
        # the directory lock. Do not follow Chrome's Singleton* symlinks.
        for child in self.directory.iterdir():
            if child.name in (".attendant.json", ".attendant.lock"):
                continue
            if child.is_symlink() or not child.is_dir():
                child.unlink(missing_ok=True)
            else:
                shutil.rmtree(child)

    @contextmanager
    def claim(self) -> Iterator[None]:
        self.directory.mkdir(mode=0o700, parents=True, exist_ok=True)
        if self.directory.is_symlink():
            raise ValueError("Profile directory cannot be a symlink")
        with FileLock(self.directory / ".attendant.lock", timeout=0):
            # Attendant exclusively owns this profile. After pod replacement the
            # old hostname in SingletonLock prevents Chrome from starting, even
            # though its socket in the previous pod's private /tmp is gone.
            lock = self.directory / "SingletonLock"
            socket = self.directory / "SingletonSocket"
            if lock.is_symlink() and socket.is_symlink():
                try:
                    socket.stat()
                except FileNotFoundError:
                    logger.info("profile=%s removing stale Chrome lock", self.name)
                    lock.unlink(missing_ok=True)
            yield

    async def supervise(self, *, sandbox: bool) -> None:
        while True:
            self.changed.clear()
            if self.preferences.reset_pending:
                try:
                    await asyncio.to_thread(self._erase)
                    clean = self.preferences.model_copy(update={"reset_pending": False})
                    clean.save(self.preference_path)
                    self.preferences.reset_pending = False
                except OSError:
                    logger.exception("profile=%s could not delete browser data", self.name)
                    self.reset_failed = True
                    await self.changed.wait()
                    continue
            if not self.preferences.running:
                await self.changed.wait()
                continue
            try:
                await self._run(sandbox=sandbox)
            except (OSError, RuntimeError, psutil.Error, TimeoutError) as exc:
                logger.warning("profile=%s browser failure=%s", self.name, type(exc).__name__)
            if not self.changed.is_set():
                with suppress(TimeoutError):
                    await asyncio.wait_for(self.changed.wait(), 2)
            self.metrics.restarts.labels(self.name).inc()

    async def _run(self, *, sandbox: bool) -> None:
        started = time.monotonic()
        (self.directory / "DevToolsActivePort").unlink(missing_ok=True)
        async with _process("Xvfb", "-displayfd", "1", "-nolisten", "tcp", "-screen", "0", "1280x800x24") as x:
            assert x.stdout is not None
            number = (await asyncio.wait_for(x.stdout.readline(), 10)).strip()
            if not number.isdigit():
                raise RuntimeError("Xvfb failed to allocate a display")
            async with (
                listen({self.name: self.keys}, enroll=True) as key_socket,
                _process(
                    "/opt/google/chrome/chrome",
                    f"--user-data-dir={self.directory}",
                    "--no-first-run",
                    "--window-size=1260,760",
                    "--no-default-browser-check",
                    "--disable-dev-shm-usage",
                    *([] if sandbox else ["--no-sandbox"]),
                    "about:blank",
                    display=f":{number.decode('ascii')}",
                    key_socket=key_socket,
                ) as chrome,
            ):
                usage = Usage(chrome.pid)
                self.metrics.startup.labels(self.name).observe(time.monotonic() - started)
                self.metrics.up.labels(self.name).set(1)
                self.display = f":{number.decode('ascii')}"
                try:
                    while not self.changed.is_set() and chrome.returncode is None and x.returncode is None:
                        self.metrics.uptime.labels(self.name).set(time.monotonic() - started)
                        rss, cpu = await asyncio.to_thread(usage.sample)
                        self.metrics.memory.labels(self.name).set(rss)
                        self.metrics.cpu.labels(self.name).inc(cpu)
                        with suppress(TimeoutError):
                            await asyncio.wait_for(self.changed.wait(), 1)
                finally:
                    self.display = None
                    self._cancel_handback()
                    for gauge in (self.metrics.up, self.metrics.uptime, self.metrics.memory, self.metrics.tabs):
                        gauge.labels(self.name).set(0)
