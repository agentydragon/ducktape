"""In-container experiment. Only synthetic profiles in the disposable test image."""

import asyncio
import base64
import json
import os
import shutil
import socket
from collections import Counter
from contextlib import AsyncExitStack
from pathlib import Path
from statistics import median
from unittest.mock import patch

import psutil

from attendant.browser import CHROME_FEATURE_ARGS, Browser, Profile, _owns_singleton, _process, _wait_for_singleton
from attendant.config import load_config
from attendant.connection import Connection
from attendant.metrics import Metrics
from attendant.webauthn.relay import listen

ROOT = Path("/tmp/trial")
CHROME = "/opt/google/chrome/chrome"
CONFIG = load_config(Path("/config/attendant.yaml"))


def sample(expected_browsers: int | None = None) -> dict[str, int]:
    browsers = 0
    result: Counter[str] = Counter()
    for proc in psutil.process_iter():
        try:
            name = proc.name()
            if name not in {"chrome", "chrome_crashpad", "socat", "Xvfb"}:
                continue
            if name == "chrome":
                command = " ".join(proc.cmdline())
                if "--type=" not in command and "--user-data-dir=" in command:
                    name = "browser"
                elif "--type=renderer" in command:
                    name = "renderer"
                elif "--type=gpu-process" in command:
                    name = "gpu"
            for line in Path(f"/proc/{proc.pid}/smaps_rollup").read_text().splitlines():
                if line.startswith("Pss:"):
                    # An exited process can still have a PID but no command line or memory.
                    if name == "browser":
                        browsers += 1
                    result[name] += int(line.split()[1])
        except FileNotFoundError, ProcessLookupError, psutil.NoSuchProcess:
            continue
    if expected_browsers is not None:
        assert browsers == expected_browsers, (browsers, result)
    return dict(result)


async def display(stack: AsyncExitStack) -> str:
    x = await stack.enter_async_context(
        _process("Xvfb", "-displayfd", "1", "-nolisten", "tcp", "-screen", "0", "1280x800x24")
    )
    assert x.stdout
    return ":" + (await x.stdout.readline()).decode().strip()


class TrialProfile(Profile):
    def __init__(self, name: str, metrics: Metrics) -> None:
        super().__init__(name, ROOT / "control" / name, metrics)
        for ident, cfg in CONFIG.connections.items():
            if cfg.profile == name:
                self.connections[ident] = Connection(
                    ident, cfg, CONFIG.providers[cfg.provider], self.preferences, self.preference_path, self.keys
                )
        self.observed = asyncio.Event()
        self.disconnected = asyncio.Event()

    def _event(self, event: dict[str, object]) -> None:
        super()._event(event)
        if event["type"] == "disconnected":
            self.disconnected.set()
        self.observed.set()


async def check(profile: TrialProfile) -> None:
    async with asyncio.timeout(35):
        while not all(c.is_ready() for c in profile.connections.values()):
            profile.observed.clear()
            await profile.observed.wait()
    for connection in profile.connections.values():
        assert connection.account == profile.name, connection.status()
        assert connection.metadata == {"local": profile.name, "db": profile.name}, connection.status()
        result = await connection.read("/me")
        response = json.loads(result["json"])
        assert response["status"] == 200
        assert base64.b64decode(response["body"]).decode() == profile.name


async def exercise(*, shared: bool, reverse: bool, disable_gpu: bool = False) -> None:
    metrics = Metrics()
    profiles = {name: TrialProfile(name, metrics) for name in CONFIG.profiles}
    async with AsyncExitStack() as stack:
        screen = await display(stack) if shared else None
        order = list(enumerate(CONFIG.profiles))
        if reverse:
            order.reverse()
        relays = {name: profile.keys for name, profile in profiles.items()}
        shared_socket = await stack.enter_async_context(listen(relays)) if shared else None

        async def launch(i: int, name: str) -> None:
            profile = profiles[name]
            screen_id = screen or await display(stack)
            socket = shared_socket or await stack.enter_async_context(listen({name: profile.keys}))
            directory = ROOT / "shared" if shared else ROOT / ".enroll" / name
            slot = f"Profile {i}" if shared and i else "Default"
            process = await stack.enter_async_context(
                _process(
                    CHROME,
                    f"--user-data-dir={directory}",
                    f"--profile-directory={slot}",
                    "--no-first-run",
                    "--window-size=1260,760",
                    "--no-default-browser-check",
                    "--disable-dev-shm-usage",
                    "--no-sandbox",
                    *CHROME_FEATURE_ARGS,
                    *(["--disable-gpu"] if disable_gpu else []),
                    "about:blank",
                    display=screen_id,
                    key_socket=socket,
                )
            )
            try:
                await check(profile)
            except Exception:
                print(
                    "failed",
                    name,
                    slot,
                    process.returncode,
                    profile.keys.connected.is_set(),
                    profile.keys.scripts_allowed,
                    [c.status() for c in profile.connections.values()],
                    flush=True,
                )
                raise
            if shared and name != order[0][1]:
                assert await asyncio.wait_for(process.wait(), 5) == 0
            print("verified", slot, name, flush=True)

        # Start a browser before asking Chrome to open more profiles in it.
        # The rest can connect in any order, including simultaneously.
        await launch(*order[0])
        async with asyncio.TaskGroup() as tasks:
            for i, name in order[1:]:
                tasks.create_task(launch(i, name))
        await asyncio.sleep(4)
        samples = []
        for _ in range(3):
            for p in profiles.values():
                await check(p)
                assert metrics.registry.get_sample_value("attendant_tabs", {"profile": p.name}) == len(p.connections)
            samples.append(sample(1 if shared else len(profiles)))
            await asyncio.sleep(1)
        print(
            json.dumps(
                {
                    "shared": shared,
                    "disable_gpu": disable_gpu,
                    "reverse": reverse,
                    "median_kib": median(sum(s.values()) for s in samples),
                    "pss_kib": samples,
                }
            ),
            flush=True,
        )

        if shared:
            # Drop all native ports together. The same Chrome process must
            # reconnect every extension without depending on window order.
            for profile in profiles.values():
                profile.disconnected.clear()
                assert profile.keys._host
                profile.keys._host.close()
            async with asyncio.timeout(40):
                await asyncio.gather(*(p.disconnected.wait() for p in profiles.values()))
                await asyncio.gather(*(check(p) for p in profiles.values()))
            print("verified simultaneous reconnects", flush=True)


def check_stale_socket() -> None:
    directory = ROOT / "stale"
    directory.mkdir()
    target = directory / "socket"
    (directory / "SingletonSocket").symlink_to(target)
    pid = os.getpid()
    assert not _owns_singleton(directory, pid)
    with socket.socket(socket.AF_UNIX) as listener:
        listener.bind(str(target))
        listener.listen()
        assert not _owns_singleton(directory, pid + 1)
        assert _owns_singleton(directory, pid)
    assert target.is_socket()
    assert not _owns_singleton(directory, pid)


async def check_early_exit(browser: Browser) -> None:
    # Kill the real browser between socket readiness and the next window.
    async def exit_after_listen(directory: Path, chrome: asyncio.subprocess.Process) -> None:
        await _wait_for_singleton(directory, chrome)
        chrome.terminate()
        await asyncio.wait_for(chrome.wait(), 5)

    with patch("attendant.browser._wait_for_singleton", exit_after_listen):
        try:
            await asyncio.wait_for(browser._run(sandbox=False), 35)
        except RuntimeError as exc:
            if "Shared Chrome exited" not in str(exc):
                raise
        else:
            raise AssertionError("Accepted a dead browser")
    assert not browser.ready


async def check_missing_extension(missing: str) -> None:
    metrics = Metrics()
    profiles = {name: TrialProfile(name, metrics) for name in CONFIG.profiles}
    browser = Browser(ROOT / "control", dict(profiles), metrics)
    rejected = asyncio.Event()

    async def reject(name: str, reader: asyncio.StreamReader, host: asyncio.StreamWriter) -> None:
        rejected.set()

    # Reject just one enrolled profile. All peers must keep their identities.
    with browser.claim(), patch.object(profiles[missing].keys, "connect", reject):
        async with asyncio.TaskGroup() as tasks:
            tasks.create_task(browser._run(sandbox=False))
            async with asyncio.timeout(35):
                await rejected.wait()
                await asyncio.gather(*(check(p) for name, p in profiles.items() if name != missing))
                assert browser.ready
            assert not profiles[missing].keys.connected.is_set()
            for connection in profiles[missing].connections.values():
                assert await connection.read("/me") == {"error": "not_ready"}
            browser.changed.set()
    print("verified peers without", missing, flush=True)


async def main() -> None:
    # The API acknowledges stop before Chrome finishes flushing the profile.
    for _ in range(50):
        if not sample():
            break
        await asyncio.sleep(0.2)
    else:
        raise RuntimeError(f"Browser processes still running: {sample()}")
    names = list(CONFIG.profiles)
    # The service seeded the logins in its shared layout. Make the
    # equivalent isolated roots for the control runs before recomposing.
    isolated = ROOT / ".enroll"
    for name in names:
        (isolated / name).mkdir()
        shutil.copyfile(ROOT / ".chrome" / "Local State", isolated / name / "Local State")
        shutil.copytree(ROOT / ".chrome" / f"Profile {name}", isolated / name / "Default", symlinks=True)
    shared = ROOT / "shared"
    shared.mkdir()
    shutil.copyfile(isolated / names[0] / "Local State", shared / "Local State")
    for i, name in enumerate(names):
        shutil.copytree(isolated / name / "Default", shared / (f"Profile {i}" if i else "Default"), symlinks=True)
    # Counterbalance launch order and re-open the original directories last.
    for reverse in (False, True):
        modes = [(False, False), (True, False), (True, True)]
        if reverse:
            modes.reverse()
        for shared_browser, disable_gpu in modes:
            await exercise(shared=shared_browser, reverse=reverse, disable_gpu=disable_gpu)
    # Leave the four closed, independent roots as enrollment inputs. Keep
    # the previous browser offline so it cannot satisfy the final reads.
    (ROOT / "control").mkdir(exist_ok=True)
    (ROOT / ".chrome").rename(ROOT / "control" / ".chrome")
    check_stale_socket()
    metrics = Metrics()
    browser = Browser(ROOT / "control", {name: TrialProfile(name, metrics) for name in names}, metrics)
    with browser.claim():
        await check_early_exit(browser)
    for missing in (names[0], names[-1]):
        await check_missing_extension(missing)


if __name__ == "__main__":
    asyncio.run(main())
