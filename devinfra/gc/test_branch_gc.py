from enum import StrEnum
from pathlib import Path

import pygit2
import pytest
import pytest_bazel

from devinfra.gc import branch_gc as bg
from devinfra.gc.conftest import GitRepo
from devinfra.gc.git_repo import Worktree
from devinfra.gc.pull_request import PrInfo, PrLookupUnavailable, PrState
from devinfra.gc.removal import Removed, Skipped
from devinfra.gc.worktree_gc import RetainedWorktree, RetainedWorktreeReason


def _classify(
    repo: GitRepo,
    name: str,
    *,
    pr: PrInfo | PrLookupUnavailable | None = None,
    holder: bg.Holder = None,
    default_branch: str = "main",
) -> bg.BranchClassification:
    pg = pygit2.Repository(str(repo.path))
    return bg.classify_branch(name, pg=pg, main="main", default_branch=default_branch, pr=pr, holder=holder)


def test_ancestor_branch_is_prunable(repo: GitRepo) -> None:
    repo.branch("feature")
    repo.commit("later", "1\n", "advance main")  # feature is now an ancestor of main
    result = _classify(repo, "feature")
    assert isinstance(result, bg.PrunableBranch)
    assert (result.reason, result.main) == (bg.PrunableBranchReason.CONTENT_IN_MAIN, "main")


def test_empty_branch_is_prunable(repo: GitRepo) -> None:
    repo.branch("feature")
    assert _classify(repo, "feature").reason is bg.PrunableBranchReason.CONTENT_IN_MAIN


def test_missing_branch_object_is_review(repo: GitRepo) -> None:
    repo.branch("broken")
    missing_oid = "794f4d3258eb250245ed15b44928838ab852e157"
    (repo.path / ".git" / "refs" / "heads" / "broken").write_text(f"{missing_oid}\n")

    result = _classify(repo, "broken")

    assert isinstance(result, bg.ReviewBranch)
    assert result.reason is bg.ReviewBranchReason.INSPECTION_FAILED
    assert "refs/heads/broken" in bg.describe_reason(result)
    assert repo.has_branch("broken")
    assert (repo.path / ".git" / "refs" / "heads" / "broken").read_text().strip() == missing_oid


def test_closed_pr_branch_is_prunable_when_local_content_proves_landing(repo: GitRepo) -> None:
    wt = repo.worktree("wt", "feature")
    wt.commit("shared", "same\n", "add on branch")
    repo.commit("shared", "same\n", "same change squashed onto main")
    pr = PrInfo(11, PrState.CLOSED, head_sha=repo.rev("feature"), base_ref="main")

    result = _classify(repo, "feature", pr=pr)

    assert isinstance(result, bg.PrunableBranch)
    assert (result.reason, result.pr) == (bg.PrunableBranchReason.CONTENT_IN_MAIN, pr)


def test_squash_merged_branch_survives_missing_blob(repo: GitRepo, monkeypatch: pytest.MonkeyPatch) -> None:
    # A partial clone (`blob:none`) may not have fetched every blob the pygit2 three-way merge
    # in content_in_main touches, and libgit2 has no lazy-fetch fallback for that (unlike the
    # `git` CLI `patches_landed_in_main` shells out to). Simulate the missing-object error and
    # check classification still lands on the git-CLI fallback instead of crashing.
    wt = repo.worktree("wt", "feature")
    wt.commit("shared", "same\n", "add on branch")
    repo.commit("shared", "same\n", "same change squashed onto main")

    def _raise_missing_object(*_args: object, **_kwargs: object) -> pygit2.Index:
        raise KeyError("object not found - no match for id deadbeef")

    monkeypatch.setattr(pygit2.Repository, "merge_commits", _raise_missing_object)
    assert _classify(repo, "feature").reason is bg.PrunableBranchReason.PATCHES_IN_MAIN


def test_unique_branch_no_pr_is_review(repo: GitRepo) -> None:
    wt = repo.worktree("wt", "feature")
    wt.commit("novel", "unique\n", "unmerged work")
    result = _classify(repo, "feature")
    assert isinstance(result, bg.ReviewBranch)
    assert (result.reason, result.main) == (bg.ReviewBranchReason.UNMERGED, "main")


def test_merged_pr_with_content_in_main_is_prunable(repo: GitRepo) -> None:
    repo.branch("feature")
    repo.commit("later", "1\n", "advance main")
    pr = PrInfo(5, PrState.MERGED, base_ref="main")
    result = _classify(repo, "feature", pr=pr)
    assert (result.reason, result.pr) == (bg.PrunableBranchReason.CONTENT_IN_MAIN, pr)


def test_squash_merged_pr_beyond_git_proof_is_prunable(repo: GitRepo) -> None:
    # main squash-merged two feature commits into one, then moved the same file on past it:
    # the git tree-merge now conflicts, and no single feature commit has a patch-equivalent on
    # main, so only the PR's merged head SHA proves nothing is lost.
    wt = repo.worktree("wt", "feature")
    wt.commit("f", "A\n", "feature change")
    wt.commit("f", "A\nB\n", "feature follow-up")
    head = repo.rev("feature")
    repo.commit("f", "A\nB\n", "squash-merge onto main")
    repo.commit("f", "C\n", "main advances past the squash")
    pr = PrInfo(7, PrState.MERGED, head_sha=head, base_ref="main")
    result = _classify(repo, "feature", pr=pr)
    assert isinstance(result, bg.PrunableBranch)
    assert (result.reason, result.pr, result.main) == (bg.PrunableBranchReason.PR_HEAD_REACHED, pr, "main")


def test_branch_advanced_past_merged_head_is_review(repo: GitRepo) -> None:
    wt = repo.worktree("wt", "feature")
    wt.commit("f", "A\n", "feature change")
    head = repo.rev("feature")  # the merged tip
    wt.commit("extra", "more\n", "work past the merge")  # feature advances beyond it
    repo.commit("f", "A\n", "squash-merge onto main")
    repo.commit("f", "B\n", "main advances")
    pr = PrInfo(7, PrState.MERGED, head_sha=head, base_ref="main")
    result = _classify(repo, "feature", pr=pr)
    assert isinstance(result, bg.ReviewBranch)
    assert (result.reason, result.pr, result.main) == (bg.ReviewBranchReason.PR_HEAD_EXCEEDED, pr, "main")


def test_closed_pr_with_nothing_beyond_its_head_is_still_unmerged(repo: GitRepo) -> None:
    wt = repo.worktree("wt", "feature")
    wt.commit("f", "A\n", "abandoned attempt")
    head = repo.rev("feature")
    pr = PrInfo(11, PrState.CLOSED, head_sha=head, base_ref="main")
    result = _classify(repo, "feature", pr=pr)
    assert isinstance(result, bg.ReviewBranch)
    assert result.reason is bg.ReviewBranchReason.UNMERGED


def test_branch_advanced_past_closed_head_is_review(repo: GitRepo) -> None:
    wt = repo.worktree("wt", "feature")
    wt.commit("f", "A\n", "the closed PR's tip")
    head = repo.rev("feature")
    wt.commit("extra", "more\n", "work after the PR was closed")
    pr = PrInfo(11, PrState.CLOSED, head_sha=head, base_ref="main")
    result = _classify(repo, "feature", pr=pr)
    assert isinstance(result, bg.ReviewBranch)
    assert result.reason is bg.ReviewBranchReason.UNMERGED


def test_merged_pr_to_other_base_does_not_prove_branch_landed(repo: GitRepo) -> None:
    wt = repo.worktree("wt", "feature")
    wt.commit("novel", "unique\n", "work merged into another branch")
    pr = PrInfo(12, PrState.MERGED, head_sha=repo.rev("feature"), base_ref="release")

    result = _classify(repo, "feature", pr=pr)

    assert isinstance(result, bg.ReviewBranch)
    assert result.reason is bg.ReviewBranchReason.UNMERGED


def test_open_pr_is_kept(repo: GitRepo) -> None:
    wt = repo.worktree("wt", "feature")
    wt.commit("novel", "unique\n", "work in review")
    pr = PrInfo(9, PrState.OPEN)
    result = _classify(repo, "feature", pr=pr)
    assert (result.reason, result.pr) == (bg.RetainedBranchReason.OPEN_PR, pr)


def test_unknown_github_pr_status_requires_review_even_if_tip_is_in_main(repo: GitRepo) -> None:
    repo.branch("feature")
    repo.commit("later", "1\n", "advance main")

    result = _classify(repo, "feature", pr=PrLookupUnavailable("GitHub API request failed"))

    assert isinstance(result, bg.ReviewBranch)
    assert result.reason is bg.ReviewBranchReason.PR_STATUS_UNAVAILABLE
    assert "GitHub API request failed" in bg.describe_reason(result)


def test_branch_in_retained_worktree_is_kept(repo: GitRepo) -> None:
    repo.branch("feature")
    worktree = Worktree(path=Path("/wt"), branch="feature")
    holder = RetainedWorktree(worktree, RetainedWorktreeReason.UNCOMMITTED_CHANGES, None)
    result = _classify(repo, "feature", holder=holder)
    assert isinstance(result, bg.RetainedBranch)
    assert (result.reason, result.checkout) == (bg.RetainedBranchReason.HELD_BY_WORKTREE, worktree.path)


def test_delete_branch_removes_it(repo: GitRepo) -> None:
    repo.branch("feature")
    repo.branch("feature.topic")
    repo.run("config", "branch.feature.remote", "origin")
    repo.run("config", "branch.feature.topic.remote", "origin")
    expected_oid = repo.rev("feature")
    assert bg.delete_branch(repo.path, "feature", expected_oid=expected_oid) == Removed("feature")
    assert not repo.has_branch("feature")
    config = (repo.path / ".git" / "config").read_text()
    assert '[branch "feature"]' not in config
    assert '[branch "feature.topic"]' in config
    assert repo.has_branch("feature.topic")
    assert bg.delete_branch(repo.path, "feature.topic", expected_oid=repo.rev("feature.topic")) == Removed(
        "feature.topic"
    )
    assert '[branch "feature.topic"]' not in (repo.path / ".git" / "config").read_text()


def test_delete_branch_without_tracking_config(repo: GitRepo) -> None:
    repo.branch("feature")

    assert bg.delete_branch(repo.path, "feature", expected_oid=repo.rev("feature")) == Removed("feature")


def test_delete_branch_fails_when_checked_out(repo: GitRepo) -> None:
    worktree = repo.worktree("wt", "feature")
    expected_oid = repo.rev("feature")
    assert bg.delete_branch(repo.path, "feature", expected_oid=expected_oid) == Skipped(
        "feature", "branch is checked out in a worktree"
    )
    assert worktree.path.exists()


def test_delete_branch_skips_when_tip_changed_since_scan(repo: GitRepo) -> None:
    repo.branch("feature")
    classification = _classify(repo, "feature")
    assert isinstance(classification, bg.PrunableBranch)
    repo.commit("later", "1\n", "advance main")
    repo.run("branch", "-f", "feature", "HEAD")

    result = bg.delete_branch(repo.path, "feature", expected_oid=classification.expected_oid)

    assert result == Skipped("feature", "branch tip changed since scan")
    assert repo.has_branch("feature")


def test_patch_equivalence_uses_the_tip_captured_during_classification(
    repo: GitRepo, monkeypatch: pytest.MonkeyPatch
) -> None:
    wt = repo.worktree("wt", "feature")
    wt.commit("novel", "unique\n", "unmerged work")
    expected_oid = repo.rev("feature")
    observed_heads: list[str] = []

    def patches_landed(_repo: Path, head: str, _main: str) -> bool:
        observed_heads.append(head)
        return True

    monkeypatch.setattr(bg, "patches_landed_in_main", patches_landed)

    result = _classify(repo, "feature")

    assert isinstance(result, bg.PrunableBranch)
    assert observed_heads == [expected_oid]
    assert result.expected_oid == expected_oid


def test_cherry_picked_branch_past_the_tree_check_is_prunable(repo: GitRepo) -> None:
    """A branch whose commit landed by cherry-pick, on a main that has since moved past it.

    This is the shape the tree-equality check decays on: main took the same patch and then
    kept editing the same file, so merging the branch in today conflicts and
    `content_in_main` reports it unlanded. Patch equivalence still recognises it, with no PR
    to appeal to.
    """
    context = "first\nsecond\nthird\nfourth\n"
    repo.commit("f", context + "old\n", "base")
    wt = repo.worktree("wt", "feature")
    wt.commit("f", context + "a b\n", "feature change")
    repo.commit("f", "new header\n" + context + "old\n", "shift the lines")
    repo.run("cherry-pick", repo.rev("feature"))
    repo.commit("f", "new header\n" + context + "later\n", "main advances past the cherry-pick")

    result = _classify(repo, "feature", pr=None)
    assert isinstance(result, bg.PrunableBranch)
    assert (result.reason, result.main) == (bg.PrunableBranchReason.PATCHES_IN_MAIN, "main")


def test_branch_with_a_whitespace_distinct_patch_stays_review(repo: GitRepo) -> None:
    repo.commit("code.py", 'value = "old"\n', "base")
    wt = repo.worktree("wt", "feature")
    wt.commit("code.py", 'value = "a b"\n', "feature change")
    repo.commit("code.py", 'value = "ab"\n', "upstream change")

    assert _classify(repo, "feature", pr=None).reason is bg.ReviewBranchReason.UNMERGED


def test_branch_that_updates_different_binary_paths_stays_review(repo: GitRepo) -> None:
    for name in ("a.bin", "b.bin", "c.bin"):
        repo.commit(name, "\x00before", "base")
    wt = repo.worktree("wt", "feature")
    for target, second in ((wt, "b.bin"), (repo, "c.bin")):
        for name in ("a.bin", second):
            (target.path / name).write_bytes(b"\x00after")
        target.run("-c", "user.name=test", "-c", "user.email=test@example.invalid", "commit", "-am", "binary updates")

    assert _classify(repo, "feature", pr=None).reason is bg.ReviewBranchReason.UNMERGED


def test_branch_with_an_unlanded_commit_stays_review(repo: GitRepo) -> None:
    """One equivalent commit is not enough — an unlanded sibling must still hold it back."""
    wt = repo.worktree("wt", "feature")
    wt.commit("f", "A\n", "landed change")
    repo.run("cherry-pick", repo.rev("feature"))
    wt.commit("g", "never\n", "change main never took")

    assert _classify(repo, "feature", pr=None).reason is bg.ReviewBranchReason.UNMERGED


_MAIN = "origin/test-main"
_PR = PrInfo(7421, PrState.MERGED, base_ref="test-main")


def _populated(reason: StrEnum) -> bg.BranchClassification:
    """The classification `reason` belongs to, carrying all the evidence a reason can cite."""
    branch = "feature"
    match reason:
        case bg.PrunableBranchReason():
            return bg.PrunableBranch(branch, reason, Path("/wt"), _MAIN, "deadbeef", _PR)
        case bg.RetainedBranchReason():
            return bg.RetainedBranch(branch, reason, Path("/wt"), _PR)
        case bg.ReviewBranchReason():
            return bg.ReviewBranch(branch, reason, _MAIN, _PR, detail="test error")
    raise TypeError(reason)


@pytest.mark.parametrize(
    "reason", [*bg.PrunableBranchReason, *bg.RetainedBranchReason, *bg.ReviewBranchReason], ids=str
)
def test_every_reason_is_described(reason: StrEnum) -> None:
    assert bg.describe_reason(_populated(reason))


@pytest.mark.parametrize(
    ("reason", "evidence"),
    [
        pytest.param(bg.PrunableBranchReason.PR_HEAD_REACHED, str(_PR.number), id="pr-head-reached"),
        pytest.param(bg.PrunableBranchReason.CONTENT_IN_MAIN, str(_PR.number), id="content-with-pr"),
        pytest.param(bg.RetainedBranchReason.OPEN_PR, str(_PR.number), id="open-pr"),
        pytest.param(bg.ReviewBranchReason.PR_HEAD_EXCEEDED, str(_PR.number), id="pr-head-exceeded"),
        pytest.param(bg.RetainedBranchReason.HELD_BY_WORKTREE, "/wt", id="holder"),
        pytest.param(bg.PrunableBranchReason.CONTENT_IN_MAIN, _MAIN, id="content-main"),
        pytest.param(bg.PrunableBranchReason.PATCHES_IN_MAIN, _MAIN, id="patches-main"),
        pytest.param(bg.ReviewBranchReason.UNMERGED, _MAIN, id="unmerged-main"),
    ],
)
def test_the_description_names_what_the_reason_cites(reason: StrEnum, evidence: str) -> None:
    assert evidence in bg.describe_reason(_populated(reason))


if __name__ == "__main__":
    pytest_bazel.main()
