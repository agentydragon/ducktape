"""One supervised Chrome and desktop with independent persistent profiles."""

import asyncio
import logging
import os
import shutil
import signal
import socket
import struct
import time
from collections.abc import AsyncIterator, Iterator
from contextlib import AbstractAsyncContextManager, AsyncExitStack, asynccontextmanager, contextmanager, suppress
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
        self.keys = KeyRelay(self._event)
        self.busy = False
        self.interactive = False
        self.preference_path = directory / ".attendant.json"
        self.preferences = Preferences.load(self.preference_path)
        self.connections: dict[str, Connection] = {}
        self.reset_failed = False
        metrics.controller.labels(name).set_function(lambda: float(self.keys.connected.is_set()))

    @property
    def slot(self) -> Path:
        return self.directory.parent / ".chrome" / f"Profile {self.name}"

    @property
    def staging(self) -> Path:
        return self.directory.parent / ".enroll" / self.name

    def _event(self, event: dict[str, object]) -> None:
        match event:
            case {"type": "permission" | "disconnected"}:
                for connection in self.connections.values():
                    connection.configure()
                self.reconcile_tabs()
            case {"type": "state", "name": str(name)} if (
                name in self.connections and not self.preferences.reset_pending
            ):
                self.connections[name].observe(event)
            case {"type": "tabs", "count": int(count)}:
                self.metrics.tabs.labels(self.name).set(count)

    def reconcile_tabs(self) -> None:
        # Queue this after all configure commands, including on extension reconnect.
        if not self.interactive and self.keys.scripts_allowed is not None:
            self.keys.notify("reconcile")

    def erase(self) -> None:
        for path in (self.slot, self.staging):
            if path.exists() or path.is_symlink():
                shutil.rmtree(path)


def _recover_lock(directory: Path) -> None:
    # A replaced pod leaves a lock pointing at a socket in its private /tmp.
    lock = directory / "SingletonLock"
    socket = directory / "SingletonSocket"
    if lock.is_symlink() and socket.is_symlink():
        try:
            socket.stat()
        except FileNotFoundError:
            lock.unlink(missing_ok=True)


def _owns_singleton(directory: Path, pid: int) -> bool:
    # Chrome can leave both singleton symlinks and a dead socket behind.
    # Linux reports the actual listener's PID even if the path was reused.
    credentials = struct.Struct("iII")
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as probe:
        probe.setblocking(False)
        try:
            probe.connect(str(directory / "SingletonSocket"))
        except FileNotFoundError, ConnectionRefusedError, BlockingIOError:
            return False
        peer: int = credentials.unpack(probe.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, credentials.size))[0]
        return peer == pid


async def _wait_for_singleton(directory: Path, chrome: asyncio.subprocess.Process) -> None:
    async with asyncio.timeout(30):
        while chrome.returncode is None:
            if _owns_singleton(directory, chrome.pid):
                return
            await asyncio.sleep(0.05)
    raise RuntimeError("Chrome exited before opening its profile socket")


# Apply to enrollment too. Chrome can start downloading models before
# the extension connects. Leave the component updater and Safe Browsing on.
CHROME_FEATURE_ARGS = (
    "--disable-speech-api",
    # Chrome 159 gates the unprefixed API separately from --disable-speech-api.
    "--disable-blink-features=UnprefixedSpeechRecognition",
    "--enable-features=WasmTtsEngineAutoInstallDisabled",
    "--disable-features=PreemptiveSodaDownload,OptimizationHints,OptimizationTargetPrediction,"
    "OptimizationGuideModelExecution,OnDeviceModelBackgroundDownload",
)


def _chrome(
    directory: Path, slot: str, display: str, socket: str, *, sandbox: bool
) -> AbstractAsyncContextManager[asyncio.subprocess.Process]:
    return _process(
        "/opt/google/chrome/chrome",
        f"--user-data-dir={directory}",
        f"--profile-directory={slot}",
        "--no-first-run",
        "--window-size=1260,760",
        "--no-default-browser-check",
        "--disable-dev-shm-usage",
        "--disable-gpu",
        *CHROME_FEATURE_ARGS,
        *([] if sandbox else ["--no-sandbox"]),
        "about:blank",
        display=display,
        key_socket=socket,
    )


class Browser:
    def __init__(self, root: Path, profiles: dict[str, Profile], metrics: Metrics) -> None:
        self.root = root
        self.directory = root / ".chrome"
        self.stopped = root / ".stopped"
        self.running = not self.stopped.exists()
        self.profiles = profiles
        self.metrics = metrics
        self.viewing = False
        self._handback: asyncio.TimerHandle | None = None
        self.ticket: tuple[str, float] | None = None
        self.display: str | None = None
        self.changed = asyncio.Event()
        metrics.running.set_function(lambda: float(self.running))

    @property
    def ready(self) -> bool:
        return self.display is not None and self.running and not self.changed.is_set()

    def _cancel_handback(self) -> None:
        if self._handback is not None:
            self._handback.cancel()
            self._handback = None
        self.ticket = None

    def reserve_desktop(self, ticket: str) -> None:
        self._defer_handback(_TICKET_SECONDS)
        self.ticket = ticket, time.monotonic() + _TICKET_SECONDS

    def _defer_handback(self, seconds: int) -> None:
        self._cancel_handback()
        for profile in self.profiles.values():
            profile.interactive = True
        self._handback = asyncio.get_running_loop().call_later(seconds, self._hand_back)

    def _hand_back(self) -> None:
        self._handback = None
        self.ticket = None
        for profile in self.profiles.values():
            profile.interactive = False
            profile.reconcile_tabs()

    def attach_desktop(self) -> None:
        self._cancel_handback()
        self.viewing = True

    def detach_desktop(self, *, finished: bool) -> None:
        for profile in self.profiles.values():
            profile.keys.disconnect()
        self.viewing = False
        if finished:
            self._hand_back()
        else:
            self._defer_handback(_RECONNECT_SECONDS)

    def change(self, action: str, target: Profile | None = None) -> bool:
        if self.viewing or self.ticket or any(p.busy for p in self.profiles.values()):
            return False
        for p in self.profiles.values():
            if p.preferences.reset_pending and not (p is target and p.reset_failed):
                return False
        if action == "reset":
            assert target is not None
            # A Chrome restart can process pending resets even if saving raised.
            # Commit the request before publishing it to the supervisor and connections.
            pending = target.preferences.model_copy(deep=True)
            pending.reset_pending = True
            for name in target.connections:
                pending.enabled[name] = False
            pending.save(target.preference_path)
            target.preferences.enabled = pending.enabled
            target.preferences.reset_pending = True
            target.reset_failed = False
        else:
            running = action == "start"
            if running == self.running:
                return True
            if running:
                self.stopped.unlink(missing_ok=True)
            else:
                self.stopped.touch()
            self.running = running
        self._cancel_handback()
        self.changed.set()
        return True

    @contextmanager
    def claim(self) -> Iterator[None]:
        self.root.mkdir(mode=0o700, parents=True, exist_ok=True)
        with FileLock(self.root / ".attendant.lock", timeout=0):
            for directory in (self.directory, self.root / ".enroll", *(p.directory for p in self.profiles.values())):
                if directory.is_symlink():
                    raise ValueError("Refusing a symlinked profile directory")
                directory.mkdir(mode=0o700, exist_ok=True)
            for profile in self.profiles.values():
                if (profile.directory / "Default").exists() or (profile.directory / "Local State").exists():
                    raise ValueError(f"Stage the existing {profile.name} profile offline before starting shared Chrome")
                staged = profile.staging / "Default"
                if any(path.is_symlink() for path in (profile.slot, profile.staging, staged)):
                    raise ValueError("Refusing a symlinked Chrome profile")
                if profile.slot.exists() and staged.exists():
                    raise ValueError(f"Both shared and staged data exist for {profile.name}")
            _recover_lock(self.directory)
            yield

    async def supervise(self, *, sandbox: bool) -> None:
        while True:
            self.changed.clear()
            for profile in self.profiles.values():
                if not profile.preferences.reset_pending:
                    continue
                try:
                    await asyncio.to_thread(profile.erase)
                    clean = profile.preferences.model_copy(update={"reset_pending": False})
                    clean.save(profile.preference_path)
                    profile.preferences.reset_pending = False
                except OSError:
                    logger.exception("profile=%s could not delete browser data", profile.name)
                    profile.reset_failed = True
            if not self.running or any(p.reset_failed for p in self.profiles.values()):
                await self.changed.wait()
                continue
            try:
                await self._run(sandbox=sandbox)
            except (OSError, RuntimeError, psutil.Error, TimeoutError) as exc:
                logger.warning("browser failure=%s", exc)
            if not self.changed.is_set():
                with suppress(TimeoutError):
                    await asyncio.wait_for(self.changed.wait(), 2)
            self.metrics.restarts.inc()

    async def _enroll(self, profile: Profile, display: str, *, sandbox: bool) -> None:
        # Only this isolated browser is allowed to initialize the stored name.
        # No provider is configured during enrollment. Publish only after exit.
        staging = profile.staging
        staging.mkdir(mode=0o700, exist_ok=True)
        _recover_lock(staging)
        relay = KeyRelay()
        async with (
            listen({profile.name: relay}, enroll=True) as socket,
            _chrome(staging, "Default", display, socket, sandbox=sandbox) as chrome,
        ):
            await asyncio.wait_for(relay.connected.wait(), 30)
        if chrome.returncode not in (0, -signal.SIGTERM):
            raise RuntimeError(f"Failed to close enrollment browser for {profile.name}")
        local_state = self.directory / "Local State"
        if not local_state.exists():
            temporary = self.directory / ".local-state.tmp"
            shutil.copyfile(staging / "Local State", temporary)
            temporary.replace(local_state)
        (staging / "Default").rename(profile.slot)
        shutil.rmtree(staging)

    async def _run(self, *, sandbox: bool) -> None:
        started = time.monotonic()
        _recover_lock(self.directory)
        async with AsyncExitStack() as stack:
            x = await stack.enter_async_context(
                _process("Xvfb", "-displayfd", "1", "-nolisten", "tcp", "-screen", "0", "1280x800x24")
            )
            assert x.stdout is not None
            number = (await asyncio.wait_for(x.stdout.readline(), 10)).strip()
            if not number.isdigit():
                raise RuntimeError("Xvfb failed to allocate a display")
            display = f":{number.decode('ascii')}"
            for profile in self.profiles.values():
                profile.interactive = False
                if not profile.slot.exists():
                    await self._enroll(profile, display, sandbox=sandbox)
                if self.changed.is_set():
                    return
            socket = await stack.enter_async_context(listen({n: p.keys for n, p in self.profiles.items()}))
            first, *others = self.profiles.values()
            chrome = await stack.enter_async_context(
                _chrome(self.directory, first.slot.name, display, socket, sandbox=sandbox)
            )
            # Launch peers as soon as Chrome can receive window requests. A
            # disconnected extension should only affect its own profile.
            await _wait_for_singleton(self.directory, chrome)
            for profile in others:
                if self.changed.is_set():
                    return
                if chrome.returncode is not None:
                    raise RuntimeError("Shared Chrome exited before opening profiles")
                async with _chrome(self.directory, profile.slot.name, display, socket, sandbox=sandbox) as launch:
                    if await asyncio.wait_for(launch.wait(), 10):
                        raise RuntimeError(f"Chrome refused to open {profile.name}")
                if chrome.returncode is not None:
                    raise RuntimeError("Shared Chrome exited while opening profiles")
            usage = Usage(chrome.pid)
            self.metrics.startup.observe(time.monotonic() - started)
            self.metrics.up.set(1)
            self.display = display
            try:
                while not self.changed.is_set() and chrome.returncode is None and x.returncode is None:
                    self.metrics.uptime.set(time.monotonic() - started)
                    rss, cpu = await asyncio.to_thread(usage.sample)
                    self.metrics.memory.set(rss)
                    self.metrics.cpu.inc(cpu)
                    with suppress(TimeoutError):
                        await asyncio.wait_for(self.changed.wait(), 1)
            finally:
                self.display = None
                self._cancel_handback()
                for gauge in (self.metrics.up, self.metrics.uptime, self.metrics.memory):
                    gauge.set(0)
                for name in self.profiles:
                    self.metrics.tabs.labels(name).set(0)
