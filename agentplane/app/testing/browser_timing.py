"""What a browser test's page and its machine were busy with, for a failure that hit a time limit.

`write` saves the page's storage steps and long tasks (browser_timing.js); `sample_machine` saves the
machine's CPU counters. Both carry epoch times, so they line up with the trace and the proxy log."""

import asyncio
import json
import logging
import threading
import time
from collections.abc import Iterator
from contextlib import contextmanager
from pathlib import Path

from playwright.async_api import Error as PlaywrightError, Page
from python.runfiles import Runfiles

logger = logging.getLogger(__name__)


def script_path() -> Path:
    return Runfiles.CreateOrRaise().root() / "ducktape/agentplane/app/testing/browser_timing.js"


async def write(page: Page, path: Path) -> None:
    """The current document's timings, one JSON object per line. A reload starts a new record."""
    try:
        entries = await page.evaluate("() => window.__browserTiming?.() ?? []")
    except PlaywrightError:
        logger.warning("the page's timings could not be read", exc_info=True)
        return
    await asyncio.to_thread(path.write_text, "".join(json.dumps(entry) + "\n" for entry in entries))


@contextmanager
def sample_machine(path: Path, interval: float = 0.5) -> Iterator[None]:
    """Record the machine's CPU counters; `iowait` and `steal` separate slow storage from a slow host.

    Its own thread keeps sampling when the test's event loop stalls."""
    done = threading.Event()

    def sample() -> None:
        with path.open("w") as output:
            while not done.is_set():
                # Cumulative ticks: user nice system idle iowait irq softirq steal guest guest_nice.
                _, *ticks = Path("/proc/stat").read_text().splitlines()[0].split()
                output.write(json.dumps({"at": time.time() * 1000, "cpu_ticks": [int(tick) for tick in ticks]}) + "\n")
                done.wait(interval)

    sampler = threading.Thread(target=sample, name="machine-timing", daemon=True)
    sampler.start()
    try:
        yield
    finally:
        done.set()
        sampler.join()
