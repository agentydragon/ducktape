"""Retain live Sandbox logs after kubelet or a launcher removes their paths."""

import logging
import os
import shutil
import threading
import time
from collections.abc import Callable, Iterator
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack, contextmanager
from dataclasses import dataclass
from pathlib import Path
from typing import BinaryIO

logger = logging.getLogger(__name__)


@dataclass(frozen=True)
class LogFile:
    path: Path
    directory: Path
    suffix: str = ".cri.log"
    mutable: bool = False


def runtime_logs(log_root: Path, namespace: str, destination: Path) -> Iterator[LogFile]:
    for path in log_root.glob(f"{namespace}_*/environment-runtime/*.log*"):
        yield LogFile(path, destination / "runtimes" / path.parent.parent.name)


def systemd_journals(storage_root: Path, namespace: str, destination: Path) -> Iterator[LogFile]:
    for path in storage_root.glob(f"pvc-*_{namespace}_*-state/systemd-journal/*/*.journal*"):
        yield LogFile(path, destination / "journals" / path.parents[2].name / path.parent.name, suffix="", mutable=True)


def _copy(logs: Callable[[], Iterator[LogFile]], stop: threading.Event) -> None:
    # Open descriptors keep the last bytes readable after suspend/delete unlinks the source.
    opened: set[tuple[int, int]] = set()
    streams: list[tuple[BinaryIO, BinaryIO]] = []
    journals: list[tuple[BinaryIO, BinaryIO]] = []
    journal_snapshot_at = 0.0
    with ExitStack() as files:
        while True:
            for log in logs():
                _retain(log, opened, journals if log.mutable else streams, files)
            for reader, writer in streams:
                shutil.copyfileobj(reader, writer)
                writer.flush()
            finished = stop.is_set()
            if finished or time.monotonic() >= journal_snapshot_at:
                # Journal headers and entries change in place. Refresh whole files while the
                # test runs too, so a killed driver leaves more than its initial snapshot.
                for reader, writer in journals:
                    reader.seek(0)
                    writer.seek(0)
                    shutil.copyfileobj(reader, writer)
                    writer.truncate()
                    writer.flush()
                journal_snapshot_at = time.monotonic() + 1
            if finished:
                return
            stop.wait(0.1)


def _retain(
    log: LogFile, opened: set[tuple[int, int]], streams: list[tuple[BinaryIO, BinaryIO]], files: ExitStack
) -> None:
    path = log.path
    try:
        source = path.open("rb")
    except FileNotFoundError:
        # kubelet may remove a launcher between directory enumeration and open.
        return
    with source:
        stat = os.fstat(source.fileno())
        identity = (stat.st_dev, stat.st_ino)
        if identity in opened:
            return
        target = log.directory / f"{identity[1]}-{path.name}{log.suffix}"
        target.parent.mkdir(parents=True, exist_ok=True)
        # dup the open descriptor, retaining the inode even if its pathname disappears.
        retained = files.enter_context(os.fdopen(os.dup(source.fileno()), "rb", buffering=0 if log.mutable else -1))
        writer = files.enter_context(target.open("wb"))
        streams.append((retained, writer))
        if log.mutable:
            # An initial snapshot also leaves evidence if the test driver is killed outright.
            shutil.copyfileobj(retained, writer)
            writer.flush()
        opened.add(identity)


@contextmanager
def capture(logs: Callable[[], Iterator[LogFile]]) -> Iterator[None]:
    """Collect newly discovered logs and drain open files when the test finishes."""
    stop = threading.Event()
    with ThreadPoolExecutor(max_workers=1, thread_name_prefix="guest-logs") as executor:
        copying = executor.submit(_copy, logs, stop)
        try:
            yield
        except BaseException:
            stop.set()
            try:
                copying.result()
            except Exception:
                logger.exception("Could not finish retaining guest logs while unwinding a failure")
            raise
        finally:
            stop.set()
        copying.result()
