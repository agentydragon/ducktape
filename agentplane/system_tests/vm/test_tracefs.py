"""Concurrent collectors share one tracefs mount and retain mount failures."""

import subprocess
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from unittest.mock import patch

import pytest
import pytest_bazel

from agentplane.system_tests.vm import tracefs


def test_tracefs_control_write_neither_appends_nor_truncates(tmp_path: Path) -> None:
    # O_TRUNC removes unrelated kernel probes; O_APPEND is rejected by tracefs.
    control = tmp_path / "test-uprobe-events"
    control.write_text("123456")
    tracefs.write_control(control, "0")
    assert control.read_text() == "0\n3456"


def test_concurrent_collectors_mount_once(tmp_path: Path) -> None:
    def mount(*args: object, **kwargs: object) -> None:
        (tmp_path / "uprobe_events").touch()

    with (
        patch.object(tracefs.subprocess, "run", side_effect=mount) as mounting,
        ThreadPoolExecutor(max_workers=2) as workers,
    ):
        list(workers.map(tracefs.ensure_mounted, [tmp_path, tmp_path]))
    assert mounting.call_count == 1


def test_mount_failure_reaches_collector(tmp_path: Path) -> None:
    with (
        patch.object(tracefs.subprocess, "run", side_effect=subprocess.CalledProcessError(1, "mount")),
        pytest.raises(subprocess.CalledProcessError),
    ):
        tracefs.ensure_mounted(tmp_path)


if __name__ == "__main__":
    pytest_bazel.main()
