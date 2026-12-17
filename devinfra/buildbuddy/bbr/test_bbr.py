"""Tests for devinfra.buildbuddy.bbr.

# TODO: Consider adding integration tests that run real `bb remote` on a small
# target and verify metadata (ROLE, TAGS) lands on BuildBuddy via bbapi. These
# would be E2E tests requiring BuildBuddy API access — not worth mocking since
# the value is in verifying the real pipeline. Manual verification done
# 2026-04-12 (invocation 5a95cd6f showed Role=claude-code, Tags=session:...).
"""

import json
import os
import subprocess
import sys
import textwrap
import uuid
from pathlib import Path

import pygit2
import pytest
import pytest_bazel

from devinfra.buildbuddy.bbr import incidents
from devinfra.buildbuddy.bbr.bbr import (
    _STALE_BASE_ERROR_THRESHOLD,
    _bazelrc_args,
    _bb_environment,
    _extract_invocation_id_file,
    build_command,
    check_base_branch_freshness,
    check_remote_fetch_url,
    main,
    recovered_exit_code,
)

BB = "/usr/bin/bb"
USER_INVOCATION_ID = "12345678-1234-1234-1234-123456789abc"


def _make_repo(tmp_path: Path) -> pygit2.Repository:
    """Create a git repo with an initial commit and an origin/devel ref."""
    repo = pygit2.init_repository(str(tmp_path / "repo"))
    sig = pygit2.Signature("test", "test@test.com")
    tree = repo.TreeBuilder().write()
    oid = repo.create_commit("refs/heads/devel", sig, sig, "init", tree, [])
    repo.references.create("refs/remotes/origin/devel", oid)
    repo.create_reference_symbolic("refs/remotes/origin/HEAD", "refs/remotes/origin/devel", False)
    repo.set_head("refs/heads/devel")
    return repo


@pytest.mark.parametrize(
    "url",
    [
        "file:///tmp/repo",
        "FILE:///tmp/repo",
        "/tmp/repo",
        "//tmp/repo",
        "../repo",
        "repo",
        "./repo:copy",
        "/tmp/repo:copy",
    ],
)
def test_local_remote_is_rejected(tmp_path: Path, url: str) -> None:
    repo = _make_repo(tmp_path)
    repo.remotes.create("origin", url)
    error = check_remote_fetch_url(repo)
    assert error is not None
    assert "hosted runner cannot fetch" in error


@pytest.mark.parametrize(
    "url",
    [
        "https://example.com/repo.git",
        "ssh://git@example.com:2222/owner/repo.git",
        "git://example.com/repo.git",
        "git@example.com:owner/repo.git",
        "example.com:repo.git",
        "git@[2001:db8::1]:owner/repo.git",
        "ssh://git@[2001:db8::1]:2222/owner/repo.git",
    ],
)
def test_network_remote_is_accepted(tmp_path: Path, url: str) -> None:
    repo = _make_repo(tmp_path)
    repo.remotes.create("origin", url)
    assert check_remote_fetch_url(repo) is None


def test_selected_remote_overrides_local_origin(tmp_path: Path) -> None:
    repo = _make_repo(tmp_path)
    repo.remotes.create("origin", "file:///tmp/repo")
    repo.remotes.create("network", "https://example.com/repo.git")
    repo.config["buildbuddy.remote-bazel-remote-name"] = "network"
    assert check_remote_fetch_url(repo) is None


def test_local_instead_of_rewrite_is_rejected(tmp_path: Path) -> None:
    repo = _make_repo(tmp_path)
    repo.remotes.create("origin", "https://example.com/repo.git")
    repo.config["url.file:///tmp/mirror/.insteadOf"] = "https://example.com/"
    assert check_remote_fetch_url(repo) is not None


def test_local_remote_fails_before_invocation_creation(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = _make_repo(tmp_path)
    repo.remotes.create("origin", "file:///tmp/repo")
    monkeypatch.chdir(Path(repo.workdir))
    monkeypatch.setattr(sys, "argv", ["bbr", "test", "//foo"])

    def fail_find_bb() -> str:
        raise AssertionError("must reject the remote before preparing a BuildBuddy invocation")

    monkeypatch.setattr("devinfra.buildbuddy.bbr.bbr._find_bb", fail_find_bb)
    with pytest.raises(SystemExit, match="1"):
        main()
    assert "bbr: invocation" not in capsys.readouterr().err


def test_session_bazelrc_flags(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    rc = tmp_path / "bbr.bazelrc"
    monkeypatch.setenv("BBR_BAZELRC", str(rc))
    assert _bazelrc_args() == []
    rc.write_text("# session metadata\n\ncommon --remote_cache_compression\n  \nbuild\ntest --test_output=errors\n")
    assert _bazelrc_args() == ["--remote_cache_compression", "--test_output=errors"]


class TestBuildCommand:
    @pytest.fixture(autouse=True)
    def _environment(self, monkeypatch: pytest.MonkeyPatch) -> None:
        monkeypatch.setattr("devinfra.buildbuddy.bbr.bbr._find_bb", lambda: BB)
        monkeypatch.delenv("BBR_BAZELRC", raising=False)

    def test_each_bazel_run_gets_its_own_id(self) -> None:
        cmd, first = build_command(["test", "//foo"])
        assert cmd == [BB, "remote", "--disable_retry=true", "test", f"--invocation_id={first}", "//foo"]
        _, second = build_command(["test", "//foo"])
        assert first != second

    def test_mod_graph_gets_invocation_id(self) -> None:
        cmd, inv_id = build_command(["mod", "graph"])
        assert inv_id is not None
        uuid.UUID(inv_id)
        assert cmd == [BB, "remote", "--disable_retry=true", "mod", f"--invocation_id={inv_id}", "graph"]

    @pytest.mark.parametrize(
        "flag",
        [
            pytest.param([f"--invocation_id={USER_INVOCATION_ID}"], id="equals-form"),
            pytest.param(["--invocation_id", USER_INVOCATION_ID], id="space-form"),
        ],
    )
    @pytest.mark.parametrize(("verb", "args"), [("test", ["//foo"]), ("mod", ["graph"])])
    def test_user_supplied_invocation_id_adopted(self, flag: list[str], verb: str, args: list[str]) -> None:
        """An explicit --invocation_id is reported as-is, not overridden by a minted one."""
        cmd, inv_id = build_command([verb, *flag, *args])
        assert inv_id == USER_INVOCATION_ID
        assert [arg for arg in cmd if "--invocation_id" in arg] == [flag[0]]

    def test_argument_order(self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
        rc = tmp_path / "bbr.bazelrc"
        rc.write_text("build --build_metadata=TAGS=session:s1\nbuild --build_metadata=ROLE=agent\n")
        monkeypatch.setenv("BBR_BAZELRC", str(rc))
        cmd, inv_id = build_command(["--timeout=10m", "--output_base=/tmp/bazel", "build", "//foo", "--config=nolint"])
        assert cmd == [
            BB,
            "remote",
            "--disable_retry=true",
            "--timeout=10m",
            "--output_base=/tmp/bazel",
            "build",
            f"--invocation_id={inv_id}",
            "--build_metadata=TAGS=session:s1",
            "--build_metadata=ROLE=agent",
            "//foo",
            "--config=nolint",
        ]

    @pytest.mark.parametrize("args", [["--flag", "//foo"], ["--script=echo one-time-write"]])
    def test_command_without_bazel_verb(self, args: list[str], tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
        rc = tmp_path / "bbr.bazelrc"
        rc.write_text("build --build_metadata=ROLE=agent\n")
        monkeypatch.setenv("BBR_BAZELRC", str(rc))
        cmd, inv_id = build_command(args)
        assert inv_id is None
        assert cmd == [BB, "remote", "--disable_retry=true", *args, "--build_metadata=ROLE=agent"]


class TestExtractInvocationIdFile:
    def test_absent(self) -> None:
        assert _extract_invocation_id_file(["test", "//foo"]) == (["test", "//foo"], None)

    def test_stripped_anywhere(self) -> None:
        """bbr's own flag is recognized before or after the verb, like --dry-run."""
        args, path = _extract_invocation_id_file(["test", "--invocation-id-file=/tmp/inv", "//foo"])
        assert args == ["test", "//foo"]
        assert path == Path("/tmp/inv")

    def test_last_wins(self) -> None:
        args, path = _extract_invocation_id_file(
            ["--invocation-id-file=/tmp/a", "test", "--invocation-id-file=/tmp/b", "//foo"]
        )
        assert args == ["test", "//foo"]
        assert path == Path("/tmp/b")


def test_mounted_key_only_forwarded_in_child_environment(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    key_file = tmp_path / "api-key"
    key_file.write_text("fake-test-key\n")
    monkeypatch.setenv("BBR_BUILDBUDDY_API_KEY_FILE", str(key_file))
    monkeypatch.delenv("BUILDBUDDY_API_KEY", raising=False)
    env = _bb_environment()
    assert env is not None
    assert env["BUILDBUDDY_API_KEY"] == "fake-test-key"
    assert "BUILDBUDDY_API_KEY" not in os.environ
    monkeypatch.setenv("BUILDBUDDY_API_KEY", "existing-key")
    assert _bb_environment() is None  # explicit environment wins


def test_missing_key_file_is_not_read_for_dry_run(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    repo = _make_repo(tmp_path)
    monkeypatch.setattr("devinfra.buildbuddy.bbr.bbr._find_bb", lambda: BB)
    monkeypatch.chdir(Path(repo.workdir))
    monkeypatch.setattr(sys, "argv", ["bbr", "--dry-run", "build", "//foo"])
    monkeypatch.setenv("BBR_BUILDBUDDY_API_KEY_FILE", str(tmp_path / "missing"))
    main()  # dry-run must not read the key file


class TestMain:
    def _setup(self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch, argv: list[str]) -> None:
        repo = _make_repo(tmp_path)
        monkeypatch.setattr("devinfra.buildbuddy.bbr.bbr._find_bb", lambda: BB)
        monkeypatch.setattr("devinfra.buildbuddy.bbr.bbr._find_bbapi", lambda: None)
        monkeypatch.delenv("BBR_BAZELRC", raising=False)
        monkeypatch.chdir(Path(repo.workdir))
        monkeypatch.setattr(sys, "argv", ["bbr", *argv])

    def test_id_printed_and_recorded_before_run(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        """An interrupted run must still leave the ID on stderr and in the file."""
        id_file = tmp_path / "inv_id"
        at_run_start: dict[str, str] = {}

        def fake_run(cmd: list[str], check: bool) -> subprocess.CompletedProcess[bytes]:
            at_run_start["stderr"] = capsys.readouterr().err
            at_run_start["file"] = id_file.read_text()
            return subprocess.CompletedProcess(cmd, 17)

        monkeypatch.setattr("devinfra.buildbuddy.bbr.bbr.subprocess.run", fake_run)
        self._setup(tmp_path, monkeypatch, [f"--invocation-id-file={id_file}", "test", "//foo"])
        with pytest.raises(SystemExit) as excinfo:
            main()

        assert excinfo.value.code == 17  # bb remote's exit code is propagated
        inv_id = at_run_start["file"]
        uuid.UUID(inv_id)  # Bazel rejects a non-UUID --invocation_id, so the minted ID must be one
        assert f"bbr: invocation {inv_id}" in at_run_start["stderr"]
        # Post-run summary repeats the ID with bbapi recipes.
        post_run = capsys.readouterr().err
        assert inv_id in post_run
        assert "bbapi" in post_run

    def test_key_file_passed_only_to_bb_child(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        self._setup(tmp_path, monkeypatch, ["build", "//foo"])
        key_file = tmp_path / "api-key"
        key_file.write_text("fake-test-key\n")
        monkeypatch.setenv("BBR_BUILDBUDDY_API_KEY_FILE", str(key_file))
        monkeypatch.delenv("BUILDBUDDY_API_KEY", raising=False)
        received = []

        def fake_run(cmd: list[str], check: bool, env: dict[str, str]) -> subprocess.CompletedProcess[bytes]:
            received.append(env["BUILDBUDDY_API_KEY"])
            return subprocess.CompletedProcess(cmd, 0)

        monkeypatch.setattr("devinfra.buildbuddy.bbr.bbr.subprocess.run", fake_run)
        with pytest.raises(SystemExit) as excinfo:
            main()
        assert excinfo.value.code == 0
        assert received == ["fake-test-key"]
        assert "fake-test-key" not in capsys.readouterr().err

    def test_invocation_id_file_without_verb_errors(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        """No verb means no ID to record — refuse instead of silently skipping the write."""

        def fail_run(cmd: list[str], check: bool) -> subprocess.CompletedProcess[bytes]:
            raise AssertionError("bb remote must not run")

        monkeypatch.setattr("devinfra.buildbuddy.bbr.bbr.subprocess.run", fail_run)
        id_file = tmp_path / "inv_id"
        self._setup(tmp_path, monkeypatch, [f"--invocation-id-file={id_file}", "--flag", "//foo"])
        with pytest.raises(SystemExit) as excinfo:
            main()

        assert excinfo.value.code == 1
        assert "--invocation-id-file" in capsys.readouterr().err
        assert not id_file.exists()


def _commit(repo: pygit2.Repository, ref: str, message: str, parents: list) -> pygit2.Oid:
    sig = pygit2.Signature("test", "test@test.com")
    tree = repo.TreeBuilder().write()
    return repo.create_commit(ref, sig, sig, message, tree, parents)


def _repo_on_branch(tmp_path: Path, branch: str) -> tuple[pygit2.Repository, pygit2.Oid]:
    """A fresh repo with one commit on `branch`, checked out."""
    repo = pygit2.init_repository(str(tmp_path / "repo"))
    base = _commit(repo, f"refs/heads/{branch}", "init", [])
    repo.set_head(f"refs/heads/{branch}")
    return repo, base


class TestCheckBaseBranchFreshness:
    """`check_base_branch_freshness` is a no-network sanity check on bb
    remote's likely `<default-branch>@{upstream}` diff base (see
    devinfra/buildbuddy/docs/remote.md) — it never fetches, only reports (main() turns a report into a hard error).
    """

    def test_no_bb_config_returns_none(self, tmp_path: Path) -> None:
        repo, _base = _repo_on_branch(tmp_path, "devel")
        assert check_base_branch_freshness(repo) is None

    def test_current_branch_tracked_on_remote_returns_none(self, tmp_path: Path) -> None:
        repo, base = _repo_on_branch(tmp_path, "feature")
        repo.references.create("refs/remotes/origin/feature", base)
        repo.config["buildbuddy.remote-bazel-default-branch"] = "devel"
        assert check_base_branch_freshness(repo) is None

    def test_current_branch_tracked_but_ahead_falls_through_to_default_branch_check(self, tmp_path: Path) -> None:
        """Unpushed commits on a tracked branch still fall back to `<default>@{upstream}`.

        Mirrors bb's own Phase 2 logic (devinfra/buildbuddy/docs/remote.md): HEAD must be
        an ancestor of (or equal to) the tracked commit for bb to use HEAD
        directly — merely having a tracking ref isn't enough.
        """
        repo, base = _repo_on_branch(tmp_path, "feature")
        repo.references.create("refs/remotes/origin/feature", base)  # tracked, but about to fall behind HEAD
        repo.references.create("refs/remotes/origin/devel", base)
        parent = _commit(repo, "refs/heads/feature", "unpushed work", [base])
        repo.config["buildbuddy.remote-bazel-default-branch"] = "devel"

        # devel's tracking ref is fresh (still at base, 1 commit behind HEAD) — no warning.
        assert check_base_branch_freshness(repo) is None

        # Now make devel's tracking ref stale too — this time it should warn,
        # proving the "tracked feature branch" check didn't short-circuit.
        for i in range(_STALE_BASE_ERROR_THRESHOLD + 5):
            parent = _commit(repo, "refs/heads/feature", f"c{i}", [parent])
        warning = check_base_branch_freshness(repo)
        assert warning is not None
        assert "origin/devel" in warning

    def test_fresh_tracking_ref_returns_none(self, tmp_path: Path) -> None:
        repo, base = _repo_on_branch(tmp_path, "feature")
        repo.references.create("refs/remotes/origin/devel", base)
        _commit(repo, "refs/heads/feature", "work", [base])
        repo.config["buildbuddy.remote-bazel-default-branch"] = "devel"
        assert check_base_branch_freshness(repo) is None

    def test_stale_tracking_ref_reports(self, tmp_path: Path) -> None:
        repo, base = _repo_on_branch(tmp_path, "feature")
        repo.references.create("refs/remotes/origin/devel", base)
        parent = base
        for i in range(_STALE_BASE_ERROR_THRESHOLD + 5):
            parent = _commit(repo, "refs/heads/feature", f"c{i}", [parent])
        repo.config["buildbuddy.remote-bazel-default-branch"] = "devel"

        warning = check_base_branch_freshness(repo)

        assert warning is not None
        assert "origin/devel" in warning
        assert "git fetch origin devel" in warning
        assert "BBR_ALLOW_STALE_BASE" in warning
        assert "feature" in warning  # names the current branch as fetchable base

    def test_respects_configured_remote_and_branch(self, tmp_path: Path) -> None:
        repo, base = _repo_on_branch(tmp_path, "feature")
        repo.references.create("refs/remotes/upstream/main", base)
        parent = base
        for i in range(_STALE_BASE_ERROR_THRESHOLD + 5):
            parent = _commit(repo, "refs/heads/feature", f"c{i}", [parent])
        repo.config["buildbuddy.remote-bazel-remote-name"] = "upstream"
        repo.config["buildbuddy.remote-bazel-default-branch"] = "main"

        warning = check_base_branch_freshness(repo)

        assert warning is not None
        assert "upstream/main" in warning

    def test_missing_tracking_ref_returns_none(self, tmp_path: Path) -> None:
        repo, _base = _repo_on_branch(tmp_path, "feature")
        repo.config["buildbuddy.remote-bazel-default-branch"] = "devel"
        # No refs/remotes/origin/devel at all — nothing to compare against.
        assert check_base_branch_freshness(repo) is None

    def test_detached_head_returns_none(self, tmp_path: Path) -> None:
        repo, base = _repo_on_branch(tmp_path, "devel")
        repo.references.create("refs/remotes/origin/devel", base)
        repo.config["buildbuddy.remote-bazel-default-branch"] = "devel"
        repo.set_head(base)
        assert check_base_branch_freshness(repo) is None


INCIDENT = incidents.Incident(title="Test-only incident title", url="https://example.test/issues/1")


def test_run_warns_but_proceeds_during_an_incident(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = _make_repo(tmp_path)
    monkeypatch.chdir(Path(repo.workdir))
    monkeypatch.delenv("BBR_SKIP_INCIDENT_CHECK")
    monkeypatch.setattr("devinfra.buildbuddy.bbr.incidents.fetch_open_incidents", lambda: [INCIDENT])
    monkeypatch.setattr("devinfra.buildbuddy.bbr.bbr._find_bb", lambda: BB)
    ran: list[list[str]] = []

    def fake_run(cmd: list[str], **_: object) -> subprocess.CompletedProcess[bytes]:
        ran.append(cmd)
        return subprocess.CompletedProcess(cmd, 0)

    monkeypatch.setattr(subprocess, "run", fake_run)
    monkeypatch.setattr(sys, "argv", ["bbr", "test", "//foo"])
    with pytest.raises(SystemExit) as exit_info:
        main()
    assert exit_info.value.code == 0
    assert INCIDENT.title in capsys.readouterr().err
    assert ran


def test_dry_run_does_not_look_up_incidents(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    repo = _make_repo(tmp_path)
    monkeypatch.chdir(Path(repo.workdir))
    monkeypatch.delenv("BBR_SKIP_INCIDENT_CHECK")

    def fail() -> list[incidents.Incident]:
        raise AssertionError("looked up incidents during --dry-run")

    monkeypatch.setattr("devinfra.buildbuddy.bbr.incidents.fetch_open_incidents", fail)
    monkeypatch.setattr("devinfra.buildbuddy.bbr.bbr._find_bb", lambda: BB)
    monkeypatch.setattr(sys, "argv", ["bbr", "--dry-run", "test", "//foo"])
    main()
    assert "incident" not in capsys.readouterr().err


if __name__ == "__main__":
    pytest_bazel.main()


def _status(invocation_status: str, bazel_exit_code: str) -> dict[str, object]:
    """`bbapi invocation status --json`, trimmed from a real response (2026-12-17)."""
    return {
        "invocation": [
            {
                "id": {"invocationId": USER_INVOCATION_ID},
                "success": bazel_exit_code == "SUCCESS",
                "command": "build",
                "bazelExitCode": bazel_exit_code,
                "invocationStatus": invocation_status,
            }
        ]
    }


class TestRecoveredExitCode:
    """bb exited nonzero; bbr asks BuildBuddy (through a fake bbapi executable) what happened."""

    def _fake_bbapi(self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch, statuses: list[dict[str, object]]) -> Path:
        for i, status in enumerate(statuses):
            (tmp_path / f"status-{i}.json").write_text(json.dumps(status))
        calls = tmp_path / "calls"
        script = tmp_path / "bbapi"
        script.write_text(
            textwrap.dedent(f"""\
                #!/bin/sh
                echo "$*" >> {calls}
                if [ "$2" = status ]; then
                  n=$(grep -c ' status ' {calls})
                  cat {tmp_path}/status-$((n - 1)).json
                fi
                """)
        )
        script.chmod(0o755)
        monkeypatch.setattr("devinfra.buildbuddy.bbr.bbr._find_bbapi", lambda: str(script))
        return calls

    def test_bazel_success_overrides_bb_observer_failure(
        self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
    ) -> None:
        self._fake_bbapi(tmp_path, monkeypatch, [_status("COMPLETE_INVOCATION_STATUS", "SUCCESS")])
        assert recovered_exit_code(USER_INVOCATION_ID, 1) == 0
        assert "successful" in capsys.readouterr().err

    @pytest.mark.parametrize(
        "status",
        [
            _status("COMPLETE_INVOCATION_STATUS", "TESTS_FAILED"),
            _status("DISCONNECTED_INVOCATION_STATUS", ""),
            {},  # BuildBuddy has no record: Bazel never started
        ],
    )
    def test_anything_but_bazel_success_keeps_bb_code(
        self, status: dict[str, object], tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        calls = self._fake_bbapi(tmp_path, monkeypatch, [status])
        assert recovered_exit_code(USER_INVOCATION_ID, 3) == 3
        assert "watch" not in calls.read_text()

    def test_running_invocation_is_followed_to_its_end(self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
        calls = self._fake_bbapi(
            tmp_path,
            monkeypatch,
            [_status("PARTIAL_INVOCATION_STATUS", ""), _status("COMPLETE_INVOCATION_STATUS", "SUCCESS")],
        )
        assert recovered_exit_code(USER_INVOCATION_ID, 1) == 0
        assert calls.read_text().splitlines() == [
            f"invocation status {USER_INVOCATION_ID} --json",
            f"invocation watch {USER_INVOCATION_ID}",
            f"invocation status {USER_INVOCATION_ID} --json",
        ]

    def test_failing_bbapi_keeps_bb_code(self, tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
        script = tmp_path / "bbapi"
        script.write_text("#!/bin/sh\necho 'rpc error: code = Unavailable' >&2\nexit 1\n")
        script.chmod(0o755)
        monkeypatch.setattr("devinfra.buildbuddy.bbr.bbr._find_bbapi", lambda: str(script))
        assert recovered_exit_code(USER_INVOCATION_ID, 1) == 1
