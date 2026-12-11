from pathlib import Path

import pygit2
import pytest
import pytest_bazel

from devinfra.gc import foreign_clone_gc as fcg, worktree_gc
from devinfra.gc.conftest import GitRepo
from devinfra.gc.pull_request import PrInfo, PrState
from devinfra.gc.removal import Removed, Skipped

_ORIGIN = "https://github.com/acme/widgets"
_OTHER_ORIGIN = "https://github.com/acme/gadgets"


def _foreign_clone(repo: GitRepo, name: str = "foreign") -> GitRepo:
    """A real clone of `repo`, repointed to the same synthetic GitHub origin `repo` itself
    would need to be scanned under — the shape `discover_foreign_clones` is meant to find."""
    clone = repo.clone(name)
    clone.set_origin(_ORIGIN)
    return clone


def test_discover_foreign_clones_finds_matching_clone(repo: GitRepo) -> None:
    repo.set_origin(_ORIGIN)
    foreign = _foreign_clone(repo)

    roots = fcg.discover_foreign_clones({foreign.path}, known_paths=set(), repo=repo.path)

    assert roots == [foreign.path]


def test_discover_foreign_clones_ignores_a_git_dir_that_does_not_open(repo: GitRepo, tmp_path: Path) -> None:
    """A `.git` entry alone isn't proof of a repository — an interrupted `git init` (or a stray
    one, e.g. directly at `/tmp` on a real machine) leaves a `.git` directory that doesn't
    actually open. This must be skipped, not crash the whole scan."""
    repo.set_origin(_ORIGIN)
    broken = tmp_path / "broken"
    (broken / ".git").mkdir(parents=True)
    nested = broken / "some" / "workspace"
    nested.mkdir(parents=True)

    roots = fcg.discover_foreign_clones({nested}, known_paths=set(), repo=repo.path)

    assert roots == []


def test_discover_foreign_clones_excludes_known_paths(repo: GitRepo) -> None:
    repo.set_origin(_ORIGIN)
    foreign = _foreign_clone(repo)

    roots = fcg.discover_foreign_clones({foreign.path}, known_paths={foreign.path}, repo=repo.path)

    assert roots == []


def test_discover_foreign_clones_excludes_different_project(repo: GitRepo) -> None:
    repo.set_origin(_ORIGIN)
    foreign = repo.clone("foreign")
    foreign.set_origin(_OTHER_ORIGIN)

    roots = fcg.discover_foreign_clones({foreign.path}, known_paths=set(), repo=repo.path)

    assert roots == []


def test_discover_foreign_clones_resolves_a_nested_workspace_to_its_repo_root(repo: GitRepo) -> None:
    """A Bazel workspace can be a *subdirectory* of a clone (a vendored third_party checkout
    built as its own Bazel workspace but not its own git repo) — it must resolve up to the
    clone that owns it, not be treated as its own (nonexistent) foreign clone."""
    repo.set_origin(_ORIGIN)
    foreign = _foreign_clone(repo)
    nested = foreign.path / "third_party" / "vendored"
    nested.mkdir(parents=True)

    roots = fcg.discover_foreign_clones({nested}, known_paths=set(), repo=repo.path)

    assert roots == [foreign.path]


def test_discover_foreign_clones_resolves_a_linked_worktree_to_its_hub(repo: GitRepo) -> None:
    """A foreign clone can itself host further linked worktrees; a candidate workspace that is
    one of those must resolve back to the hub, not be treated as its own separate clone."""
    repo.set_origin(_ORIGIN)
    foreign = _foreign_clone(repo)
    nested_wt = foreign.worktree("nested", "spike")

    roots = fcg.discover_foreign_clones({nested_wt.path}, known_paths=set(), repo=repo.path)

    assert roots == [foreign.path]


def test_classify_foreign_clone_retained_when_a_member_is_dirty(repo: GitRepo) -> None:
    repo.set_origin(_ORIGIN)
    foreign = _foreign_clone(repo)
    (foreign.path / "scratch").write_text("uncommitted\n")

    result = fcg.classify_foreign_clone(foreign.path, source=repo.path, pr_states={})

    assert isinstance(result, fcg.RetainedForeignClone)
    assert str(foreign.path) in result.reason


def test_foreign_clone_with_unreadable_process_inventory_is_review(repo: GitRepo, tmp_path: Path) -> None:
    foreign = _foreign_clone(repo)

    result = fcg.classify_foreign_clone(
        foreign.path, source=repo.path, pr_states={}, proc_root=tmp_path / "missing-proc"
    )

    assert isinstance(result, fcg.ReviewForeignClone)
    assert "FileNotFoundError" in result.reason


def test_foreign_clone_member_inspection_failure_is_review(repo: GitRepo, monkeypatch: pytest.MonkeyPatch) -> None:
    foreign = _foreign_clone(repo)

    def fail(*args: object, **kwargs: object) -> None:
        raise pygit2.GitError("unreadable member")

    monkeypatch.setattr(worktree_gc, "classify_worktree", fail)

    result = fcg.classify_foreign_clone(foreign.path, source=repo.path, pr_states={})

    assert isinstance(result, fcg.ReviewForeignClone)
    assert "unreadable member" in result.reason


def test_classify_foreign_clone_review_when_a_nested_worktree_has_unmerged_work(repo: GitRepo) -> None:
    repo.set_origin(_ORIGIN)
    foreign = _foreign_clone(repo)
    nested_wt = foreign.worktree("nested", "spike")
    nested_wt.commit("novel", "unique\n", "unmerged work")

    result = fcg.classify_foreign_clone(foreign.path, source=repo.path, pr_states={})

    assert isinstance(result, fcg.ReviewForeignClone)
    assert str(nested_wt.path) in result.reason


def test_classify_foreign_clone_reviews_a_closed_pr_with_unmerged_nested_work(repo: GitRepo) -> None:
    repo.set_origin(_ORIGIN)
    foreign = _foreign_clone(repo)
    nested_wt = foreign.worktree("nested", "spike")
    nested_wt.commit("novel", "unique\n", "abandoned attempt")

    result = fcg.classify_foreign_clone(foreign.path, source=repo.path, pr_states={"spike": PrInfo(11, PrState.CLOSED)})

    assert isinstance(result, fcg.ReviewForeignClone)
    assert str(nested_wt.path) in result.reason


def test_classify_foreign_clone_prunes_closed_pr_only_when_git_proves_landing(repo: GitRepo) -> None:
    repo.set_origin(_ORIGIN)
    foreign = _foreign_clone(repo)
    nested_wt = foreign.worktree("nested", "spike")
    nested_wt.commit("shared", "same\n", "abandoned attempt")
    foreign.commit("shared", "same\n", "independent landing on default branch")
    foreign.run("update-ref", "refs/remotes/origin/main", foreign.rev("main"))

    result = fcg.classify_foreign_clone(foreign.path, source=repo.path, pr_states={"spike": PrInfo(11, PrState.CLOSED)})

    assert isinstance(result, fcg.PrunableForeignClone)


def test_prune_foreign_clone_removes_nested_worktrees_then_the_root(repo: GitRepo) -> None:
    repo.set_origin(_ORIGIN)
    foreign = _foreign_clone(repo)
    nested_wt = foreign.worktree("nested", "spike")

    result = fcg.classify_foreign_clone(foreign.path, source=repo.path, pr_states={})
    assert isinstance(result, fcg.PrunableForeignClone)

    outcome = fcg.prune_foreign_clone(result)

    assert outcome == Removed(foreign.path)
    assert not nested_wt.path.exists()
    assert not foreign.path.exists()


@pytest.mark.parametrize("ref", ["refs/heads/spike", "refs/stash", "refs/tags/private"])
def test_foreign_clone_with_unshared_local_work_is_protected(repo: GitRepo, ref: str) -> None:
    foreign = _foreign_clone(repo)
    if ref == "refs/stash":
        (foreign.path / "base").write_text("stashed change\n")
        foreign.run("-c", "user.name=t", "-c", "user.email=t@t", "stash", "push")
    else:
        foreign.run("switch", "-c", "spike")
        foreign.commit("novel", "unique\n", "unpublished work")
        foreign.run("switch", "main")
        if ref == "refs/tags/private":
            foreign.run("tag", "private", "spike")
            foreign.run("branch", "-D", "spike")
        else:
            # The clone's tracking refs alone do not prove what the source has retained.
            foreign.run("update-ref", "refs/remotes/origin/main", "spike")

    assert foreign.run("status", "--porcelain").stdout == ""
    assert pygit2.Oid(hex=foreign.rev(ref)) not in repo.pg()
    result = fcg.classify_foreign_clone(foreign.path, source=repo.path, pr_states={})

    if ref == "refs/stash":
        assert isinstance(result, fcg.RetainedForeignClone)
        assert "stashed work" in result.reason
    else:
        assert isinstance(result, fcg.ReviewForeignClone)
        assert ref in result.reason


def test_foreign_clone_accepts_shared_tag_and_landed_branch(repo: GitRepo) -> None:
    repo.commit("landed", "upstream\n", "landed work")
    repo.run("tag", "shared")
    repo.run("update-ref", "refs/remotes/origin/main", "main")
    repo.run("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
    foreign = _foreign_clone(repo)
    foreign.branch("landed-locally")
    foreign.run("update-ref", "refs/remotes/origin/old", "main~1")

    result = fcg.classify_foreign_clone(foreign.path, source=repo.path, pr_states={})

    assert isinstance(result, fcg.PrunableForeignClone)


def test_foreign_clone_with_broken_ref_is_review(repo: GitRepo) -> None:
    foreign = _foreign_clone(repo)
    (foreign.path / ".git/refs/heads/broken").write_text("not an object ID\n")

    result = fcg.classify_foreign_clone(foreign.path, source=repo.path, pr_states={})

    assert isinstance(result, fcg.ReviewForeignClone)
    assert "broken" in result.reason


def test_foreign_clone_protects_a_ref_in_a_linked_worktree(repo: GitRepo) -> None:
    foreign = _foreign_clone(repo)
    linked = foreign.worktree("nested", "spike")
    linked.commit("novel", "unique\n", "unpublished work")
    linked.run("update-ref", "refs/worktree/private", "HEAD")
    linked.run("reset", "--hard", "main")

    assert pygit2.Oid(hex=linked.rev("refs/worktree/private")) not in repo.pg()
    result = fcg.classify_foreign_clone(foreign.path, source=repo.path, pr_states={})

    assert isinstance(result, fcg.ReviewForeignClone)
    assert "refs/worktree/private" in result.reason


def test_prune_foreign_clone_skips_if_refs_changed_after_classification(repo: GitRepo) -> None:
    foreign = _foreign_clone(repo)
    result = fcg.classify_foreign_clone(foreign.path, source=repo.path, pr_states={})
    assert isinstance(result, fcg.PrunableForeignClone)

    foreign.run("switch", "-c", "spike")
    foreign.commit("novel", "unique\n", "unpublished work")
    foreign.run("switch", "main")

    assert fcg.prune_foreign_clone(result) == Skipped(foreign.path, "local refs changed since classification")
    assert pygit2.Oid(hex=foreign.rev("spike")) not in repo.pg()


if __name__ == "__main__":
    pytest_bazel.main()
