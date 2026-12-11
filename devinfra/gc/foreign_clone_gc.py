"""Classify and safely remove foreign clones of the repo being scanned.

A Bazel output base records its workspace's absolute path, and that workspace does not have
to be a worktree the invoking repo knows about: an old scratch `git clone` of the same
project, or a worktree of one, produces its own output base but is invisible to
`git worktree list` run against the repo workspace-gc was invoked on. `output_base_gc`'s only
signal for such a base is "does the workspace path still exist" — it can't tell a live scratch
clone from an abandoned one, so it never leaves KEEP no matter how stale.

A candidate only counts once it shares an actual remote with the repo being scanned
(`git_repo.shares_a_remote` — any remote URL in common, on any host, under any remote name —
never GitHub-specific and never assuming either side calls it `origin`). That is what rules
out a directory that merely happens to share this machine's Bazel cache with an unrelated
project. Once that holds, classification reuses `worktree_gc` unchanged against the
candidate's own repository: every worktree it holds (its own primary checkout, plus anything
`git worktree list` finds registered against it) must classify `PrunableWorktree`. Removing a
clone also destroys its independent Git store, so local refs need their own proof of safety.
"""

from __future__ import annotations

import logging
import os
import shutil
import subprocess
from dataclasses import dataclass, field
from pathlib import Path

import pygit2

from devinfra.gc import git_repo, worktree_gc
from devinfra.gc.git_repo import GitError, Worktree
from devinfra.gc.pull_request import PrStates
from devinfra.gc.removal import Failed, RemovalResult, Removed, Skipped
from devinfra.gc.verdict import Prunable, Retained, Review
from devinfra.gc.worktree_gc import PrunableWorktree, PrunableWorktreeReason, RetainedWorktree

logger = logging.getLogger(__name__)

# `classify_worktree` skips its "main checkout" protection for any worktree at this path. A
# foreign clone's own primary checkout is not the repo workspace-gc was invoked on, so unlike
# that repo's real main worktree it gets no free pass — it classifies on the same terms as
# everything else the clone holds.
_NEVER_A_CHECKOUT = Path("\0workspace-gc: no worktree is ever this path\0")


@dataclass(frozen=True, slots=True)
class ForeignClone:
    root: Path  # where its `.git` (or, for a linked worktree, the shared `.git` it points to) lives
    members: list[Worktree] = field(default_factory=list)  # every worktree it holds, root's own included


@dataclass(frozen=True, slots=True)
class PrunableForeignClone(Prunable):
    clone: ForeignClone
    reason: str
    refs: dict[Path, dict[str, str]]


@dataclass(frozen=True, slots=True)
class RetainedForeignClone(Retained):
    clone: ForeignClone
    reason: str


@dataclass(frozen=True, slots=True)
class ReviewForeignClone(Review):
    clone: ForeignClone
    reason: str


type ForeignCloneClassification = PrunableForeignClone | RetainedForeignClone | ReviewForeignClone


def _find_repo_root(path: Path) -> tuple[Path, pygit2.Repository] | None:
    """Walk up from `path` to the nearest ancestor (inclusive) that is a git repository root,
    returning it already open — the caller needs an open repository next anyway (to compare
    remotes), so this hands that handle over instead of making the caller reopen the same path.

    Covers a Bazel workspace that is a *subdirectory* of a clone — a vendored third_party
    checkout built as its own Bazel workspace but not its own git repo — by resolving it to
    the clone that owns it, rather than treating it as its own (nonexistent) foreign clone.

    A `.git` entry alone isn't proof: an interrupted `git init` (or a stray one, e.g. directly
    at `/tmp`) leaves a `.git` directory that doesn't actually open as a repository, so this
    verifies with pygit2 before accepting a candidate rather than crashing every later step
    that assumes a valid repo.
    """
    for candidate in (path, *path.parents):
        git_entry = candidate / ".git"
        if not (git_entry.is_file() or git_entry.is_dir()):
            continue
        try:
            pg = pygit2.Repository(os.fspath(candidate))
        except git_repo.INSPECTION_ERRORS as error:
            logger.warning("Cannot inspect candidate repository %s: %s", candidate, error)
            continue
        return candidate, pg
    return None


def discover_foreign_clones(candidate_workspaces: set[Path], *, known_paths: set[Path], repo: Path) -> list[Path]:
    """Roots of every foreign clone of `repo`'s project found among `candidate_workspaces`.

    Both path sets must already be resolved (`Path.resolve()`). A workspace under
    `known_paths` (a worktree of `repo` itself) is never a foreign clone — that exclusion is
    what "foreign" means here.
    """
    repo_remotes = git_repo.remote_urls(git_repo.open_repo(repo))
    roots: set[Path] = set()
    for workspace in sorted(candidate_workspaces):
        if workspace in known_paths:
            continue
        found = _find_repo_root(workspace)
        if found is None:
            continue
        candidate_path, pg = found
        if candidate_path in known_paths:
            continue
        try:
            if not git_repo.remote_urls(pg) & repo_remotes:
                continue
            roots.add(git_repo.main_worktree(candidate_path))
        except git_repo.INSPECTION_ERRORS as error:
            logger.warning("Cannot inspect candidate clone %s: %s", candidate_path, error)
    return sorted(roots)


def _local_refs(path: Path, *patterns: str) -> dict[str, str]:
    result = git_repo.git(path, "for-each-ref", "--format=%(refname) %(objectname)", *patterns)
    # Git can warn and omit a broken ref while still exiting successfully.
    if result.stderr:
        raise GitError(f"cannot enumerate local refs in {path}: {result.stderr.strip()}")
    refs: dict[str, str] = {}
    for line in result.stdout.splitlines():
        name, _, oid = line.partition(" ")
        if not name.startswith("refs/") or not oid:
            raise GitError(f"malformed ref listing in {path}: {line!r}")
        if not name.startswith("refs/remotes/"):
            refs[name] = oid
    return refs


def _clone_refs(root: Path, linked: list[Path]) -> dict[Path, dict[str, str]]:
    refs = {root: _local_refs(root)}
    for path in linked:
        # A linked checkout can also have refs outside the shared ref store.
        refs[path] = _local_refs(path, "refs/bisect", "refs/rewritten", "refs/worktree")
    return refs


def classify_foreign_clone(
    root: Path, *, source: Path, pr_states: PrStates, active_path: Path | None = None, proc_root: Path = Path("/proc")
) -> ForeignCloneClassification:
    """Classify one clone, protecting the entire clone if any inspection fails."""
    try:
        return _classify_foreign_clone(
            root, source=source, pr_states=pr_states, active_path=active_path, proc_root=proc_root
        )
    except git_repo.INSPECTION_ERRORS as error:
        detail = f"{type(error).__name__}: {error}"
        logger.warning("Cannot inspect foreign clone %s: %s", root, detail)
        return ReviewForeignClone(ForeignClone(root), f"cannot inspect: {detail}")


def _classify_foreign_clone(
    root: Path, *, source: Path, pr_states: PrStates, active_path: Path | None, proc_root: Path
) -> ForeignCloneClassification:
    """Require both prunable checkouts and proof that deleting local refs is safe."""
    empty = ForeignClone(root)
    try:
        members = git_repo.list_worktrees(root)
    except (OSError, subprocess.CalledProcessError) as error:
        return ReviewForeignClone(empty, f"cannot list its worktrees: {error}")
    if not members:
        return ReviewForeignClone(empty, "git worktree list returned nothing")
    try:
        main = git_repo.main_ref(git_repo.open_repo(root))
    except GitError as error:
        return ReviewForeignClone(ForeignClone(root, members), str(error))

    clone = ForeignClone(root, members)
    initial_refs = _local_refs(root)
    live = worktree_gc.processes_by_worktree((member.path for member in members), proc_root=proc_root)
    classifications = [
        worktree_gc.classify_worktree(
            member,
            main=main,
            pr_states=pr_states,
            main_path=_NEVER_A_CHECKOUT,
            active_path=active_path,
            live_pids=live.get(member.path, []),
        )
        for member in members
    ]
    blocking = next((item for item in classifications if not isinstance(item, PrunableWorktree)), None)
    if blocking is not None:
        reason = f"{blocking.worktree.path}: {worktree_gc.describe_reason(blocking)}"
        if isinstance(blocking, RetainedWorktree):
            return RetainedForeignClone(clone, reason)
        return ReviewForeignClone(clone, reason)

    existing = [
        item.worktree
        for item in classifications
        if isinstance(item, PrunableWorktree) and item.reason is not PrunableWorktreeReason.DIRECTORY_MISSING
    ]
    checked_out = {f"refs/heads/{member.branch}" for member in existing if member.branch is not None}
    refs = _clone_refs(root, [member.path for member in existing if member.path != root])
    if refs[root] != initial_refs:
        return ReviewForeignClone(clone, "local refs changed during classification")
    if "refs/stash" in refs[root]:
        return RetainedForeignClone(clone, "clone contains stashed work")

    source_repo = git_repo.open_repo(source)
    for local_refs in refs.values():
        for name, value in local_refs.items():
            if name in checked_out:
                continue
            oid = pygit2.Oid(hex=value)
            shared = source_repo.references.get(name)
            if shared is not None and shared.resolve().target == oid and oid in source_repo:
                continue
            # Trust landing proof for unchecked-out branches only from the source checkout.
            # The clone may have fetched a default branch from a different remote.
            if name.startswith("refs/heads/") and oid in source_repo:
                source_main = f"refs/remotes/{git_repo.main_ref(source_repo)}"
                if git_repo.content_in_main(source_repo, oid, source_main) or git_repo.patches_landed_in_main(
                    source, value, source_main
                ):
                    continue
            return ReviewForeignClone(clone, f"clone contains an unshared ref at {name}")
    return PrunableForeignClone(clone, "clean checkouts and local refs proven safe", refs)


def prune_foreign_clone(candidate: PrunableForeignClone) -> RemovalResult[Path]:
    """Remove every non-root worktree properly (`git worktree remove`), then the root's own
    directory — safe once its worktrees are gone, since nothing else depends on it.

    Recheck the refs before deletion. `git worktree remove` refuses a linked member with
    tracked or untracked changes, surfacing as `Failed`.
    """
    clone = candidate.clone
    try:
        if _clone_refs(clone.root, [path for path in candidate.refs if path != clone.root]) != candidate.refs:
            return Skipped(clone.root, "local refs changed since classification")
    except git_repo.INSPECTION_ERRORS as error:
        return Skipped(clone.root, f"cannot recheck local refs: {error}")
    for member in clone.members:
        if member.path == clone.root:
            continue
        result = worktree_gc.remove_worktree(clone.root, member.path)
        if isinstance(result, Failed):
            return Failed(clone.root, f"removing {member.path}: {result.error}")
    try:
        shutil.rmtree(clone.root)
    except OSError as error:
        return Failed(clone.root, str(error))
    return Removed(clone.root)
