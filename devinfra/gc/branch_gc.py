"""Classify and safely remove local git branches whose work is already merged.

Mirrors worktree_gc's PRUNE/KEEP/REVIEW model, one level up: a *branch* is prunable when
deleting its ref loses nothing, established by either

  * git — its tip adds nothing not already in the default branch (an ancestor, an empty
    branch, or a squash/rebase-merge no-op), reusing `git_repo.content_in_main`;
  * git again, by patch equivalence — every commit it adds has a twin already on the default
    branch (`git_repo.patches_landed_in_main`). This catches the rebase-merged and
    cherry-picked branches whose tree-equality check has decayed: the merge base is thousands
    of commits back, so merging today conflicts even though the work landed long ago; or
  * a merged GitHub PR to the default branch whose head contains the branch tip — the
    squash-merge case that survives even when later default-branch divergence defeats the
    git tree-equality check.

A branch checked out in a worktree cannot be deleted while that worktree exists (git refuses
even `-D`), so classification depends on the worktree scan: a branch held by a retained
worktree is kept, one held by a prunable worktree is eligible but only deletable once that
worktree is gone. Deletion uses `git branch -D` (git's safe `-d` rejects squash-merges).
The default branch is never a candidate.
"""

from __future__ import annotations

import enum
import logging
import subprocess
from dataclasses import dataclass
from pathlib import Path

import pygit2

from devinfra.gc import git_repo
from devinfra.gc.git_repo import content_in_main, patches_landed_in_main
from devinfra.gc.pull_request import PrInfo, PrLookupUnavailable, PrState, pr_phrase
from devinfra.gc.removal import Failed, RemovalResult, Removed, Skipped
from devinfra.gc.verdict import Prunable, Retained, Review
from devinfra.gc.worktree_gc import Classification, PrunableWorktree, RetainedWorktree, ReviewWorktree

logger = logging.getLogger(__name__)


@dataclass(frozen=True, slots=True)
class MainCheckout:
    """Sentinel holder: the branch is checked out in the repo's main worktree."""


type Holder = Classification | MainCheckout | None


class PrunableBranchReason(enum.StrEnum):
    CONTENT_IN_MAIN = enum.auto()
    PR_HEAD_REACHED = enum.auto()  # nothing beyond the head of a merged PR to the default branch
    PATCHES_IN_MAIN = enum.auto()


class RetainedBranchReason(enum.StrEnum):
    DEFAULT_BRANCH = enum.auto()
    MAIN_CHECKOUT = enum.auto()
    HELD_BY_WORKTREE = enum.auto()  # by a retained or review worktree
    OPEN_PR = enum.auto()


class ReviewBranchReason(enum.StrEnum):
    INSPECTION_FAILED = enum.auto()
    PR_STATUS_UNAVAILABLE = enum.auto()
    PR_HEAD_EXCEEDED = enum.auto()  # the merged PR to default does not contain the scanned tip
    UNMERGED = enum.auto()


@dataclass(frozen=True, slots=True)
class PrunableBranch(Prunable):
    branch: str
    reason: PrunableBranchReason
    checkout: Path | None  # the prunable worktree holding it, removed before the branch
    main: str  # the ref the verdict was judged against, e.g. `origin/devel`
    expected_oid: str  # branch tip observed during classification; deletion uses compare-and-delete
    pr: PrInfo | None  # set for PR_HEAD_REACHED; for CONTENT_IN_MAIN when the branch has a merged or closed PR


@dataclass(frozen=True, slots=True)
class RetainedBranch(Retained):
    branch: str
    reason: RetainedBranchReason
    checkout: Path | None = None  # set for HELD_BY_WORKTREE: the worktree holding it
    pr: PrInfo | None = None  # set for OPEN_PR


@dataclass(frozen=True, slots=True)
class ReviewBranch(Review):
    branch: str
    reason: ReviewBranchReason
    main: str  # the ref the verdict was judged against, e.g. `origin/devel`
    pr: PrInfo | None = None  # set for PR_HEAD_EXCEEDED
    detail: str | None = None


type BranchClassification = PrunableBranch | RetainedBranch | ReviewBranch


def describe_reason(item: BranchClassification) -> str:
    match item:
        case ReviewBranch(reason=ReviewBranchReason.INSPECTION_FAILED, detail=str() as detail):
            return f"cannot inspect: {detail}"
        case ReviewBranch(reason=ReviewBranchReason.PR_STATUS_UNAVAILABLE, detail=str() as detail):
            return f"cannot confirm GitHub PR status: {detail}"
        case PrunableBranch(reason=PrunableBranchReason.CONTENT_IN_MAIN, main=main, pr=pr):
            return f"changes already in {main}" + (f" ({pr_phrase(pr)})" if pr is not None else "")
        case PrunableBranch(reason=PrunableBranchReason.PR_HEAD_REACHED, pr=PrInfo() as pr):
            return f"{pr_phrase(pr)}; nothing beyond the {pr.state.lower()} head"
        case PrunableBranch(reason=PrunableBranchReason.PATCHES_IN_MAIN, main=main):
            return f"every commit has an equivalent already on {main}"
        case RetainedBranch(reason=RetainedBranchReason.DEFAULT_BRANCH):
            return "default branch"
        case RetainedBranch(reason=RetainedBranchReason.MAIN_CHECKOUT):
            return "checked out in main checkout"
        case RetainedBranch(reason=RetainedBranchReason.HELD_BY_WORKTREE, checkout=Path() as checkout):
            return f"checked out in retained worktree {checkout}"
        case RetainedBranch(reason=RetainedBranchReason.OPEN_PR, pr=PrInfo() as pr):
            return pr_phrase(pr)
        case ReviewBranch(reason=ReviewBranchReason.PR_HEAD_EXCEEDED, pr=PrInfo() as pr):
            return f"{pr_phrase(pr)} but its head does not contain this branch tip"
        case ReviewBranch(reason=ReviewBranchReason.UNMERGED, main=main):
            return f"commits not in {main}"
        case _:
            raise ValueError(f"{item=} lacks the data its reason cites")


def local_branches(pg: pygit2.Repository) -> list[str]:
    return sorted(pg.branches.local)


def branch_holders(repo: Path) -> dict[str, Path]:
    """Each branch that is checked out, mapped to the worktree holding it (main included)."""
    return {wt.branch: wt.path for wt in git_repo.list_worktrees(repo) if wt.branch}


# TODO(https://github.com/agentydragon/ducktape/issues/22093): Decide branch-cleanup ownership with branch_inventory.
def classify_branch(
    name: str,
    *,
    pg: pygit2.Repository,
    main: str,
    default_branch: str,
    pr: PrInfo | PrLookupUnavailable | None,
    holder: Holder,
) -> BranchClassification:
    """Classify one branch, reporting inspection failures without blocking other branches."""
    try:
        return _classify_branch(name, pg=pg, main=main, default_branch=default_branch, pr=pr, holder=holder)
    except git_repo.INSPECTION_ERRORS as error:
        detail = f"{type(error).__name__}: {error}"
        logger.warning("Cannot inspect branch %s in %s: %s", name, pg.path, detail)
        return ReviewBranch(name, ReviewBranchReason.INSPECTION_FAILED, main, detail=detail)


def _classify_branch(
    name: str,
    *,
    pg: pygit2.Repository,
    main: str,
    default_branch: str,
    pr: PrInfo | PrLookupUnavailable | None,
    holder: Holder,
) -> BranchClassification:
    if name == default_branch:
        return RetainedBranch(name, RetainedBranchReason.DEFAULT_BRANCH)
    if isinstance(holder, MainCheckout):
        return RetainedBranch(name, RetainedBranchReason.MAIN_CHECKOUT)
    if isinstance(holder, RetainedWorktree | ReviewWorktree):
        return RetainedBranch(name, RetainedBranchReason.HELD_BY_WORKTREE, checkout=holder.worktree.path)
    if isinstance(pr, PrLookupUnavailable):
        return ReviewBranch(name, ReviewBranchReason.PR_STATUS_UNAVAILABLE, main, detail=pr.detail)
    if pr is not None and pr.state is PrState.OPEN:
        return RetainedBranch(name, RetainedBranchReason.OPEN_PR, pr=pr)

    # holder is None or a PrunableWorktree (removed before the branch is deleted).
    checkout = holder.worktree.path if isinstance(holder, PrunableWorktree) else None
    branch_oid = pg.branches.local[name].peel(pygit2.Commit).id
    expected_oid = str(branch_oid)
    if content_in_main(pg, branch_oid, main):
        return PrunableBranch(name, PrunableBranchReason.CONTENT_IN_MAIN, checkout, main, expected_oid, pr)
    merged_tip_matches = None
    if pr is not None and pr.state is PrState.MERGED and pr.base_ref == default_branch:
        merged_tip_matches = git_repo.pr_head_contains_tip(pg, branch_oid, pr.head_sha)
    if merged_tip_matches is True:
        return PrunableBranch(name, PrunableBranchReason.PR_HEAD_REACHED, checkout, main, expected_oid, pr)
    # Last, because it is the only check here that shells out: ~200ms, worth paying for the
    # handful of branches otherwise bound for REVIEW but not for every branch in the repo.
    # The cheaper tests above also name a more specific reason when they apply.
    if patches_landed_in_main(Path(pg.path), expected_oid, main):
        return PrunableBranch(name, PrunableBranchReason.PATCHES_IN_MAIN, checkout, main, expected_oid, None)
    if merged_tip_matches is False:
        return ReviewBranch(name, ReviewBranchReason.PR_HEAD_EXCEEDED, main, pr)
    return ReviewBranch(name, ReviewBranchReason.UNMERGED, main)


def delete_branch(repo: Path, name: str, *, expected_oid: str) -> RemovalResult[str]:
    """Delete the branch only if its tip still matches the scan and no worktree checks it out."""
    try:
        if any(worktree.branch == name for worktree in git_repo.list_worktrees(repo)):
            return Skipped(name, "branch is checked out in a worktree")
        outcome = git_repo.git(repo, "update-ref", "--no-deref", "-d", f"refs/heads/{name}", expected_oid, check=False)
    except (OSError, subprocess.SubprocessError) as error:
        return Failed(name, str(error))
    if outcome.returncode == 0:
        try:
            _remove_branch_config(repo, name)
        except (OSError, subprocess.SubprocessError, git_repo.GitError) as error:
            return Failed(name, f"branch ref deleted but its configuration could not be removed: {error}")
        return Removed(name)
    try:
        current = git_repo.git(repo, "show-ref", "--verify", "--hash", f"refs/heads/{name}", check=False)
    except (OSError, subprocess.SubprocessError) as error:
        return Failed(name, f"compare-and-delete failed and the branch tip could not be rechecked: {error}")
    if current.returncode == 1:
        return Skipped(name, "branch no longer exists")
    if current.returncode != 0:
        return Failed(name, current.stderr.strip() or "could not recheck branch tip after compare-and-delete failed")
    if current.stdout.strip().lower() != expected_oid.lower():
        return Skipped(name, "branch tip changed since scan")
    return Failed(name, outcome.stderr.strip() or "git branch -D failed")


def _remove_branch_config(repo: Path, name: str) -> None:
    """Remove branch.<name> configuration that `git branch -D` removes with the ref."""
    entries = git_repo.git(repo, "config", "--null", "--local", "--get-regexp", r"^branch\.", check=False)
    if entries.returncode == 1:
        return  # No local branch configuration.
    if entries.returncode != 0:
        raise git_repo.GitError(entries.stderr.strip() or "cannot inspect local branch configuration")
    section_prefix = f"branch.{name}."
    present = any(
        (key := record.partition("\n")[0]).startswith(section_prefix) and "." not in key.removeprefix(section_prefix)
        for record in entries.stdout.split("\0")
    )
    if not present:
        return
    selector = f"branch.{name}"
    outcome = git_repo.git(repo, "config", "--local", "--remove-section", selector, check=False)
    if outcome.returncode != 0:
        raise git_repo.GitError(outcome.stderr.strip() or f"cannot remove {selector} configuration")
