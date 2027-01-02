"""Shared tracefs controls for concurrent VM diagnostic collectors."""

import os
import subprocess
import threading
from pathlib import Path

_mount_lock = threading.Lock()


def ensure_mounted(root: Path) -> None:
    # Both observers start at domain discovery. Independent locks can stack
    # mounts and hide one collector's instance from its cleanup path.
    with _mount_lock:
        if not (root / "uprobe_events").exists():
            subprocess.run(["mount", "-t", "tracefs", "tracefs", str(root)], check=True, capture_output=True, timeout=2)


def write_control(path: Path, value: str) -> None:
    # O_TRUNC on uprobe_events removes every dynamic probe; tracefs rejects O_APPEND.
    with os.fdopen(os.open(path, os.O_WRONLY), "w") as stream:
        stream.write(value + "\n")
