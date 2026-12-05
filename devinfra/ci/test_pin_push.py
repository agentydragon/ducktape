"""Exercise the pin sync retry loop against an isolated local Git remote."""

import base64
import subprocess
from pathlib import Path

import pytest
import pytest_bazel
import yaml
from python.runfiles import Runfiles

from devinfra.ci import sync_pins
from devinfra.ci.artifacts import Pin, Sources


def git(repo: Path, *args: str) -> str:
    return subprocess.check_output(["git", *args], cwd=repo, text=True).strip()


def test_workflow_uses_python_push_mode() -> None:
    workspace = Runfiles.CreateOrRaise().root() / "ducktape"
    workflow = yaml.safe_load((workspace / ".github/workflows/sync-pins.yml").read_text())
    steps = workflow["jobs"]["sync"]["steps"]
    assert steps[0]["with"]["persist-credentials"] is False
    assert "uv run devinfra/ci/sync_pins.py --push" in steps[-1]["run"].splitlines()


@pytest.mark.parametrize("advance_at", ["never", "sync", "push", "receive", "auth", "dirty"])
def test_sync_recomputes_after_devel_advances(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str], advance_at: str
) -> None:
    monkeypatch.setenv("GIT_CONFIG_GLOBAL", "/dev/null")
    monkeypatch.setenv("GIT_CONFIG_NOSYSTEM", "1")
    token = "test-app-private-token"
    monkeypatch.setenv("APP_TOKEN", token)
    monkeypatch.setenv("APP_SLUG", "test")
    monkeypatch.setenv("APP_USER_ID", "1")
    monkeypatch.setenv("GITHUB_REPOSITORY", "test/repo")

    origin = tmp_path / "origin.git"
    origin.mkdir()
    git(origin, "init", "--bare", "--initial-branch=devel")
    writer = tmp_path / "writer"
    git(origin, "clone", str(origin), str(writer))
    git(writer, "config", "user.name", "Test")
    git(writer, "config", "user.email", "test@example.invalid")
    (writer / "nix").mkdir()
    (writer / "nix/artifact-pins.json").write_text(Sources(pins={}).model_dump_json() + "\n")
    git(writer, "add", ".")
    git(writer, "commit", "-m", "base")
    git(writer, "push", "origin", "devel")
    initial_source = git(writer, "rev-parse", "HEAD")

    runner = tmp_path / "runner"
    git(origin, "clone", str(origin), str(runner))
    push_url = "https://github.com/test/repo.git"
    git(runner, "config", f"url.{origin}.insteadOf", push_url)
    pin_file = runner / "nix/artifact-pins.json"
    monkeypatch.setattr(sync_pins, "sources_path", lambda: pin_file)

    checked_sources: list[str] = []

    def advance_writer() -> str:
        (writer / "source.py").write_text("new source\n")
        git(writer, "add", "source.py")
        git(writer, "commit", "-m", "devel advances during pin sync")
        git(writer, "push", "origin", "devel")
        return git(writer, "rev-parse", "HEAD")

    def plan(source_commit: str) -> sync_pins.PinUpdate | None:
        checked_sources.append(source_commit)
        pin_source = source_commit
        if git(runner, "log", "-1", "--format=%s", "HEAD").startswith("chore: sync artifact pins ("):
            pin_source = git(runner, "rev-parse", "HEAD^")
        pins = Sources(pins={"workspace-gc-native": Pin(url=f"pin for {pin_source}", sha256="digest")})
        if advance_at == "sync" and len(checked_sources) == 1:
            advance_writer()
        if pins == Sources.model_validate_json(pin_file.read_text()):
            return None
        return sync_pins.PinUpdate(pins, ["workspace-gc-native"])

    monkeypatch.setattr(sync_pins, "plan_sync", plan)
    run_git = subprocess.run
    encoded = base64.b64encode(f"x-access-token:{token}".encode()).decode()
    pushes = 0

    def run(command, *args, **kwargs):
        nonlocal pushes
        if command[:3] == ["git", "push", "--porcelain"]:
            pushes += 1
            assert command == ["git", "push", "--porcelain", push_url, "HEAD:refs/heads/devel"]
            config_env = kwargs["env"]
            auth = run_git(
                ["git", "config", "--get-urlmatch", "http.extraheader", push_url],
                cwd=runner,
                env=config_env,
                check=True,
                capture_output=True,
                text=True,
            )
            assert auth.stdout.strip() == f"Authorization: Basic {encoded}"
            if advance_at == "auth":
                return subprocess.CompletedProcess(command, 128, f"fatal: Authentication failed ({token}, {encoded})\n")
            if advance_at in {"push", "receive"} and pushes == 1:
                actual = advance_writer()
                if advance_at == "receive":
                    expected = git(runner, "rev-parse", "HEAD^")
                    output = "!\tHEAD:refs/heads/devel\t[remote rejected] (failed to update ref)\n"
                    output += f"error: cannot lock ref 'refs/heads/devel': is at {actual} but expected {expected}\n"
                    return subprocess.CompletedProcess(command, 1, output)
        return run_git(command, *args, **kwargs)

    monkeypatch.setattr(sync_pins.subprocess, "run", run)
    if advance_at == "dirty":
        pin_file.write_text("local edit\n")
        with pytest.raises(SystemExit, match="Refusing to overwrite local changes"):
            sync_pins.main(["--push"])
        assert pin_file.read_text() == "local edit\n"
        assert not checked_sources
        return
    if advance_at == "auth":
        with pytest.raises(SystemExit, match="without a confirmed devel advance"):
            sync_pins.main(["--push"])
        stderr = capsys.readouterr().err
        assert "Authentication failed" in stderr
        assert token not in stderr
        assert encoded not in stderr
        assert git(origin, "rev-parse", "devel") == initial_source
        assert checked_sources == [initial_source]
        return

    sync_pins.main(["--push"])
    final_source = git(writer, "rev-parse", "HEAD")
    expected_source = final_source if advance_at != "never" else initial_source
    committed_pins = Sources.model_validate_json(git(origin, "show", "devel:nix/artifact-pins.json"))
    assert committed_pins.pins["workspace-gc-native"].url == f"pin for {expected_source}"
    assert git(origin, "log", "-1", "--format=%s", "devel") == "chore: sync artifact pins (workspace-gc-native)"
    assert checked_sources == ([initial_source] if advance_at == "never" else [initial_source, final_source])

    pushed_pin_commit = git(origin, "rev-parse", "devel")
    sync_pins.main(["--push"])
    assert git(origin, "rev-parse", "devel") == pushed_pin_commit
    assert "No pin changes from" in capsys.readouterr().out


if __name__ == "__main__":
    pytest_bazel.main()
