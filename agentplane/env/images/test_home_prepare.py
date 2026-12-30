"""Create the VM home on the state volume and keep it across reboots."""

from __future__ import annotations

import os
import stat
import subprocess
from pathlib import Path

import pytest
import pytest_bazel
from python.runfiles import Runfiles

HOME_PREPARE = Runfiles.CreateOrRaise().root() / "ducktape/agentplane/env/images/home_prepare"


def _prepare(agent_home: Path) -> subprocess.CompletedProcess[str]:
    return subprocess.run(["sh", HOME_PREPARE, str(agent_home)], check=False, capture_output=True, text=True)


def test_home_prepare_creates_fresh_home_and_preserves_it_on_reboot(tmp_path: Path) -> None:
    agent_home = tmp_path / "home"

    result = _prepare(agent_home)

    assert result.returncode == 0, result.stderr
    assert stat.S_IMODE(agent_home.stat().st_mode) == 0o700
    assert (agent_home.stat().st_uid, agent_home.stat().st_gid) == (os.getuid(), os.getgid())
    (agent_home / "user-state").write_text("retain across restart\n")

    result = _prepare(agent_home)

    assert result.returncode == 0, result.stderr
    assert (agent_home / "user-state").read_text() == "retain across restart\n"


@pytest.mark.parametrize("symlink", [False, True], ids=["file", "symlink"])
def test_home_prepare_refuses_non_directory_and_symlink_paths(tmp_path: Path, symlink: bool) -> None:
    agent_home = tmp_path / "home"
    if symlink:
        outside = tmp_path / "outside"
        outside.mkdir()
        agent_home.symlink_to(outside, target_is_directory=True)
    else:
        agent_home.write_text("keep\n")

    result = _prepare(agent_home)

    assert result.returncode != 0
    if symlink:
        assert agent_home.is_symlink()
    else:
        assert agent_home.read_text() == "keep\n"


if __name__ == "__main__":
    pytest_bazel.main()
