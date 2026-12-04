"""The single joint scan over local development state — worktrees, branches, output bases.

The three domains are coupled, so they are classified in one flow rather than three
independent passes: worktrees are the root; a branch's fate depends on the worktree holding
it, and a base's on whether its workspace (a worktree) survives. `scan_workspace` classifies
worktrees first, then branches against that result, then bases (annotating a retained base
whose workspace is a prunable worktree). It is network-free — PR state is injected — so the
CLI owns GitHub access and this stays unit-testable offline.

`annotate_bases` is the bases-only path. A base's own PRUNE/KEEP verdict is decided by
`output_base_gc` from the filesystem alone; the joint scan is needed only for the annotation
on a *retained* base whose workspace is a prunable worktree. So the caller inspects the bases
first and this classifies just the handful of worktrees that are some base's workspace —
never the whole repo, and never any branch. On a checkout with a hundred worktrees that is
the difference between five seconds and forty.
"""

from __future__ import annotations

import dataclasses
import logging
import subprocess
import threading
from collections.abc import Callable, Sequence
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass, field
from pathlib import Path

from devinfra.gc import branch_gc, foreign_clone_gc, git_repo, output_base_gc, worktree_gc
from devinfra.gc.branch_gc import BranchClassification, Holder, MainCheckout
from devinfra.gc.foreign_clone_gc import ForeignCloneClassification
from devinfra.gc.output_base_gc import Inspection, RetainedBase
from devinfra.gc.pull_request import PrInfo
from devinfra.gc.scan_progress import NULL_PROGRESS, ProgressCategory, ProgressSink
from devinfra.gc.verdict import verdict_of
from devinfra.gc.worktree_gc import Classification, PrunableWorktree

logger = logging.getLogger(__name__)

# Configurable (the CLI exposes `--workers`) since the right count depends on the machine and
# disk, not the code.
DEFAULT_CLASSIFY_WORKERS = 8

# TODO: Discover stale direnv environments and their Nix GC roots under temporary workspaces
# (including /tmp/agents and other /tmp paths), even when no Bazel output base points to them.
# Classify and safely release roots only for inactive, abandoned environments; preserve live
# sessions and workspace changes. Report shared roots and estimate actual reclaimable space
# without double-counting shared closures or hard links. Run Nix GC only as an explicit step.
# TODO: Consider a manually invoked cleanup that scans dated agent scratch directories under
# /tmp (including /tmp/<subdir>/agents/YYYY_MM_DD) and prunes old, abandoned tasks, or setting
# TMPDIR to a dated directory in the agent wrappers. Age alone does not establish that a task is
# inactive or its scratch work disposable; preserve live sessions and unique work.


@dataclass(frozen=True, slots=True)
class WorkspaceScan:
    worktrees: list[Classification]
    branches: list[BranchClassification]
    bases: list[Inspection]
    foreign_clones: list[ForeignCloneClassification] = field(default_factory=list)


def pr_branch_candidates(repo: Path) -> set[str]:
    """Branch names worth a GitHub PR lookup: every local branch plus any checked out."""
    pg = git_repo.open_repo(git_repo.main_worktree(repo))
    names = set(branch_gc.local_branches(pg))
    names.update(wt.branch for wt in git_repo.list_worktrees(repo) if wt.branch)
    return names


def _resolve(path: Path) -> Path | None:
    try:
        return path.resolve()
    except OSError:
        return None


def _resolved(paths: set[Path]) -> set[Path]:
    return {resolved for path in paths if (resolved := _resolve(path)) is not None}


def _annotate_base(base: Inspection, prunable_workspaces: set[Path]) -> Inspection:
    """Flag a retained base whose workspace is a prunable worktree — it orphans once removed."""
    if not isinstance(base, RetainedBase) or base.workspace is None:
        return base
    try:
        workspace = base.workspace.resolve()
    except OSError:
        return base
    if workspace not in prunable_workspaces:
        return base
    return dataclasses.replace(base, workspace_is_prunable_worktree=True)


def parallel_classify[T, R](
    items: Sequence[T],
    make_classify_one: Callable[[], Callable[[T], R]],
    *,
    phase: str,
    noun: str,
    progress: ProgressSink,
    category_of: Callable[[R], ProgressCategory],
    describe: Callable[[T], str],
    workers: int,
) -> list[R]:
    """Classify `items` on up to `workers` threads, returning results in `items` order.

    `make_classify_one` is called once per *worker thread*, not once per item: a classifier
    that needs a shared per-thread resource — a single `pygit2.Repository`, say, since
    handles aren't shareable across threads — opens it once and reuses it across everything
    that thread classifies; one with nothing to share just returns the same function every
    time.

    Concurrency is real only for work that releases the GIL — `git` subprocesses do; libgit2
    calls generally do not — so classifiers should shell out for anything heavy. Each item is
    its own task, so `progress` (thread-safe) advances per item and an interrupt abandons all
    queued items, waiting only for the (at most `workers`) items already running.
    """
    items = list(items)
    total = len(items)
    if total:
        progress.start_phase(phase, total)
    classifier_by_thread: dict[int, Callable[[T], R]] = {}  # each thread writes only its own key

    def classify_item(index: int, item: T) -> R:
        thread = threading.get_ident()
        if thread not in classifier_by_thread:
            classifier_by_thread[thread] = make_classify_one()
        logger.info("Scanning %s %d/%d %s", noun, index, total, describe(item))
        result = classifier_by_thread[thread](item)
        logger.info("Finished %s %d/%d %s", noun, index, total, describe(item))
        progress.record(phase, category_of(result))
        return result

    pool = ThreadPoolExecutor(max_workers=max(1, min(workers, total)))
    try:
        futures = [pool.submit(classify_item, index, item) for index, item in enumerate(items, start=1)]
        results = [future.result() for future in futures]
    except BaseException:
        pool.shutdown(wait=False, cancel_futures=True)
        git_repo.interrupt_running_git()
        raise
    pool.shutdown()
    return results


def _classify_branches(
    main_path: Path,
    names: list[str],
    *,
    main: str,
    default_branch: str,
    pr_states: dict[str, PrInfo],
    holder_for: Callable[[str], Holder],
    workers: int,
    progress: ProgressSink,
) -> list[BranchClassification]:
    def make_classify_one() -> Callable[[str], BranchClassification]:
        pg = git_repo.open_repo(main_path)

        def classify_one(name: str) -> BranchClassification:
            return branch_gc.classify_branch(
                name, pg=pg, main=main, default_branch=default_branch, pr=pr_states.get(name), holder=holder_for(name)
            )

        return classify_one

    return parallel_classify(
        names,
        make_classify_one,
        phase="branches",
        noun="branch",
        progress=progress,
        category_of=verdict_of,
        describe=str,
        workers=workers,
    )


def base_workspace_branches(repo: Path, bases: list[Inspection]) -> set[str]:
    """Branch names worth a PR lookup for a bases-only scan: those of base workspaces.

    Only a worktree that is some retained base's workspace can change a base's annotation,
    so the bases view queries PR state for those branches instead of every local branch.
    """
    workspaces = _retained_workspaces(bases)
    return {wt.branch for wt in _worktrees_at(repo, workspaces) if wt.branch}


def _retained_workspaces(bases: list[Inspection]) -> set[Path]:
    return _resolved(
        {base.workspace for base in bases if isinstance(base, RetainedBase) and base.workspace is not None}
    )


def _known_worktree_paths(repo: Path) -> set[Path]:
    return _resolved({wt.path for wt in git_repo.list_worktrees(repo)})


def foreign_clone_roots(repo: Path, output_user_root: Path, *, session_bases: Sequence[Path]) -> list[Path]:
    """Roots of foreign clones of `repo`'s project found among Bazel output-base workspaces.

    Filesystem-only (no network): re-scans output bases purely to learn candidate workspace
    paths, independent of the main scan's own later bases pass — cheap without `--sizes`, so
    duplicating it here is simpler than threading a shared scan through both call sites (the
    bases-only CLI path already does the analogous two-pass thing for its PR-annotation step).
    """
    # TODO: Add an age-based `/tmp` review pass for same-project Git clone roots that are not
    # discoverable through a Bazel output base. Dirty/unique-work and live-process checks must
    # continue to govern removal.
    bases = output_base_gc.scan_output_user_root(output_user_root, session_bases=session_bases)
    return foreign_clone_gc.discover_foreign_clones(
        _retained_workspaces(bases), known_paths=_known_worktree_paths(repo), repo=repo
    )


def foreign_clone_branch_candidates(roots: Sequence[Path]) -> set[str]:
    """Branch names worth a PR lookup across every worktree these foreign clones hold."""
    names: set[str] = set()
    for root in roots:
        try:
            names.update(wt.branch for wt in git_repo.list_worktrees(root) if wt.branch)
        except (OSError, subprocess.SubprocessError) as error:
            logger.warning("Cannot read PR branch candidates from %s: %s", root, error)
            continue
    return names


def _worktrees_at(repo: Path, workspaces: set[Path]) -> list[git_repo.Worktree]:
    """The linked worktrees sitting at one of `workspaces` (already resolved)."""
    if not workspaces:
        return []
    main_path = git_repo.main_worktree(repo)
    return [wt for wt in git_repo.list_worktrees(repo) if wt.path != main_path and _resolve(wt.path) in workspaces]


def annotate_bases(
    repo: Path,
    bases: list[Inspection],
    *,
    main: str,
    pr_states: dict[str, PrInfo],
    active_path: Path | None = None,
    proc_root: Path = Path("/proc"),
    workers: int = DEFAULT_CLASSIFY_WORKERS,
    progress: ProgressSink = NULL_PROGRESS,
) -> list[Inspection]:
    """Flag each retained base whose workspace is a prunable worktree.

    Same annotation `scan_workspace` applies, but it classifies only the worktrees that are
    some base's workspace — no other worktree, and no branch, can change the outcome.
    """
    candidates = _worktrees_at(repo, _retained_workspaces(bases))
    if not candidates:
        return bases

    main_path = git_repo.main_worktree(repo)
    live = worktree_gc.processes_by_worktree((wt.path for wt in candidates), proc_root=proc_root)

    def classify_one(wt: git_repo.Worktree) -> Classification:
        return worktree_gc.classify_worktree(
            wt,
            main=main,
            pr_states=pr_states,
            main_path=main_path,
            active_path=active_path,
            live_pids=live.get(wt.path, []),
        )

    classifications = parallel_classify(
        candidates,
        lambda: classify_one,
        phase="workspaces",
        noun="base workspace",
        progress=progress,
        category_of=verdict_of,
        describe=lambda wt: str(wt.path),
        workers=workers,
    )
    prunable = _resolved(
        {wt.path for wt, c in zip(candidates, classifications, strict=True) if isinstance(c, PrunableWorktree)}
    )
    return [_annotate_base(base, prunable) for base in bases]


def scan_branches(
    repo: Path,
    *,
    worktrees: list[Classification],
    main: str,
    default_branch: str,
    pr_states: dict[str, PrInfo],
    workers: int,
    progress: ProgressSink,
) -> list[BranchClassification]:
    """Classify local branches against `worktrees` (linked worktrees' classifications).

    Branch holders are read fresh from git, so a caller that removed worktrees since
    classifying them can pass the original list: a branch whose holder is gone reads as unheld,
    and the surviving worktrees' classifications are unchanged.
    """
    main_path = git_repo.main_worktree(repo)
    holders = branch_gc.branch_holders(repo)
    holder_by_path = {item.worktree.path: item for item in worktrees}

    def holder_for(name: str) -> Holder:
        holder_path = holders.get(name)
        if holder_path is None:
            return None
        if holder_path == main_path:
            return MainCheckout()
        return holder_by_path.get(holder_path)

    names = branch_gc.local_branches(git_repo.open_repo(main_path))
    logger.info("Scanning %d local branches", len(names))
    branches = _classify_branches(
        main_path,
        names,
        main=main,
        default_branch=default_branch,
        pr_states=pr_states,
        holder_for=holder_for,
        workers=workers,
        progress=progress,
    )
    logger.info("Branch scan complete: %d local branches", len(branches))
    return branches


def scan_workspace(
    repo: Path,
    *,
    main: str,
    default_branch: str,
    pr_states: dict[str, PrInfo],
    session_bases: Sequence[Path],
    active_path: Path | None = None,
    output_user_root: Path | None = None,
    foreign_clone_roots: Sequence[Path] = (),
    proc_root: Path = Path("/proc"),
    mountinfo_path: Path = Path("/proc/self/mountinfo"),
    workers: int = DEFAULT_CLASSIFY_WORKERS,
    progress: ProgressSink = NULL_PROGRESS,
) -> WorkspaceScan:
    """`session_bases` (see `output_base_gc.session_env_output_bases`) are scanned with the
    root's bases; both are skipped when `output_user_root` is None."""
    main_path = git_repo.main_worktree(repo)

    linked = [wt for wt in git_repo.list_worktrees(repo) if wt.path != main_path]
    logger.info("Scanning %d linked worktrees", len(linked))
    live = worktree_gc.processes_by_worktree((wt.path for wt in linked), proc_root=proc_root)

    def classify_worktree_one(wt: git_repo.Worktree) -> Classification:
        return worktree_gc.classify_worktree(
            wt,
            main=main,
            pr_states=pr_states,
            main_path=main_path,
            active_path=active_path,
            live_pids=live.get(wt.path, []),
        )

    worktrees = parallel_classify(
        linked,
        lambda: classify_worktree_one,
        phase="worktrees",
        noun="worktree",
        progress=progress,
        category_of=verdict_of,
        describe=lambda wt: str(wt.path),
        workers=workers,
    )
    logger.info("Worktree scan complete: %d linked worktrees", len(linked))

    branches = scan_branches(
        repo,
        worktrees=worktrees,
        main=main,
        default_branch=default_branch,
        pr_states=pr_states,
        workers=workers,
        progress=progress,
    )

    bases: list[Inspection] = []
    if output_user_root is not None:
        prunable_workspaces = _resolved(
            {item.worktree.path for item in worktrees if isinstance(item, PrunableWorktree)}
        )
        logger.info("Scanning Bazel output bases in %s", output_user_root)

        bases = [
            _annotate_base(base, prunable_workspaces)
            for base in output_base_gc.scan_output_user_root(
                output_user_root,
                session_bases=session_bases,
                proc_root=proc_root,
                mountinfo_path=mountinfo_path,
                progress=progress,
            )
        ]
        logger.info("Bazel output-base scan complete: %d bases", len(bases))

    logger.info("Scanning %d foreign clones", len(foreign_clone_roots))

    def classify_foreign_clone_one(root: Path) -> ForeignCloneClassification:
        return foreign_clone_gc.classify_foreign_clone(
            root, pr_states=pr_states, active_path=active_path, proc_root=proc_root
        )

    foreign_clones = parallel_classify(
        foreign_clone_roots,
        lambda: classify_foreign_clone_one,
        phase="foreign_clones",
        noun="foreign clone",
        progress=progress,
        category_of=verdict_of,
        describe=str,
        workers=workers,
    )
    logger.info("Foreign-clone scan complete: %d clones", len(foreign_clones))

    return WorkspaceScan(worktrees=worktrees, branches=branches, bases=bases, foreign_clones=foreign_clones)
