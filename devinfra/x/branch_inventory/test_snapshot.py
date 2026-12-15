from __future__ import annotations

from pathlib import Path

import pytest
import pytest_bazel

from devinfra.x.branch_inventory.cleanup import GitHubRemote
from devinfra.x.branch_inventory.github import fetched_refs
from devinfra.x.branch_inventory.inventory import classify
from testing.git_repo import git, init_git_repo, ref_oid


def test_snapshot_isolated_from_local_and_other_runs_and_cleaned_on_error(tmp_path: Path) -> None:
    source = tmp_path / "source"
    source.mkdir()
    init_git_repo(source, branch="devel")
    (source / "file").write_text("content")
    git(source, "add", "file")
    git(source, "commit", "-m", "initial")
    sha = ref_oid(source)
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
            assert ref_oid(source, f"{namespace}/heads/devel") == sha
            assert ref_oid(source, f"{other}/heads/devel") == sha
        assert not git(source, "for-each-ref", "--format=%(refname)", f"{other}/")
        assert ref_oid(source, f"{namespace}/heads/devel") == sha
    assert not git(source, "for-each-ref", "--format=%(refname)", f"{namespace}/")

    with pytest.raises(RuntimeError, match="cancelled"), fetched_refs(source, str(bare)) as aborted:
        raise RuntimeError("cancelled")
    assert not git(source, "for-each-ref", "--format=%(refname)", f"{aborted}/")
    assert ref_oid(source, "refs/branch-inventory/unrelated/heads/keep") == sha
    assert (
        git(source, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/", "refs/remotes/") == normal_refs
    )
    assert fetch_head.read_text() == "existing fetch head\n"


if __name__ == "__main__":
    pytest_bazel.main()
