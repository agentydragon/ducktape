from __future__ import annotations

import io
import json
import subprocess
from pathlib import Path

import pytest
import pytest_bazel
from rich.console import Console

from devinfra.x.branch_inventory.cleanup import (
    BatchState,
    GitHubRemote,
    LocalBranches,
    apply_candidates,
    preview,
    validate_plan,
)


def test_preview_selects_only_owner_policy_and_preserves_closed_pr_evidence() -> None:
    closed = {
        "number": 12,
        "url": "https://example.test/12",
        "state": "CLOSED",
        "headRefOid": "b",
        "baseRefName": "other",
    }
    report = {
        "branches": [
            {"branch": "landed", "sha": "a", "category": "ancestor_of_default", "pr_history": []},
            {"branch": "closed", "sha": "b", "category": "patch_equivalent", "pr_history": [closed]},
            {"branch": "moved", "sha": "c", "category": "review", "pr_history": [closed]},
            {"branch": "active", "sha": "b", "category": "open_pr", "pr_history": [closed]},
            {"branch": "protected", "sha": "b", "category": "protected", "pr_history": [closed]},
        ]
    }
    assert preview(report) == [
        {"branch": "landed", "sha": "a", "reasons": ["ancestor_of_default"], "closed_prs": []},
        {
            "branch": "closed",
            "sha": "b",
            "reasons": ["closed_pr_exact_tip"],
            "closed_prs": [{"number": 12, "url": "https://example.test/12"}],
        },
    ]


class FakeRemote:
    slug = "owner/repo"

    def __init__(self) -> None:
        self.refs = dict.fromkeys(("good", "moved", "protected", "active", "changed", "race"), "a" * 40)
        self.deleted: list[tuple[str, str]] = []

    def inspect_batch(self, default: str, candidates: list[dict]) -> BatchState:
        heads = {**self.refs, "moved": "b" * 40, "race": "b" * 40}
        closed = {(c["branch"], c["sha"]) for c in candidates if c["branch"] != "changed"}
        return BatchState("devel", heads, {"protected"}, {"active"}, closed, set())

    def delete_batch(self, candidates: list[dict]) -> None:
        for candidate in candidates:
            name, sha = candidate["branch"], candidate["sha"]
            self.deleted.append((name, sha))
            del self.refs[name]

    def live_heads(self) -> dict[str, str]:
        return self.refs.copy()


def test_apply_rechecks_each_reason_and_ref_and_records_outcomes(tmp_path: Path) -> None:
    remote = FakeRemote()
    candidates = [{"branch": n, "sha": "a" * 40, "reasons": ["closed_pr_exact_tip"]} for n in remote.refs]
    ledger_path = tmp_path / "results.json"
    ledger = apply_candidates(remote, "devel", candidates, ledger_path)
    assert {r["branch"]: r["status"] for r in ledger["results"]} == {
        "good": "deleted",
        "moved": "moved",
        "protected": "protected",
        "active": "open_pr",
        "changed": "reason_changed",
        "race": "moved",
    }
    assert remote.deleted == [("good", "a" * 40)]
    assert json.loads(ledger_path.read_text()) == ledger


def test_apply_stops_after_an_error_and_leaves_later_refs_untouched(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    remote = FakeRemote()
    candidates = [{"branch": name, "sha": "a" * 40, "reasons": ["closed_pr_exact_tip"]} for name in ("good", "changed")]

    def failed_delete(candidates: list[dict]) -> None:
        raise subprocess.CalledProcessError(1, "git push")

    monkeypatch.setattr(remote, "delete_batch", failed_delete)
    ledger = apply_candidates(remote, "devel", candidates, tmp_path / "result.json", batch_size=1)
    assert [(r["branch"], r["status"]) for r in ledger["results"]] == [("good", "error")]
    assert ledger["candidate_count"] == 2


def test_local_failure_preserves_remote_deletion_result(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    remote = FakeRemote()
    local = LocalBranches(tmp_path, "devel")

    def fail(name: str, sha: str) -> str:
        raise subprocess.CalledProcessError(1, "git update-ref")

    monkeypatch.setattr(local, "delete_matching", fail)
    candidate = {"branch": "good", "sha": "a" * 40, "reasons": ["closed_pr_exact_tip"], "local_status": "matching"}
    ledger = apply_candidates(remote, "devel", [candidate], tmp_path / "result.json", local)
    assert ledger["results"][0]["status"] == "deleted"
    assert ledger["results"][0]["local_status"] == "error"


def test_batch_records_remote_results_and_continues_local_cleanup_after_failure(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    remote = FakeRemote()
    remote.refs = {f"topic-{i}": "a" * 40 for i in range(3)}
    candidates = [
        {"branch": name, "sha": sha, "reasons": ["closed_pr_exact_tip"], "local_status": "matching"}
        for name, sha in remote.refs.items()
    ]
    output = tmp_path / "result.json"
    local = LocalBranches(tmp_path, "devel")
    calls = []

    def delete_local(name: str, sha: str) -> str:
        saved = json.loads(output.read_text())
        assert [r["status"] for r in saved["results"]] == ["deleted", "deleted"]
        calls.append(name)
        if name == "topic-0":
            raise subprocess.CalledProcessError(1, "git update-ref")
        return "deleted"

    monkeypatch.setattr(local, "delete_matching", delete_local)
    ledger = apply_candidates(remote, "devel", candidates, output, local, batch_size=2)
    assert calls == ["topic-0", "topic-1"]
    assert [r["local_status"] for r in ledger["results"]] == ["error", "deleted"]
    assert set(remote.refs) == {"topic-2"}
    assert json.loads(output.read_text()) == ledger


def test_apply_batches_checks_pushes_and_verification(tmp_path: Path) -> None:
    class CountingRemote(FakeRemote):
        def __init__(self) -> None:
            super().__init__()
            self.refs = {f"topic-{i}": "a" * 40 for i in range(5)}
            self.checks = 0
            self.pushes = 0
            self.verifications = 0

        def inspect_batch(self, default: str, candidates: list[dict]) -> BatchState:
            self.checks += 1
            return super().inspect_batch(default, candidates)

        def delete_batch(self, candidates: list[dict]) -> None:
            self.pushes += 1
            super().delete_batch(candidates)

        def live_heads(self) -> dict[str, str]:
            self.verifications += 1
            return super().live_heads()

    remote = CountingRemote()
    candidates = [{"branch": name, "sha": sha, "reasons": ["closed_pr_exact_tip"]} for name, sha in remote.refs.items()]
    ledger = apply_candidates(remote, "devel", candidates, tmp_path / "result.json", batch_size=2)
    assert [r["status"] for r in ledger["results"]] == ["deleted"] * 5
    assert (remote.checks, remote.pushes, remote.verifications) == (3, 3, 3)


@pytest.mark.parametrize("terminal", [True, False])
def test_cleanup_progress_shows_last_deleted_without_per_branch_output(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, terminal: bool
) -> None:
    output = io.StringIO()
    console = Console(file=output, force_terminal=terminal, width=100, no_color=True)
    monkeypatch.setattr("devinfra.x.branch_inventory.cleanup.Console", lambda **kwargs: console)
    remote = FakeRemote()
    remote.refs = {f"topic-{i}": "a" * 40 for i in range(3)}
    candidates = [{"branch": name, "sha": sha, "reasons": ["closed_pr_exact_tip"]} for name, sha in remote.refs.items()]
    apply_candidates(remote, "devel", candidates, tmp_path / "result.json", batch_size=2)
    rendered = output.getvalue()
    assert "topic-2" in rendered
    if terminal:
        assert "last deleted:" in rendered
        assert "3/3" in rendered
    else:
        assert rendered.splitlines() == ["Processed 2/3; last deleted: topic-1", "Processed 3/3; last deleted: topic-2"]
        assert "\x1b" not in rendered


def test_failed_atomic_batch_is_recorded_and_stops_later_batches(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    remote = FakeRemote()
    remote.refs = {f"topic-{i}": "a" * 40 for i in range(3)}
    candidates = [{"branch": name, "sha": sha, "reasons": ["closed_pr_exact_tip"]} for name, sha in remote.refs.items()]
    output = tmp_path / "result.json"

    def failed_push(batch: list[dict]) -> None:
        saved = json.loads(output.read_text())
        assert [r["status"] for r in saved["results"]] == ["checking", "checking"]
        raise subprocess.CalledProcessError(1, "git push --atomic")

    monkeypatch.setattr(remote, "delete_batch", failed_push)
    ledger = apply_candidates(remote, "devel", candidates, output, batch_size=2)
    assert [r["status"] for r in ledger["results"]] == ["error", "error"]
    assert ledger["candidate_count"] == 3
    assert set(remote.refs) == {"topic-0", "topic-1", "topic-2"}


def test_batch_inspection_excludes_fork_prs(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    remote = GitHubRemote("owner/repo", "remote", tmp_path, "refs/branch-inventory/test")
    monkeypatch.setattr(remote, "default_branch", lambda: "devel")
    monkeypatch.setattr(remote, "live_heads", lambda: {"topic": "a" * 40})
    monkeypatch.setattr(
        "devinfra.x.branch_inventory.cleanup.pages",
        lambda url: (
            [{"name": "protected"}]
            if "branches?" in url
            else [
                {"head": {"ref": "active", "repo": {"full_name": "owner/repo"}}},
                {"head": {"ref": "fork-only", "repo": {"full_name": "fork/repo"}}},
            ]
        ),
    )
    monkeypatch.setattr(
        "devinfra.x.branch_inventory.cleanup.pr_history",
        lambda slug, names: {"topic": [{"state": "CLOSED", "headRefOid": "a" * 40}]},
    )
    state = remote.inspect_batch("devel", [{"branch": "topic", "sha": "a" * 40, "reasons": ["closed_pr_exact_tip"]}])
    assert state.protected == {"protected"}
    assert state.open_prs == {"active"}
    assert state.closed_tips == {("topic", "a" * 40)}


def test_plan_rejects_default_duplicate_and_foreign_repository() -> None:
    c = {"branch": "topic", "sha": "a" * 40, "reasons": ["ancestor_of_default"], "local_status": "matching"}
    plan = {
        "repository": "owner/repo",
        "default_branch": "devel",
        "local_cleanup": "same_name_same_sha",
        "cleanup_candidates": [c],
    }
    assert validate_plan(plan, "owner/repo", "devel") == [c]
    with pytest.raises(ValueError, match="repository or default branch"):
        validate_plan(plan, "other/repo", "devel")
    with pytest.raises(ValueError, match="invalid or duplicate"):
        validate_plan({**plan, "cleanup_candidates": [c, c]}, "owner/repo", "devel")
    with pytest.raises(ValueError, match="invalid or duplicate"):
        validate_plan({**plan, "cleanup_candidates": [{**c, "branch": "devel"}]}, "owner/repo", "devel")
    with pytest.raises(ValueError, match="predates local cleanup"):
        validate_plan({**plan, "local_cleanup": None}, "owner/repo", "devel")


def git(repo: Path, *args: str) -> str:
    return subprocess.run(["git", *args], cwd=repo, check=True, capture_output=True, text=True).stdout.strip()


def test_delete_uses_sha_lease_with_real_git_remote(tmp_path: Path, capfd: pytest.CaptureFixture[str]) -> None:
    source = tmp_path / "source"
    source.mkdir()
    git(source, "init", "-b", "devel")
    git(source, "config", "user.email", "test@example.com")
    git(source, "config", "user.name", "Test")
    (source / "file").write_text("one")
    git(source, "add", "file")
    git(source, "commit", "-m", "first")
    first = git(source, "rev-parse", "HEAD")
    bare = tmp_path / "remote.git"
    git(source, "init", "--bare", str(bare))
    git(source, "push", str(bare), "HEAD:refs/heads/topic", "HEAD:refs/heads/other")
    (source / "file").write_text("two")
    git(source, "commit", "-am", "second")
    second = git(source, "rev-parse", "HEAD")
    git(source, "push", str(bare), "HEAD:refs/heads/topic")
    remote = GitHubRemote("owner/repo", str(bare), source, "refs/branch-inventory/test")
    with pytest.raises(subprocess.CalledProcessError):
        remote.delete_batch([{"branch": "topic", "sha": first}, {"branch": "other", "sha": first}])
    assert remote.live_heads() == {"topic": second, "other": first}
    assert capfd.readouterr().err  # Git still reports the rejected lease.
    remote.delete_batch([{"branch": "topic", "sha": second}, {"branch": "other", "sha": first}])
    assert capfd.readouterr().err == ""  # Successful deletions do not print every ref.
    assert remote.live_heads() == {}


def test_batch_cleans_only_reviewed_matching_local_branches(tmp_path: Path) -> None:
    source = tmp_path / "source"
    source.mkdir()
    git(source, "init", "-b", "devel")
    git(source, "config", "user.email", "test@example.com")
    git(source, "config", "user.name", "Test")
    (source / "file").write_text("one")
    git(source, "add", "file")
    git(source, "commit", "-m", "first")
    sha = git(source, "rev-parse", "HEAD")
    names = ("matching", "locally-moved", "unselected", "active", "recreated")
    for name in names:
        git(source, "branch", name)
    (source / "file").write_text("two")
    git(source, "commit", "-am", "second")
    git(source, "branch", "-f", "locally-moved", "HEAD")

    class RecreatedRemote(FakeRemote):
        def live_heads(self) -> dict[str, str]:
            return {**self.refs, "recreated": "b" * 40}

    remote = RecreatedRemote()
    remote.refs = dict.fromkeys(names, sha)
    candidates = [
        {
            "branch": name,
            "sha": sha,
            "reasons": ["closed_pr_exact_tip"],
            "local_status": "missing" if name == "unselected" else "matching",
        }
        for name in names
    ]
    local = LocalBranches(source, "devel")
    ledger = apply_candidates(remote, "devel", candidates, tmp_path / "result.json", local)
    results = {r["branch"]: r for r in ledger["results"]}
    assert results["matching"]["local_status"] == "deleted"
    assert results["locally-moved"]["local_status"] == "moved"
    assert results["unselected"]["local_status"] == "not_selected"
    assert results["active"]["status"] == "open_pr"
    assert results["recreated"]["status"] == "deleted_ref_recreated"
    assert set(local.snapshot()) >= {"locally-moved", "unselected", "active", "recreated"}
    assert "matching" not in local.snapshot()


def test_local_cleanup_matches_sha_and_preserves_checked_out_and_moved_branches(tmp_path: Path) -> None:
    source = tmp_path / "source"
    source.mkdir()
    git(source, "init", "-b", "devel")
    git(source, "config", "user.email", "test@example.com")
    git(source, "config", "user.name", "Test")
    (source / "file").write_text("one")
    git(source, "add", "file")
    git(source, "commit", "-m", "first")
    sha = git(source, "rev-parse", "HEAD")
    git(source, "branch", "matching")
    git(source, "branch", "moved")
    git(source, "symbolic-ref", "refs/heads/alias", "refs/heads/moved")
    git(source, "worktree", "add", "-b", "held", str(tmp_path / "linked"))
    local = LocalBranches(source, "devel")
    assert local.delete_matching("held", sha) == "checked_out"
    assert local.delete_matching("devel", sha) == "protected"
    assert local.delete_matching("absent", sha) == "missing"
    assert local.delete_matching("moved", "b" * 40) == "moved"
    assert local.delete_matching("alias", sha) == "symbolic"
    assert local.delete_matching("matching", sha) == "deleted"
    assert "matching" not in local.snapshot()
    assert {"held", "moved", "devel"} <= local.snapshot().keys()


def test_local_cleanup_uses_a_compare_and_delete_guard(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    source = tmp_path / "source"
    source.mkdir()
    git(source, "init", "-b", "devel")
    git(source, "config", "user.email", "test@example.com")
    git(source, "config", "user.name", "Test")
    (source / "file").write_text("one")
    git(source, "add", "file")
    git(source, "commit", "-m", "first")
    sha = git(source, "rev-parse", "HEAD")
    git(source, "branch", "race")
    (source / "file").write_text("two")
    git(source, "commit", "-am", "second")
    new_sha = git(source, "rev-parse", "HEAD")
    local = LocalBranches(source, "devel")
    snapshot = local.snapshot
    calls = 0

    def move_after_read(name: str | None = None) -> dict[str, tuple[str, bool, bool]]:
        nonlocal calls
        refs = snapshot(name)
        if calls == 0:
            git(source, "update-ref", "refs/heads/race", new_sha)
        calls += 1
        return refs

    monkeypatch.setattr(local, "snapshot", move_after_read)
    assert local.delete_matching("race", sha) == "moved"
    assert git(source, "rev-parse", "refs/heads/race") == new_sha


def test_local_cleanup_runs_only_after_verified_remote_deletion(tmp_path: Path) -> None:
    source = tmp_path / "source"
    source.mkdir()
    git(source, "init", "-b", "devel")
    git(source, "config", "user.email", "test@example.com")
    git(source, "config", "user.name", "Test")
    (source / "file").write_text("one")
    git(source, "add", "file")
    git(source, "commit", "-m", "first")
    sha = git(source, "rev-parse", "HEAD")
    git(source, "branch", "good")
    git(source, "branch", "active")
    git(source, "branch", "later")
    remote = FakeRemote()
    remote.refs["good"] = sha
    remote.refs["active"] = sha
    remote.refs["later"] = sha
    candidates = [
        {"branch": n, "sha": sha, "reasons": ["closed_pr_exact_tip"], "local_status": "matching"}
        for n in ("good", "active")
    ]
    candidates.append({"branch": "later", "sha": sha, "reasons": ["closed_pr_exact_tip"], "local_status": "missing"})
    ledger = apply_candidates(remote, "devel", candidates, tmp_path / "result.json", LocalBranches(source, "devel"))
    assert [(r["status"], r.get("local_status")) for r in ledger["results"]] == [
        ("deleted", "deleted"),
        ("open_pr", None),
        ("deleted", "not_selected"),
    ]
    assert set(LocalBranches(source, "devel").snapshot()) == {"active", "devel", "later"}


if __name__ == "__main__":
    pytest_bazel.main()
