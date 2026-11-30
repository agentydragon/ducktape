"""`workspace-gc`: reclaim local development state — worktrees, branches, Bazel output bases,
and Bazel's repo contents cache.

The domains are coupled (a branch checked out in a live worktree can't be deleted; an output
base orphans when its workspace worktree is removed, and a base for a workspace under `/tmp`
can be reclaimed without removing its workspace; a repo-cache entry is unreferenced once the
bases linking to it are gone), so one joint scan (`workspace_scan.scan_workspace`, then
`repo_contents_cache_gc.scan_repo_contents_cache` over its bases) classifies them together
and the subcommands are views of that single result:

  * `all`          — the default; every domain, and one `--prune` removes all prunable
                     items in dependency order (worktrees → branches → bases → repo cache).
  * `worktrees`    — the worktree slice; `--prune` removes prunable worktrees.
  * `bazel-bases`  — the output-base slice; `--delete` removes prunable bases.
  * `repo-cache`   — the repo-contents-cache slice; `--delete` removes unreferenced entries.

The `all` command also surfaces foreign clones (`foreign_clone_gc`) — other clones of the same
project, found among Bazel output-base workspaces, that are invisible to `git worktree list`
run against this repo. `--prune` alone never removes one (`shutil.rmtree` on an independent git
object store is a bigger blast radius than anything else this tool does); it additionally
needs `--delete-foreign-clones`.

Nothing is removed without an explicit flag. The workspace must not be modified by other
processes while workspace-gc runs: checks and removals are not atomic. Worktrees and branches
are removed based on the scan; bases and repo-cache entries are rechecked under Bazel locks.
Skipped items are reported but exit 0; failed removals exit 1.
Files that git ignores do not count as uncommitted work, so removing a worktree or foreign
clone deletes them. `github_prs` owns GitHub access (PR state); the scan itself is
network-free.
"""

from __future__ import annotations

import asyncio
import enum
import logging
import signal
import sys
from collections.abc import Awaitable, Callable, Sequence
from dataclasses import dataclass
from pathlib import Path
from types import FrameType
from typing import Annotated

import typer
from tabulate import tabulate

from devinfra.gc import (
    branch_gc,
    foreign_clone_gc,
    git_repo,
    github_prs,
    output_base_gc,
    output_base_report,
    repo_contents_cache_gc,
    workspace_scan,
    worktree_gc,
)
from devinfra.gc.apply_removals import (
    RunContext,
    active_worktree,
    apply_base_deletions,
    apply_branch_deletions,
    apply_foreign_clone_deletions,
    apply_repo_cache_deletions,
    apply_worktree_removals,
    short,
)
from devinfra.gc.branch_gc import BranchClassification, PrunableBranch, RetainedBranch
from devinfra.gc.foreign_clone_gc import ForeignCloneClassification, PrunableForeignClone, RetainedForeignClone
from devinfra.gc.git_repo import GitError
from devinfra.gc.output_base_gc import PrunableBase, default_output_user_root
from devinfra.gc.progress_reporter import ProgressReporter
from devinfra.gc.pull_request import PrInfo
from devinfra.gc.repo_contents_cache_gc import EntryInspection, PrunableEntry
from devinfra.gc.scan_progress import ProgressSink
from devinfra.gc.verdict import verdict_of
from devinfra.gc.workspace_scan import WorkspaceScan
from devinfra.gc.worktree_gc import Classification, PrunableWorktree, RetainedWorktree, ReviewWorktree

logger = logging.getLogger(__name__)

_DEFAULT_OUTPUT_USER_ROOT = default_output_user_root()


def _activity(item: Classification) -> str:
    if item.last_activity is None:
        return "?"
    return item.last_activity.astimezone().isoformat(timespec="seconds")


def render_worktrees(items: list[Classification], *, include_kept: bool) -> str:
    visible = items if include_kept else [item for item in items if not isinstance(item, RetainedWorktree)]
    rows = [
        [
            verdict_of(item),
            _activity(item),
            short(item.worktree.path),
            item.worktree.branch or "(detached)",
            worktree_gc.describe_reason(item),
        ]
        for item in visible
    ]
    counts = {
        "prunable": sum(isinstance(item, PrunableWorktree) for item in items),
        "kept": sum(isinstance(item, RetainedWorktree) for item in items),
        "review": sum(isinstance(item, ReviewWorktree) for item in items),
    }
    headers = ["STATUS", "LAST ACTIVITY", "WORKTREE", "BRANCH", "DETAIL"]
    parts = [tabulate(rows, headers=headers, tablefmt="plain", disable_numparse=True)] if rows else []
    parts.append(
        f"Summary: {len(items)} worktrees; {counts['prunable']} prunable, "
        f"{counts['kept']} kept, {counts['review']} review"
    )
    return "\n".join(parts)


def render_branches(items: list[BranchClassification], *, include_kept: bool) -> str:
    visible = items if include_kept else [item for item in items if not isinstance(item, RetainedBranch)]
    rows = [[verdict_of(item), item.branch, branch_gc.describe_reason(item)] for item in visible]
    counts = {
        "prunable": sum(isinstance(item, PrunableBranch) for item in items),
        "kept": sum(isinstance(item, RetainedBranch) for item in items),
        "review": sum(not isinstance(item, PrunableBranch | RetainedBranch) for item in items),
    }
    headers = ["STATUS", "BRANCH", "DETAIL"]
    parts = [tabulate(rows, headers=headers, tablefmt="plain", disable_numparse=True)] if rows else []
    parts.append(
        f"Summary: {len(items)} branches; {counts['prunable']} prunable, "
        f"{counts['kept']} kept, {counts['review']} review"
    )
    return "\n".join(parts)


def render_foreign_clones(items: list[ForeignCloneClassification], *, include_kept: bool) -> str:
    visible = items if include_kept else [item for item in items if not isinstance(item, RetainedForeignClone)]
    rows = [[verdict_of(item), short(item.clone.root), len(item.clone.members), item.reason] for item in visible]
    counts = {
        "prunable": sum(isinstance(item, PrunableForeignClone) for item in items),
        "kept": sum(isinstance(item, RetainedForeignClone) for item in items),
        "review": sum(isinstance(item, foreign_clone_gc.ReviewForeignClone) for item in items),
    }
    headers = ["STATUS", "ROOT", "WORKTREES", "DETAIL"]
    parts = [tabulate(rows, headers=headers, tablefmt="plain")] if rows else []
    parts.append(
        f"Summary: {len(items)} foreign clones; {counts['prunable']} prunable, "
        f"{counts['kept']} kept, {counts['review']} review"
    )
    return "\n".join(parts)


type _PrSource = Callable[[Path, set[str]], Awaitable[dict[str, PrInfo]]]


async def _without_prs(repo: Path, branches: set[str]) -> dict[str, PrInfo]:
    return {}


def _pr_source(*, no_prs: bool) -> _PrSource:
    """The one place `--no-prs` is decided: where PR state comes from for this run."""
    return _without_prs if no_prs else github_prs.pr_states


def _scan(
    context: RunContext,
    *,
    output_user_root: Path | None,
    session_bases: Sequence[Path],
    progress: ProgressSink,
    foreign_clone_roots: Sequence[Path] = (),
) -> WorkspaceScan:
    pg = git_repo.open_repo(context.repo)
    return workspace_scan.scan_workspace(
        context.repo,
        main=git_repo.main_ref(pg),
        default_branch=git_repo.default_branch_name(pg),
        pr_states=context.prs,
        session_bases=session_bases,
        active_path=active_worktree(context.repo),
        output_user_root=output_user_root,
        foreign_clone_roots=foreign_clone_roots,
        workers=context.workers,
        progress=progress,
    )


class _Domain(enum.StrEnum):
    WORKTREES = enum.auto()
    BRANCHES = enum.auto()
    BASES = enum.auto()
    REPO_CACHE = enum.auto()
    FOREIGN_CLONES = enum.auto()


@dataclass(frozen=True, slots=True)
class _Command:
    """The domains one subcommand shows, and removes when it is told to."""

    domains: frozenset[_Domain]
    dry_run_hint: str


_WORKTREES_COMMAND = _Command(
    frozenset({_Domain.WORKTREES}), "Dry run only; pass --prune to remove the prunable worktrees."
)
_BASES_COMMAND = _Command(frozenset({_Domain.BASES}), "Dry run only; pass --delete to remove the prunable bases.")
_REPO_CACHE_COMMAND = _Command(
    frozenset({_Domain.REPO_CACHE}), "Dry run only; pass --delete to remove the unreferenced entries."
)
_ALL_COMMAND = _Command(
    frozenset(_Domain),
    "Dry run only; pass --prune to remove all prunable worktrees, branches, bases, and repo-cache entries.",
)


@dataclass(frozen=True, slots=True)
class _Options:
    output_user_root: Path
    show_all: bool
    sizes: bool
    verbose: bool
    workers: int
    apply: bool  # --prune / --delete
    delete_foreign_clones: bool


@dataclass(frozen=True, slots=True)
class _Findings:
    scan: WorkspaceScan
    entries: list[EntryInspection]
    context: RunContext | None  # None for the repo-cache view, which never touches git or PRs


async def _collect(
    command: _Command,
    options: _Options,
    *,
    repo: Path | None,
    pr_source: _PrSource,
    session_bases: Sequence[Path],
    progress: ProgressReporter,
) -> _Findings:
    """Scan what `command` shows. A view of worktrees, branches or foreign clones runs the joint
    scan. The bases views scan the filesystem alone: the only git input a base needs is whether
    its workspace is a prunable worktree, so their PR query covers just those workspaces' branches
    and no branch is classified."""
    domains = command.domains
    shows_bases = bool(domains & {_Domain.BASES, _Domain.REPO_CACHE})
    contents = repo_contents_cache_gc.repo_contents_cache(options.output_user_root)

    async def resolve_context(branches: set[str]) -> RunContext:
        assert repo is not None
        return RunContext(repo=repo, workers=options.workers, prs=await pr_source(repo, branches))

    context: RunContext | None = None
    if domains & {_Domain.WORKTREES, _Domain.BRANCHES, _Domain.FOREIGN_CLONES}:
        assert repo is not None
        foreign_roots = (
            workspace_scan.foreign_clone_roots(repo, options.output_user_root, session_bases=session_bases)
            if _Domain.FOREIGN_CLONES in domains
            else []
        )
        context = await resolve_context(
            workspace_scan.pr_branch_candidates(repo) | workspace_scan.foreign_clone_branch_candidates(foreign_roots)
        )
        with progress:
            scan = _scan(
                context,
                output_user_root=options.output_user_root if shows_bases else None,
                session_bases=session_bases if shows_bases else (),
                progress=progress,
                foreign_clone_roots=foreign_roots,
            )
            entries = (
                repo_contents_cache_gc.scan_repo_contents_cache(contents, scan.bases, progress=progress)
                if _Domain.REPO_CACHE in domains
                else []
            )
        return _Findings(scan, entries, context)

    with progress:
        bases = output_base_gc.scan_output_user_root(
            options.output_user_root, session_bases=session_bases, progress=progress
        )
        entries = (
            repo_contents_cache_gc.scan_repo_contents_cache(contents, bases, progress=progress)
            if _Domain.REPO_CACHE in domains
            else []
        )
    if repo is not None:
        context = await resolve_context(workspace_scan.base_workspace_branches(repo, bases))
        with progress:
            bases = workspace_scan.annotate_bases(
                repo,
                bases,
                main=git_repo.main_ref(git_repo.open_repo(repo)),
                pr_states=context.prs,
                active_path=active_worktree(repo),
                workers=options.workers,
                progress=progress,
            )
    return _Findings(WorkspaceScan(worktrees=[], branches=[], bases=bases), entries, context)


def _print_findings(command: _Command, options: _Options, findings: _Findings) -> None:
    scan, entries = findings.scan, findings.entries
    contents = repo_contents_cache_gc.repo_contents_cache(options.output_user_root)
    sections: list[tuple[_Domain, str, Callable[[], str]]] = [
        (_Domain.WORKTREES, "Worktrees", lambda: render_worktrees(scan.worktrees, include_kept=options.show_all)),
        (_Domain.BRANCHES, "Branches", lambda: render_branches(scan.branches, include_kept=options.show_all)),
        (
            _Domain.BASES,
            "Bazel output bases",
            lambda: output_base_report.render_report(
                scan.bases, include_kept=options.show_all, include_sizes=options.sizes
            ),
        ),
        (
            _Domain.REPO_CACHE,
            "Repo contents cache",
            lambda: repo_contents_cache_gc.render_report(
                entries,
                contents=contents,
                include_kept=options.show_all,
                include_sizes=options.sizes,
                include_prunable=options.verbose,
            ),
        ),
        (
            _Domain.FOREIGN_CLONES,
            "Foreign clones",
            lambda: render_foreign_clones(scan.foreign_clones, include_kept=options.show_all),
        ),
    ]
    shown = [(title, render) for domain, title, render in sections if domain in command.domains]
    for index, (title, render) in enumerate(shown):
        if len(shown) > 1:
            print(f"{'\n' if index else ''}# {title}")
        print(render())


def _any_prunable(command: _Command, findings: _Findings) -> bool:
    """Whether a dry run should point at the apply flag (foreign clones have a flag of their own)."""
    scan, domains = findings.scan, command.domains
    return (
        (_Domain.WORKTREES in domains and any(isinstance(i, PrunableWorktree) for i in scan.worktrees))
        or (_Domain.BRANCHES in domains and any(isinstance(i, PrunableBranch) for i in scan.branches))
        or (_Domain.BASES in domains and any(isinstance(i, PrunableBase) for i in scan.bases))
        or (_Domain.REPO_CACHE in domains and any(isinstance(i, PrunableEntry) for i in findings.entries))
    )


async def _apply(command: _Command, options: _Options, findings: _Findings, *, session_bases: Sequence[Path]) -> bool:
    """Remove what `command` shows, in dependency order; returns whether every step succeeded.

    Worktrees go first so branches they hold are freed and their bases orphan, and bases before the
    repo cache so entries only they referenced become unreferenced. Worktrees and branches reuse
    the scan; Git refuses to delete a branch still held by a worktree. Every step runs regardless
    of an earlier one's failures — each domain is independent.
    """
    domains, scan, context = command.domains, findings.scan, findings.context
    oks: list[bool] = []
    if _Domain.WORKTREES in domains:
        assert context is not None
        oks.append((await apply_worktree_removals(context, scan.worktrees)).ok)
    if _Domain.BRANCHES in domains:
        assert context is not None
        oks.append(apply_branch_deletions(context.repo, scan.branches).ok)
    bases_removed: frozenset[Path] = frozenset()
    if _Domain.BASES in domains:
        # Removing worktrees orphans bases the first scan kept, so only then are bases rescanned.
        bases = (
            output_base_gc.scan_output_user_root(options.output_user_root, session_bases=session_bases)
            if _Domain.WORKTREES in domains
            else scan.bases
        )
        outcome = await apply_base_deletions(
            [item for item in bases if isinstance(item, PrunableBase)],
            output_user_root=options.output_user_root,
            workers=options.workers,
        )
        oks.append(outcome.ok)
        bases_removed = outcome.removed
    if _Domain.REPO_CACHE in domains:
        # An entry is newly unreferenced exactly when every base linking to it was just deleted.
        cache_outcome = await apply_repo_cache_deletions(
            repo_contents_cache_gc.unreferenced_after_deleting(findings.entries, bases_removed),
            output_user_root=options.output_user_root,
            session_bases=session_bases,
            verbose=options.verbose,
            workers=options.workers,
        )
        oks.append(cache_outcome.ok)
    if _Domain.FOREIGN_CLONES in domains:
        assert context is not None
        if options.delete_foreign_clones:
            oks.append((await apply_foreign_clone_deletions(context, options.output_user_root, session_bases)).ok)
        elif any(isinstance(i, PrunableForeignClone) for i in scan.foreign_clones):
            print("Foreign clones were left alone; pass --delete-foreign-clones to remove them too.")
    return all(oks)


async def run(command: _Command, options: _Options, *, repo: Path | None, pr_source: _PrSource) -> None:
    """Scan, report and (with `options.apply`) remove the domains of one subcommand.

    `repo` is None only for the repo-cache view, which needs no git.
    """
    progress = ProgressReporter.for_scans()
    domains = command.domains
    session_bases = (
        output_base_gc.session_env_output_bases()
        if domains & {_Domain.BASES, _Domain.REPO_CACHE, _Domain.FOREIGN_CLONES}
        else []
    )
    try:
        findings = await _collect(
            command, options, repo=repo, pr_source=pr_source, session_bases=session_bases, progress=progress
        )
    except (GitError, OSError, RuntimeError) as error:
        print(error, file=sys.stderr)
        raise SystemExit(1) from error

    _print_findings(command, options, findings)
    multiple = len(domains) > 1
    foreign_prunable = _Domain.FOREIGN_CLONES in domains and any(
        isinstance(i, PrunableForeignClone) for i in findings.scan.foreign_clones
    )
    if not options.apply:
        if _any_prunable(command, findings):
            print(f"{'\n' if multiple else ''}{command.dry_run_hint}")
        if foreign_prunable:
            print("Foreign clones are prunable too; pass --prune --delete-foreign-clones to remove them.")
        return

    if multiple:
        print()
    if not await _apply(command, options, findings, session_bases=session_bases):
        raise SystemExit(1)


app = typer.Typer(help=__doc__, add_completion=False)

_RepoOption = Annotated[Path, typer.Option("--repo", help="a path inside the repo")]
_RootOption = Annotated[Path, typer.Option("--output-user-root", help="Bazel output user root")]
_AllOption = Annotated[bool, typer.Option("--all", help="show all items, including kept repo-cache entries")]
_NoPrsOption = Annotated[bool, typer.Option("--no-prs", help="skip the GitHub PR cross-check (git signals only)")]
_SizesOption = Annotated[bool, typer.Option("--sizes", help="calculate base sizes with du (potentially slow)")]
_VerboseOption = Annotated[bool, typer.Option("--verbose", "-v", help="show detailed scan and repo-cache output")]
_WorkersOption = Annotated[
    int,
    typer.Option(
        "--workers",
        min=1,
        help="worker threads for worktree/branch/foreign-clone classification and for removing worktrees, output bases, repo-cache entries and foreign clones (the right count depends on the machine and disk)",
    ),
]


def _configure_logging(*, verbose: bool) -> None:
    # The compact live progress indicator (ProgressReporter) is the default on-TTY signal for
    # a scan in progress; --verbose additionally streams the per-item `logger.info` trace this
    # module already emits, which would otherwise bury that indicator in scroll.
    logging.basicConfig(level=logging.INFO if verbose else logging.WARNING, format="%(message)s")


@app.command("all")
def _all_command(
    repo: _RepoOption = Path(),
    output_user_root: _RootOption = _DEFAULT_OUTPUT_USER_ROOT,
    show_all: _AllOption = False,
    no_prs: _NoPrsOption = False,
    sizes: _SizesOption = False,
    verbose: _VerboseOption = False,
    workers: _WorkersOption = workspace_scan.DEFAULT_CLASSIFY_WORKERS,
    prune: Annotated[
        bool,
        typer.Option("--prune", help="remove all prunable worktrees, branches, output bases, and repo-cache entries"),
    ] = False,
    delete_foreign_clones: Annotated[
        bool,
        typer.Option(
            "--delete-foreign-clones",
            help="with --prune, also rmtree prunable foreign clones (bigger blast radius: an independent git object store, not a linked worktree)",
        ),
    ] = False,
) -> None:
    """Classify worktrees, branches, and output bases together (the default command)."""
    _configure_logging(verbose=verbose)
    options = _Options(
        output_user_root=output_user_root,
        show_all=show_all,
        sizes=sizes,
        verbose=verbose,
        workers=workers,
        apply=prune,
        delete_foreign_clones=delete_foreign_clones,
    )
    asyncio.run(run(_ALL_COMMAND, options, repo=repo, pr_source=_pr_source(no_prs=no_prs)))


@app.command("worktrees")
def _worktrees_command(
    repo: _RepoOption = Path(),
    show_all: _AllOption = False,
    no_prs: _NoPrsOption = False,
    verbose: _VerboseOption = False,
    workers: _WorkersOption = workspace_scan.DEFAULT_CLASSIFY_WORKERS,
    prune: Annotated[bool, typer.Option("--prune", help="remove prunable worktrees")] = False,
) -> None:
    """The worktree slice of the joint scan."""
    _configure_logging(verbose=verbose)
    options = _Options(
        output_user_root=_DEFAULT_OUTPUT_USER_ROOT,
        show_all=show_all,
        sizes=False,
        verbose=False,
        workers=workers,
        apply=prune,
        delete_foreign_clones=False,
    )
    asyncio.run(run(_WORKTREES_COMMAND, options, repo=repo, pr_source=_pr_source(no_prs=no_prs)))


@app.command("bazel-bases")
def _bases_command(
    repo: _RepoOption = Path(),
    output_user_root: _RootOption = _DEFAULT_OUTPUT_USER_ROOT,
    show_all: _AllOption = False,
    no_prs: _NoPrsOption = False,
    sizes: _SizesOption = False,
    verbose: _VerboseOption = False,
    workers: _WorkersOption = workspace_scan.DEFAULT_CLASSIFY_WORKERS,
    delete: Annotated[bool, typer.Option("--delete", help="revalidate and remove prunable output bases")] = False,
) -> None:
    """The Bazel output-base slice of the joint scan."""
    _configure_logging(verbose=verbose)
    options = _Options(
        output_user_root=output_user_root,
        show_all=show_all,
        sizes=sizes,
        verbose=False,
        workers=workers,
        apply=delete,
        delete_foreign_clones=False,
    )
    asyncio.run(run(_BASES_COMMAND, options, repo=repo, pr_source=_pr_source(no_prs=no_prs)))


@app.command("repo-cache")
def _repo_cache_command(
    output_user_root: _RootOption = _DEFAULT_OUTPUT_USER_ROOT,
    show_all: _AllOption = False,
    sizes: Annotated[
        bool, typer.Option("--sizes", help="calculate entry sizes with du (slow: thousands of entries)")
    ] = False,
    verbose: _VerboseOption = False,
    workers: _WorkersOption = workspace_scan.DEFAULT_CLASSIFY_WORKERS,
    delete: Annotated[
        bool, typer.Option("--delete", help="revalidate under Bazel's cache lock and remove unreferenced entries")
    ] = False,
) -> None:
    """The repo-contents-cache slice of the joint scan: entries no output base links to."""
    _configure_logging(verbose=verbose)
    options = _Options(
        output_user_root=output_user_root,
        show_all=show_all,
        sizes=sizes,
        verbose=verbose,
        workers=workers,
        apply=delete,
        delete_foreign_clones=False,
    )
    asyncio.run(run(_REPO_CACHE_COMMAND, options, repo=None, pr_source=_without_prs))


_COMMANDS = {"all", "worktrees", "bazel-bases", "repo-cache"}


def _with_default_command(argv: list[str]) -> list[str]:
    """Route a bare invocation (or one that starts with an option) to the `all` command, so
    `workspace-gc` and `workspace-gc --no-prs` behave as `workspace-gc all ...`."""
    if not argv:
        return ["all"]
    if argv[0] in _COMMANDS or argv[0] in ("-h", "--help"):
        return argv
    return ["all", *argv]


def _raise_keyboard_interrupt(signum: int, frame: FrameType | None) -> None:
    raise KeyboardInterrupt


def main(argv: list[str] | None = None) -> None:
    """Run the CLI through its importable wheel entry point."""
    # asyncio.run installs its own SIGINT handler unless the current one is the default; that
    # handler only cancels the main task, which cannot take effect while a scan blocks the loop
    # thread, so Ctrl+C would need a second press. This one interrupts immediately.
    signal.signal(signal.SIGINT, _raise_keyboard_interrupt)
    try:
        app(args=_with_default_command(sys.argv[1:] if argv is None else argv))
    except git_repo.INSPECTION_ERRORS as error:
        print(f"workspace-gc: {type(error).__name__}: {error}", file=sys.stderr)
        raise SystemExit(1) from error


if __name__ == "__main__":
    main()
