from __future__ import annotations

import asyncio
import logging
import os
import shutil
import sys
from collections import Counter
from collections.abc import Callable, Sequence
from dataclasses import dataclass
from pathlib import Path

import humanize

from devinfra.gc import (
    branch_gc,
    foreign_clone_gc,
    git_repo,
    output_base_removal,
    repo_contents_cache_gc,
    workspace_scan,
    worktree_gc,
)
from devinfra.gc.branch_gc import BranchClassification, PrunableBranch
from devinfra.gc.foreign_clone_gc import PrunableForeignClone
from devinfra.gc.output_base_gc import PrunableBase
from devinfra.gc.progress_reporter import ProgressReporter
from devinfra.gc.pull_request import PrStates
from devinfra.gc.removal import Failed, RemovalResult, Removed, Skipped
from devinfra.gc.repo_contents_cache_gc import PrunableEntry
from devinfra.gc.scan_progress import NULL_PROGRESS
from devinfra.gc.verdict import verdict_of
from devinfra.gc.worktree_gc import Classification, PrunableWorktree

logger = logging.getLogger(__name__)


def active_worktree(repo: Path) -> Path | None:
    toplevel = git_repo.git(repo, "rev-parse", "--show-toplevel", check=False).stdout.strip()
    return Path(toplevel) if toplevel else None


def short(path: Path) -> str:
    return os.fspath(path).replace(os.fspath(Path.home()), "~")


@dataclass(frozen=True, slots=True)
class RunContext:
    repo: Path
    workers: int
    prs: PrStates


async def run_bounded[T, R](
    items: Sequence[T], function: Callable[[T], R], *, workers: int, on_done: Callable[[R], None] | None = None
) -> list[R]:
    """Run blocking `function` over `items` on worker threads, `workers` at a time; results are in
    `items` order. `function` must be independent per item. `on_done` sees each result as it
    finishes, on the event-loop thread."""
    semaphore = asyncio.Semaphore(workers)

    async def run_one(item: T) -> R:
        async with semaphore:
            result = await asyncio.to_thread(function, item)
        if on_done is not None:
            on_done(result)
        return result

    return list(await asyncio.gather(*(run_one(item) for item in items)))


@dataclass(frozen=True, slots=True)
class _RemovalLabels[S]:
    """How one domain's removal results read in the report."""

    noun: str  # "worktree": "REMOVED worktree <subject>"
    plural: str  # "worktrees": the collapsed "SKIPPED 3 worktrees: <reason>"
    summary: str  # "Worktrees": heads the summary line
    verb: str  # "removed" or "deleted"
    subject: Callable[[S], str]
    leftover: str | None = None  # names `Failed.leftover` in the line, e.g. "quarantine"


@dataclass(frozen=True, slots=True)
class _RemovalOutcome[S]:
    removed: frozenset[S]
    ok: bool


_WORKTREE_LABELS = _RemovalLabels("worktree", "worktrees", "Worktrees", "removed", short)
_BRANCH_LABELS = _RemovalLabels("branch", "branches", "Branches", "deleted", str)
_BASE_LABELS = _RemovalLabels("base", "bases", "Bases", "deleted", short, leftover="quarantine")
_FOREIGN_CLONE_LABELS = _RemovalLabels("foreign clone", "foreign clones", "Foreign clones", "removed", short)


def _removal_outcome[S](result: RemovalResult[S]) -> str:
    match result:
        case Removed():
            return "REMOVED"
        case Skipped():
            return "SKIPPED"
        case Failed():
            return "FAILED"


async def _remove_all[T, S](
    items: Sequence[T], function: Callable[[T], RemovalResult[S]], labels: _RemovalLabels[S], *, workers: int
) -> list[RemovalResult[S]]:
    """Run the removals with a live removed/skipped/failed row; the caller reports once it clears."""
    with ProgressReporter.for_removals() as progress:
        progress.start_phase(labels.plural, len(items))
        return await run_bounded(
            items,
            function,
            workers=workers,
            on_done=lambda result: progress.record(labels.plural, _removal_outcome(result)),
        )


def _nothing_to_remove[S]() -> _RemovalOutcome[S]:
    return _RemovalOutcome(frozenset(), ok=True)


def _report_removals[S](
    results: Sequence[RemovalResult[S]], labels: _RemovalLabels[S], *, itemize: bool = True, summary_suffix: str = ""
) -> _RemovalOutcome[S]:
    """Print one removal step's results and its summary line.

    Failures always print. With `itemize` off, removals are silent and skips collapse to one
    line per distinct reason.
    """
    removed: set[S] = set()
    skip_reasons: Counter[str] = Counter()
    failed = 0
    for result in results:
        name = labels.subject(result.subject)
        match result:
            case Removed():
                removed.add(result.subject)
                if itemize:
                    print(f"{labels.verb.upper()} {labels.noun} {name}")
            case Skipped():
                skip_reasons[result.reason] += 1
                if itemize:
                    print(f"SKIPPED {labels.noun} {name}: {result.reason}", file=sys.stderr)
            case Failed():
                failed += 1
                leftover = (
                    f"; {labels.leftover}={result.leftover}"
                    if labels.leftover is not None and result.leftover is not None
                    else ""
                )
                print(f"FAILED {labels.noun} {name}: {result.error}{leftover}", file=sys.stderr)
    if not itemize:
        for reason, count in skip_reasons.items():
            print(f"SKIPPED {count} {labels.plural}: {reason}", file=sys.stderr)
    skipped = skip_reasons.total()
    print(f"{labels.summary}: {len(removed)} {labels.verb}, {skipped} skipped, {failed} failed{summary_suffix}")
    return _RemovalOutcome(frozenset(removed), ok=failed == 0)


async def apply_worktree_removals(context: RunContext, worktrees: list[Classification]) -> _RemovalOutcome[Path]:
    """Remove every prunable worktree from the scan."""
    candidates = [item for item in worktrees if isinstance(item, PrunableWorktree)]
    if not candidates:
        return _nothing_to_remove()
    logger.info("Removing %d worktrees", len(candidates))

    def remove_one(item: PrunableWorktree) -> RemovalResult[Path]:
        logger.info("Removing worktree %s", item.worktree.path)
        return worktree_gc.remove_worktree(context.repo, item.worktree.path)

    return _report_removals(
        await _remove_all(candidates, remove_one, _WORKTREE_LABELS, workers=context.workers), _WORKTREE_LABELS
    )


def apply_branch_deletions(repo: Path, branches: list[BranchClassification]) -> _RemovalOutcome[str]:
    """Delete every prunable branch from the scan."""
    candidates = [item for item in branches if isinstance(item, PrunableBranch)]
    if not candidates:
        return _nothing_to_remove()
    logger.info("Deleting %d branches", len(candidates))
    results = []
    for index, item in enumerate(candidates, start=1):
        logger.info("Deleting branch %d/%d %s", index, len(candidates), item.branch)
        results.append(branch_gc.delete_branch(repo, item.branch, expected_oid=item.expected_oid))
    return _report_removals(results, _BRANCH_LABELS)


async def apply_base_deletions(
    candidates: Sequence[PrunableBase], *, output_user_root: Path, workers: int
) -> _RemovalOutcome[Path]:
    """Delete the given prunable output bases; `delete_prunable_bases` revalidates each one under
    its Bazel lock, so the caller's scan needs no refresh beyond what it already knows."""
    if not candidates:
        return _nothing_to_remove()
    free_before = shutil.disk_usage(output_user_root).free
    results = await _remove_all(candidates, output_base_removal.delete_prunable_base, _BASE_LABELS, workers=workers)
    free_change = shutil.disk_usage(output_user_root).free - free_before
    return _report_removals(
        results, _BASE_LABELS, summary_suffix=f"; free-space change {humanize.naturalsize(free_change, binary=True)}"
    )


async def apply_repo_cache_deletions(
    candidates: Sequence[PrunableEntry],
    *,
    output_user_root: Path,
    session_bases: Sequence[Path],
    verbose: bool,
    workers: int,
) -> _RemovalOutcome[Path]:
    """Delete the given unreferenced repo-cache entries.

    `delete_prunable_entries` revalidates each entry under Bazel's cache lock against a fresh
    link pass, so the caller's classification needs no refresh.
    """
    if not candidates:
        return _nothing_to_remove()
    contents = repo_contents_cache_gc.repo_contents_cache(output_user_root)
    free_before = shutil.disk_usage(contents).free
    trashed = await asyncio.to_thread(
        repo_contents_cache_gc.trash_prunable_entries,
        candidates,
        contents=contents,
        output_user_root=output_user_root,
        session_bases=session_bases,
    )
    labels: _RemovalLabels[Path] = _RemovalLabels(
        "repo-cache entry",
        "repo-cache entries",
        "Repo cache",
        "deleted",
        lambda path: os.path.relpath(path, contents),
        leftover="trash",
    )
    results = [
        *trashed.results,
        *await _remove_all(
            trashed.trashed, lambda item: repo_contents_cache_gc.empty_trash(*item), labels, workers=workers
        ),
    ]
    free_change = shutil.disk_usage(contents).free - free_before
    return _report_removals(
        results,
        labels,
        itemize=verbose,
        summary_suffix=f"; free-space change {humanize.naturalsize(free_change, binary=True)}",
    )


async def apply_foreign_clone_deletions(
    context: RunContext, output_user_root: Path, session_bases: Sequence[Path]
) -> _RemovalOutcome[Path]:
    """Remove every prunable foreign clone.

    Fresh discovery + classification right here is the revalidation: nothing computed before
    this call is reused, so a clone that turned dirty (or gained an open PR) in the meantime is
    never passed to `prune_foreign_clone`.
    """
    roots = workspace_scan.foreign_clone_roots(context.repo, output_user_root, session_bases=session_bases)
    active_path = active_worktree(context.repo)

    def classify_one(root: Path) -> foreign_clone_gc.ForeignCloneClassification:
        return foreign_clone_gc.classify_foreign_clone(
            root, source=context.repo, pr_states=context.prs, active_path=active_path
        )

    classifications = workspace_scan.parallel_classify(
        roots,
        lambda: classify_one,
        phase="foreign_clones",
        noun="foreign clone",
        progress=NULL_PROGRESS,
        category_of=verdict_of,
        describe=str,
        workers=context.workers,
    )
    candidates = [item for item in classifications if isinstance(item, PrunableForeignClone)]
    if not candidates:
        return _nothing_to_remove()
    logger.info("Removing %d foreign clones", len(candidates))
    return _report_removals(
        await _remove_all(
            candidates, foreign_clone_gc.prune_foreign_clone, _FOREIGN_CLONE_LABELS, workers=context.workers
        ),
        _FOREIGN_CLONE_LABELS,
    )
