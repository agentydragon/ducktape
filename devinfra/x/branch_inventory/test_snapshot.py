from __future__ import annotations

import subprocess
from pathlib import Path

import pytest
import pytest_bazel

from devinfra.x.branch_inventory.cleanup import GitHubRemote
from devinfra.x.branch_inventory.github import fetched_refs
from devinfra.x.branch_inventory.inventory import classify


def git(repo: Path, *args: str) -> str:
    return subprocess.run(["git", *args], cwd=repo, check=True, capture_output=True, text=True).stdout.strip()


def test_snapshot_isolated_from_local_and_other_runs_and_cleaned_on_error(tmp_path: Path) -> None:
    source = tmp_path / "source"
    source.mkdir()
    git(source, "init", "-b", "devel")
    git(source, "config", "user.email", "test@example.com")
    git(source, "config", "user.name", "Test")
    (source / "file").write_text("content")
    git(source, "add", "file")
    git(source, "commit", "-m", "initial")
    sha = git(source, "rev-parse", "HEAD")
    git(source, "branch", "feature/nested")
    bare = tmp_path / "remote.git"
    git(source, "init", "--bare", str(bare))
    git(
        source,
        "push",
        str(bare),
        "refs/heads/devel:refs/heads/devel",
        "refs/heads/feature/nested:refs/heads/feature/nested",
    )
    git(source, "update-ref", "refs/remotes/origin/keep", sha)
    git(source, "update-ref", "refs/branch-inventory/unrelated/heads/keep", sha)
    fetch_head = source / ".git/FETCH_HEAD"
    fetch_head.write_text("existing fetch head\n")
    normal_refs = git(source, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/", "refs/remotes/")

    with fetched_refs(source, str(bare)) as namespace:
        report = classify(
            source, "owner/repo", "devel", set(), [], check_patches=False, workers=1, heads_ref=f"{namespace}/heads"
        )
        assert {row["branch"] for row in report["branches"]} == {"devel", "feature/nested"}
        remote = GitHubRemote("owner/repo", str(bare), source, namespace)
        remote.fetch_default("devel")
        assert remote.is_ancestor(sha)
        with fetched_refs(source, str(bare)) as other:
            assert namespace != other
            assert git(source, "rev-parse", f"{namespace}/heads/devel") == sha
            assert git(source, "rev-parse", f"{other}/heads/devel") == sha
        assert not git(source, "for-each-ref", "--format=%(refname)", f"{other}/")
        assert git(source, "rev-parse", f"{namespace}/heads/devel") == sha
    assert not git(source, "for-each-ref", "--format=%(refname)", f"{namespace}/")

    aborted = ""

    def abort() -> None:
        nonlocal aborted
        with fetched_refs(source, str(bare)) as aborted:
            raise RuntimeError("cancelled")

    with pytest.raises(RuntimeError, match="cancelled"):
        abort()
    assert not git(source, "for-each-ref", "--format=%(refname)", f"{aborted}/")
    assert git(source, "rev-parse", "refs/branch-inventory/unrelated/heads/keep") == sha
    assert (
        git(source, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/", "refs/remotes/") == normal_refs
    )
    assert fetch_head.read_text() == "existing fetch head\n"


if __name__ == "__main__":
    pytest_bazel.main()
