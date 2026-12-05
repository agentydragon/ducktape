from __future__ import annotations

import json
import subprocess
from pathlib import Path

import pytest
import pytest_bazel

from devinfra.x.branch_inventory.cleanup import GitHubRemote, LocalBranches, apply_candidates, preview, validate_plan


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
        self.reads: dict[str, int] = {}

    def live_sha(self, name: str) -> str | None:
        self.reads[name] = self.reads.get(name, 0) + 1
        if name == "moved" or (name == "race" and self.reads[name] > 1):
            return "b" * 40
        return self.refs.get(name)

    def default_branch(self) -> str:
        return "devel"

    def protected_or_moved(self, name: str, sha: str) -> str | None:
        return "protected" if name == "protected" else None

    def has_open_pr(self, name: str) -> bool:
        return name == "active"

    def is_ancestor(self, default: str, sha: str) -> bool:
        return False

    def has_closed_pr(self, name: str, sha: str) -> bool:
        return name != "changed"

    def delete(self, name: str, sha: str) -> None:
        self.deleted.append((name, sha))
        del self.refs[name]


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

    def failed_delete(name: str, sha: str) -> None:
        raise subprocess.CalledProcessError(1, "git push")

    monkeypatch.setattr(remote, "delete", failed_delete)
    ledger = apply_candidates(remote, "devel", candidates, tmp_path / "result.json")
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


def test_delete_uses_sha_lease_with_real_git_remote(tmp_path: Path) -> None:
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
    git(source, "push", str(bare), "HEAD:refs/heads/topic")
    (source / "file").write_text("two")
    git(source, "commit", "-am", "second")
    second = git(source, "rev-parse", "HEAD")
    git(source, "push", str(bare), "HEAD:refs/heads/topic")
    remote = GitHubRemote("owner/repo", str(bare), source, "refs/branch-inventory/test")
    with pytest.raises(subprocess.CalledProcessError):
        remote.delete("topic", first)
    assert remote.live_sha("topic") == second
    remote.delete("topic", second)
    assert remote.live_sha("topic") is None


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
