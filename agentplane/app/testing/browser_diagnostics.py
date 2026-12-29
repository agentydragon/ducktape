"""Bounded startup diagnostics for the Session browser fixture."""

import asyncio
import faulthandler
import re
import subprocess
import threading
import time
from collections.abc import Awaitable, Iterator
from contextlib import contextmanager
from pathlib import Path


def record_diagnostic_error(path: Path, error: str) -> None:
    try:
        with path.open("a") as output:
            output.write(error[:1000] + "\n")
    except OSError:
        # Diagnostic I/O must not replace the browser startup result.
        pass


async def before_deadline[T](operation: Awaitable[T], deadline: float) -> T:
    """Do not wait for a CDP command's cancellation cleanup past the diagnostic deadline."""
    task = asyncio.ensure_future(operation)
    task.add_done_callback(lambda finished: None if finished.cancelled() else finished.exception())
    try:
        finished, _ = await asyncio.wait({task}, timeout=max(0, deadline - time.monotonic()))
    except BaseException:
        task.cancel()
        raise
    if task not in finished:
        task.cancel()
        raise TimeoutError("CDP diagnostic deadline expired")
    return task.result()


@contextmanager
def startup_diagnostics(path: Path) -> Iterator[None]:
    """Capture independently of asyncio if browser startup stops making progress.

    Separate watchdog threads sample Python stacks and procps without waiting
    for the event loop. Leave the process-wide faulthandler timer to pytest
    so it can still capture a hang after startup.
    """
    done = threading.Event()
    stack_path = path.with_name(path.stem + "-python-stacks.txt")
    top_path = path.with_name(path.stem + "-top.txt")
    roles_path = path.with_name(path.stem + "-process-roles.txt")
    error_path = path.with_name(path.stem + "-watchdog-error.txt")

    def sample_stacks() -> None:
        try:
            if done.wait(8):
                return
            with stack_path.open("w") as output:
                while not done.is_set():
                    faulthandler.dump_traceback(file=output)
                    done.wait(8)
        except Exception as error:
            record_diagnostic_error(error_path, f"stack watchdog: {type(error).__name__}: {error}")

    def sample_resources() -> None:
        try:
            if done.wait(8):
                return
            # Capture only process identity and Chromium's --type flag. Full command
            # lines may contain test credentials, so they are never written out.
            listing = subprocess.check_output(
                ["ps", "-e", "-o", "pid=,ppid=,stat=,wchan:24=,comm=,args="], text=True, timeout=1
            )
            if done.is_set():
                return
            processes = [line.split(maxsplit=5) for line in listing.splitlines()]
            browser_parents = {fields[1] for fields in processes if len(fields) == 6 and "chrome" in fields[4]}
            with roles_path.open("w") as output:
                output.write(f"capture_time_ns={time.time_ns()}\n")
                for fields in processes:
                    if len(fields) != 6:
                        continue
                    pid, ppid, state, wait_channel, command, arguments = fields
                    if not ("chrome" in command or "node" in command or "python" in command or pid in browser_parents):
                        continue
                    kind = re.search(r"(?:^|\s)--type=([^\s]+)", arguments)
                    role = kind.group(1) if kind else "browser-parent" if pid in browser_parents else "-"
                    output.write(f"{pid} {ppid} {state} {wait_channel} {command} {role}\n")
            if done.is_set():
                return
            with top_path.open("wb") as output:
                process = subprocess.Popen(
                    ["top", "-b", "-n", "8", "-d", "3", "-w", "160"], stdout=output, stderr=subprocess.STDOUT
                )
                try:
                    done.wait(24)
                finally:
                    if process.poll() is None:
                        process.terminate()
                    try:
                        process.wait(timeout=0.5)
                    except subprocess.TimeoutExpired:
                        process.kill()
                        try:
                            process.wait(timeout=0.5)
                        except subprocess.TimeoutExpired:
                            record_diagnostic_error(error_path, f"top PID {process.pid} did not exit after SIGKILL")
        except Exception as error:
            record_diagnostic_error(error_path, f"watchdog: {type(error).__name__}: {error}")

    watchdogs = (
        (threading.Thread(target=sample_stacks, name="browser-startup-stacks", daemon=True), (stack_path,)),
        (
            threading.Thread(target=sample_resources, name="browser-startup-resources", daemon=True),
            (top_path, roles_path),
        ),
    )
    for watchdog, _ in watchdogs:
        watchdog.start()
    try:
        yield
    finally:
        done.set()
        deadline = time.monotonic() + 2
        try:
            for watchdog, artifacts in watchdogs:
                watchdog.join(timeout=max(0, deadline - time.monotonic()))
                if watchdog.is_alive():
                    record_diagnostic_error(error_path, "watchdog thread did not stop within two seconds")
                    # The thread may still hold these descriptors. Unlinking keeps
                    # late writes from escaping the artifact bound.
                    for artifact in artifacts:
                        artifact.unlink(missing_ok=True)
            for artifact in (stack_path, top_path, roles_path):
                if not artifact.exists():
                    continue
                if artifact.stat().st_size == 0:
                    artifact.unlink()
                elif artifact.stat().st_size > 256_000:
                    with artifact.open("r+b") as output:
                        output.truncate(256_000)
        except OSError as error:
            record_diagnostic_error(error_path, f"artifact cleanup: {type(error).__name__}: {error}")
