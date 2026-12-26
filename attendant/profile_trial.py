"""In-container experiment. Only synthetic profiles in the disposable test image."""

import asyncio
import base64
import json
import shutil
from collections import Counter
from contextlib import AsyncExitStack
from pathlib import Path
from statistics import median

import psutil

from attendant.browser import Profile, _process
from attendant.config import load_config
from attendant.connection import Connection
from attendant.metrics import Metrics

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
                if "--type=" not in command:
                    browsers += 1
                    name = "browser"
                elif "--type=renderer" in command:
                    name = "renderer"
                elif "--type=gpu-process" in command:
                    name = "gpu"
            for line in Path(f"/proc/{proc.pid}/smaps_rollup").read_text().splitlines():
                if line.startswith("Pss:"):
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
        self.observed = asyncio.Event()

    def _event(self, event: dict[str, object]) -> None:
        super()._event(event)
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


async def exercise(*, shared: bool, reverse: bool) -> None:
    metrics = Metrics()
    profiles = []
    async with AsyncExitStack() as stack:
        screen = await display(stack) if shared else None
        order = list(enumerate(CONFIG.profiles))
        if reverse:
            order.reverse()
        for i, name in order:
            profile = TrialProfile(name, metrics)
            profiles.append(profile)
            profile.display = screen or await display(stack)
            for ident, cfg in CONFIG.connections.items():
                if cfg.profile == name:
                    profile.connections[ident] = Connection(
                        ident,
                        cfg,
                        CONFIG.providers[cfg.provider],
                        profile.preferences,
                        profile.preference_path,
                        profile.keys,
                    )
            socket = await stack.enter_async_context(profile.keys.listen())
            directory = ROOT / ("shared" if shared else name)
            slot = f"Profile {i}" if shared and i else "Default"
            if shared:
                # Test-only. Launch one window at a time, giving each new controller
                # its own listener. This cannot route arbitrary reconnects.
                link = ROOT / "next"
                link.unlink(missing_ok=True)
                link.symlink_to(socket)
                socket = str(link)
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
                    "about:blank",
                    display=profile.display,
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
            if shared and len(profiles) > 1:
                assert await asyncio.wait_for(process.wait(), 5) == 0
            print("verified", slot, name, flush=True)
        await asyncio.sleep(4)
        samples = []
        for _ in range(3):
            for p in profiles:
                await check(p)
                assert metrics.registry.get_sample_value("attendant_tabs", {"profile": p.name}) == len(p.connections)
            samples.append(sample(1 if shared else len(profiles)))
            await asyncio.sleep(1)
        print(
            json.dumps(
                {
                    "shared": shared,
                    "reverse": reverse,
                    "median_kib": median(sum(s.values()) for s in samples),
                    "pss_kib": samples,
                }
            ),
            flush=True,
        )


async def main() -> None:
    # The API acknowledges stop before Chrome finishes flushing the profile.
    for _ in range(50):
        if not sample():
            break
        await asyncio.sleep(0.2)
    else:
        raise RuntimeError(f"Browser processes still running: {sample()}")
    names = list(CONFIG.profiles)
    shared = ROOT / "shared"
    shared.mkdir()
    shutil.copyfile(ROOT / names[0] / "Local State", shared / "Local State")
    for i, name in enumerate(names):
        shutil.copytree(ROOT / name / "Default", shared / (f"Profile {i}" if i else "Default"), symlinks=True)
    # Counterbalance launch order and re-open the original directories last.
    for reverse in (False, True):
        for combined in (True, False) if reverse else (False, True):
            await exercise(shared=combined, reverse=reverse)


if __name__ == "__main__":
    asyncio.run(main())
