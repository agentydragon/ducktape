"""Exercise the pin sync retry loop against an isolated local Git remote."""

import os
import subprocess
from pathlib import Path

import pytest
import pytest_bazel
import yaml
from python.runfiles import Runfiles


def git(repo: Path, *args: str) -> str:
    return subprocess.run(["git", "-C", str(repo), *args], capture_output=True, text=True, check=True).stdout.strip()


def advance_writer_script(real_git: str) -> str:
    return f"""
set -euo pipefail
{real_git} -C "$WRITER" config user.name Test
{real_git} -C "$WRITER" config user.email test@example.invalid
printf 'new source\\n' > "$WRITER/source.py"
{real_git} -C "$WRITER" add source.py
{real_git} -C "$WRITER" commit -m 'devel advances during pin sync'
{real_git} -C "$WRITER" push origin devel
"""


@pytest.mark.parametrize("advance_at", ["never", "sync", "push", "receive", "auth"])
def test_sync_recomputes_after_devel_advances(tmp_path: Path, monkeypatch: pytest.MonkeyPatch, advance_at: str) -> None:
    monkeypatch.setenv("GIT_CONFIG_GLOBAL", "/dev/null")
    monkeypatch.setenv("GIT_CONFIG_NOSYSTEM", "1")
    real_git = subprocess.run(["which", "git"], capture_output=True, text=True, check=True).stdout.strip()

    origin = tmp_path / "origin.git"
    origin.mkdir()
    git(origin, "init", "--bare", "--initial-branch=devel")
    writer = tmp_path / "writer"
    git(origin, "clone", str(origin), str(writer))
    git(writer, "config", "user.name", "Test")
    git(writer, "config", "user.email", "test@example.invalid")
    (writer / "nix").mkdir()
    (writer / "nix/artifact-pins.json").write_text("old pin\n")
    git(writer, "add", ".")
    git(writer, "commit", "-m", "base")
    git(writer, "push", "origin", "devel")
    initial_source = git(writer, "rev-parse", "HEAD")

    runner = tmp_path / "runner"
    git(origin, "clone", str(origin), str(runner))
    git(runner, "config", f"url.{origin}.insteadOf", "https://x-access-token:test@github.com/test/repo.git")

    workspace = Runfiles.CreateOrRaise().root() / "ducktape"
    workflow = yaml.safe_load((workspace / ".github/workflows/sync-pins.yml").read_text())
    sync_step = workflow["jobs"]["sync"]["steps"][-1]
    assert sync_step["run"] == "pip install uv\ndevinfra/ci/sync_and_push_pins.sh\n"
    script = workspace / "devinfra/ci/sync_and_push_pins.sh"

    fake_bin = tmp_path / "bin"
    fake_bin.mkdir()
    uv = fake_bin / "uv"
    uv.write_text(
        f"""#!/usr/bin/env bash
set -euo pipefail
source_commit="$4"
printf '%s\\n' "$source_commit" >> "$SYNC_SOURCE_LOG"
subject=$({real_git} -C "$PWD" log -1 --format=%s HEAD)
if [[ "$subject" == "chore: sync artifact pins ("* ]]; then
  pin_source=$({real_git} -C "$PWD" rev-parse HEAD^)
else
  pin_source=$source_commit
fi
printf 'pin for %s\\n' "$pin_source" > nix/artifact-pins.json
printf 'updated=workspace-gc-native\\n' >> "$GITHUB_OUTPUT"
if [[ "$ADVANCE_AT" == "sync" && ! -e "$SYNC_ADVANCED" ]]; then
  {advance_writer_script(real_git)}
  touch "$SYNC_ADVANCED"
fi
"""
    )
    uv.chmod(0o755)

    git_wrapper = fake_bin / "git"
    git_wrapper.write_text(
        f"""#!/usr/bin/env bash
set -euo pipefail
if [[ "$1" == "push" && "$ADVANCE_AT" == "push" && ! -e "$PUSH_ADVANCED" ]]; then
  {advance_writer_script(real_git)}
  touch "$PUSH_ADVANCED"
fi
if [[ "$1" == "push" && "$ADVANCE_AT" == "receive" && ! -e "$PUSH_ADVANCED" ]]; then
  {advance_writer_script(real_git)}
  touch "$PUSH_ADVANCED"
  actual=$({real_git} -C "$WRITER" rev-parse HEAD)
  expected=$({real_git} -C "$PWD" rev-parse HEAD^)
  printf '!\\tHEAD:refs/heads/devel\\t[remote rejected] (failed to update ref)\\n' >&2
  printf "error: cannot lock ref 'refs/heads/devel': is at %s but expected %s\\n" "$actual" "$expected" >&2
  exit 1
fi
if [[ "$1" == "push" && "$ADVANCE_AT" == "auth" ]]; then
  echo "fatal: Authentication failed for 'https://x-access-token:test@github.com/test/repo.git'" >&2
  exit 128
fi
exec {real_git} "$@"
"""
    )
    git_wrapper.chmod(0o755)

    env = os.environ | {
        "PATH": f"{fake_bin}:{os.environ['PATH']}",
        "WRITER": str(writer),
        "APP_TOKEN": "test",
        "APP_SLUG": "test",
        "APP_USER_ID": "1",
        "GITHUB_REPOSITORY": "test/repo",
        "ADVANCE_AT": advance_at,
        "SYNC_SOURCE_LOG": str(tmp_path / "sync-sources"),
        "SYNC_ADVANCED": str(tmp_path / "sync-advanced"),
        "PUSH_ADVANCED": str(tmp_path / "push-advanced"),
        "RUNNER_TEMP": str(tmp_path),
    }
    result = subprocess.run(["bash", str(script)], cwd=runner, env=env, capture_output=True, text=True, check=False)
    if advance_at == "auth":
        assert result.returncode != 0
        assert "x-access-token:test@" not in result.stdout + result.stderr
        assert git(origin, "rev-parse", "devel") == initial_source
        assert len((tmp_path / "sync-sources").read_text().splitlines()) == 1
        return

    assert result.returncode == 0, result.stdout + result.stderr

    final_source = git(writer, "rev-parse", "HEAD")
    expected_source = final_source if advance_at != "never" else initial_source
    committed_pins = git(origin, "show", "devel:nix/artifact-pins.json")
    assert committed_pins == f"pin for {expected_source}"
    assert git(origin, "log", "-1", "--format=%s", "devel") == "chore: sync artifact pins (workspace-gc-native)"
    sources = (tmp_path / "sync-sources").read_text().splitlines()
    assert sources[0] == initial_source
    assert len(sources) == (2 if advance_at != "never" else 1)
    if advance_at != "never":
        assert sources[1] == final_source

    pushed_pin_commit = git(origin, "rev-parse", "devel")
    result = subprocess.run(["bash", str(script)], cwd=runner, env=env, capture_output=True, text=True, check=False)
    assert result.returncode == 0, result.stdout + result.stderr
    assert git(origin, "rev-parse", "devel") == pushed_pin_commit
    assert "No pin changes from" in result.stdout


if __name__ == "__main__":
    pytest_bazel.main()
