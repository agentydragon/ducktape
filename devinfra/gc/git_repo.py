"""Git repository queries shared across the workspace-gc scanners.

Repo-level plumbing — running git, enumerating worktrees, resolving the default branch — and
the content-in-main ancestry test, used by both the worktree and branch classifiers. It does
not belong to either domain, so it lives here rather than in `worktree_gc` or `branch_gc`.

Worktree enumeration uses `git worktree list --porcelain` (pygit2's `list_worktrees()` gives
only linked-worktree names, not the main one or branches). Content queries use pygit2.
"""

from __future__ import annotations

import logging
import os
import re
import subprocess
import threading
from collections import defaultdict
from collections.abc import Iterator
from contextlib import contextmanager
from dataclasses import dataclass
from pathlib import Path

import pygit2

logger = logging.getLogger(__name__)


class GitError(RuntimeError):
    """A git invocation failed in a way that blocks classification."""


# libgit2 reports missing objects as KeyError and invalid refs as ValueError, in
# addition to GitError. Classifiers turn these data/IO failures into REVIEW.
INSPECTION_ERRORS = (GitError, pygit2.GitError, KeyError, ValueError, OSError, subprocess.SubprocessError)


def open_repo(path: Path) -> pygit2.Repository:
    """Open `path` as a repository, normalizing pygit2's own `GitError` (a plain `Exception`,
    so it slips past every `except GitError` here that means this module's `GitError`) into
    the one exception type callers actually catch."""
    try:
        return pygit2.Repository(os.fspath(path))
    except pygit2.GitError as error:
        raise GitError(f"cannot open {path} as a git repository: {error}") from error


_running_git: set[subprocess.Popen[str]] = set()
_running_git_lock = threading.Lock()


def interrupt_running_git() -> None:
    """Kill every in-flight `git` child.

    Worker threads blocked on a `git` child (often in uninterruptible disk reads) otherwise
    delay process exit until the child finishes on its own — many seconds on a cold disk.
    """
    with _running_git_lock:
        for process in _running_git:
            process.kill()


@contextmanager
def _git_process(
    command: list[str], *, stdin: int | None = None, stderr: int = subprocess.PIPE
) -> Iterator[subprocess.Popen[str]]:
    with subprocess.Popen(command, stdin=stdin, stdout=subprocess.PIPE, stderr=stderr, text=True) as process:
        with _running_git_lock:
            _running_git.add(process)
        try:
            yield process
        finally:
            with _running_git_lock:
                _running_git.discard(process)


def git(repo: Path, *args: str, check: bool = True, stdin: int | None = None) -> subprocess.CompletedProcess[str]:
    command = ["git", "-C", os.fspath(repo), *args]
    with _git_process(command, stdin=stdin) as process:
        stdout, stderr = process.communicate()
    if check and process.returncode != 0:
        raise subprocess.CalledProcessError(process.returncode, command, stdout, stderr)
    return subprocess.CompletedProcess(command, process.returncode, stdout, stderr)


def git_out(repo: Path, *args: str) -> str:
    return git(repo, *args).stdout.strip()


def _normalize_remote_url(url: str) -> str:
    """A best-effort key for comparing two remote URLs that may name the same repo.

    Not a full git-URL-equivalence engine (no host aliasing, no fork-network resolution) —
    just enough to match the common spellings of one remote: a trailing `.git`, a trailing
    slash, and an SSH vs HTTPS form of the same host and path.
    """
    url = url.strip().removesuffix("/").removesuffix(".git").removeprefix("git+")
    if url.startswith("git@"):
        host, _, path = url.removeprefix("git@").partition(":")
        url = f"{host}/{path}"
    else:
        url = re.sub(r"^\w+://", "", url)  # strip a URL scheme (https://, ssh://, git://)
        url = re.sub(r"^[^@/]+@", "", url)  # strip a leading user@ (ssh://user@host/...)
    return url.lower()


def remote_urls(pg: pygit2.Repository) -> set[str]:
    """Every remote configured on `pg`, normalized for cross-repo comparison — not just
    `origin`, since a clone may track the same project under a different remote name. Takes an
    already-open repository rather than a path: the caller opens once and reuses the handle,
    rather than this function opening its own independent copy of a path someone else may have
    already opened (or is about to)."""
    return {_normalize_remote_url(remote.url) for remote in pg.remotes if remote.url}


def shares_a_remote(a: pygit2.Repository, b: pygit2.Repository) -> bool:
    """True when `a` and `b` have any remote URL in common — the same project, on any host,
    under any remote name, regardless of how many remotes either side configures. Says nothing
    about which (if either) is a GitHub repo; that is a separate, narrower question."""
    return bool(remote_urls(a) & remote_urls(b))


@dataclass(frozen=True, slots=True)
class Worktree:
    path: Path
    branch: str | None  # None for a detached HEAD


def list_worktrees(repo: Path) -> list[Worktree]:
    """Every worktree of `repo` (main included), parsed from `git worktree list --porcelain`."""
    worktrees: list[Worktree] = []
    path: Path | None = None
    branch: str | None = None
    for line in [*git_out(repo, "worktree", "list", "--porcelain").splitlines(), ""]:
        if line.startswith("worktree "):
            path = Path(line.removeprefix("worktree "))
        elif line.startswith("branch "):
            branch = line.removeprefix("branch ").removeprefix("refs/heads/")
        elif line == "" and path is not None:
            worktrees.append(Worktree(path=path, branch=branch))
            path, branch = None, None
    return worktrees


def main_ref(pg: pygit2.Repository) -> str:
    """The upstream default branch ref (e.g. `origin/devel`).

    A scratch clone nobody ever ran `git remote set-head` on leaves `refs/remotes/origin/HEAD`
    unset — a real condition, not just a theoretical one — so a missing or non-symbolic
    reference is `GitError`, not an assertion failure.
    """
    ref = pg.references.get("refs/remotes/origin/HEAD")
    if ref is None or ref.type != pygit2.enums.ReferenceType.SYMBOLIC or not isinstance(ref.target, str):
        raise GitError("cannot determine the default branch (origin/HEAD is unset)")
    return ref.target.removeprefix("refs/remotes/")


def pr_head_contains_tip(pg: pygit2.Repository, tip: pygit2.Oid, head_sha: str | None) -> bool | None:
    """Whether the observed tip is at or behind a PR head known to be merged.

    Return `None` when the SHA is absent, malformed, or unavailable locally, so callers can
    fall back to independent Git proof or review. Errors reading Git objects propagate to the
    normal inspection-failure boundary.
    """
    if head_sha is None:
        return None
    try:
        head_oid = pygit2.Oid(hex=head_sha)
    except ValueError:
        return None
    if head_oid not in pg:
        return None
    return tip == head_oid or pg.descendant_of(head_oid, tip)


def branch_name_from_ref(ref: str) -> str:
    """The branch suffix from a tracking ref such as `origin/release/1`."""
    _, _, branch = ref.partition("/")
    return branch or ref


def default_branch_name(pg: pygit2.Repository) -> str:
    """The default branch's short name (e.g. `devel`), from `origin/HEAD`."""
    return branch_name_from_ref(main_ref(pg))


def main_worktree(repo: Path) -> Path:
    """The main (non-linked) worktree — its `.git` is the common dir's parent."""
    return Path(git_out(repo, "rev-parse", "--path-format=absolute", "--git-common-dir")).parent


def _patch_ids(repo: Path, rev_range: str) -> dict[str, str] | None:
    command = [
        "git",
        "-C",
        os.fspath(repo),
        "log",
        "--format=%H",
        "--no-merges",
        "--no-show-signature",
        "--no-notes",
        "--no-color",
        "--no-renames",
        "--no-ext-diff",
        "--no-textconv",
        "--no-relative",
        "--full-index",
        "--submodule=short",
        "--ignore-submodules=none",
        "--unified=3",
        rev_range,
        "--",
    ]
    with _git_process(command, stderr=subprocess.DEVNULL) as diff:
        assert diff.stdout is not None
        with diff.stdout:
            result = git(repo, "patch-id", "--verbatim", check=False, stdin=diff.stdout.fileno())
        if diff.wait() != 0 or result.returncode != 0:
            return None
    ids: dict[str, str] = {}
    for line in result.stdout.splitlines():
        patch_id, separator, commit = line.partition(" ")
        if separator:
            ids[commit] = patch_id
    return ids


def patches_landed_in_main(repo: Path, head: str, main: str) -> bool:
    """Check whether every branch-only commit in a linear history landed upstream.

    Verbatim patch IDs preserve whitespace while allowing line numbers to shift.
    This checks the default branch's history, so a patch can still match after a later revert.
    """
    head = git_out(repo, "rev-parse", "--verify", "--end-of-options", f"{head}^{{commit}}")
    main = git_out(repo, "rev-parse", "--verify", "--end-of-options", f"{main}^{{commit}}")
    branch_range = f"{main}..{head}"
    history = git_out(repo, "rev-list", "--parents", branch_range)
    entries = [line.split() for line in history.splitlines()]
    # Patch IDs omit merge commits, which can contain unique resolutions.
    if not entries or any(len(entry) > 2 for entry in entries):
        return False

    branch_ids = _patch_ids(repo, branch_range)
    if branch_ids is None or len(branch_ids) != len(entries):
        return False
    upstream_ids = _patch_ids(repo, f"{head}..{main}")
    if upstream_ids is None:
        return False
    upstream: dict[str, list[str]] = defaultdict(list)
    for commit, patch_id in upstream_ids.items():
        upstream[patch_id].append(commit)

    # Git's patch-ID parser can omit a path header between consecutive binary diffs.
    def paths(commit: str) -> str:
        return git(
            repo,
            "-c",
            "core.quotePath=true",
            "diff-tree",
            "--root",
            "--no-commit-id",
            "--name-only",
            "--no-renames",
            "--ignore-submodules=none",
            "-r",
            commit,
        ).stdout

    for commit, *_ in entries:
        matches = upstream.get(branch_ids.get(commit, ""))
        if not matches:
            return False
        changed_paths = paths(commit)
        if not any(paths(match) == changed_paths for match in matches):
            return False
    return True


def content_in_main(pg: pygit2.Repository, head: pygit2.Oid, main: str) -> bool:
    """True when commit `head` adds nothing not already in `main`.

    Covers a direct merge (`head` is an ancestor of main), an empty branch (`head` is the
    merge base), and a squash/rebase-merge (merging `head` into main yields main's exact
    tree, so `head` contributed no net change).
    """
    main_commit = pg.revparse_single(main).peel(pygit2.Commit)
    main_oid = main_commit.id
    if pg.descendant_of(main_oid, head):  # main descends from HEAD, i.e. HEAD is in main
        return True
    base = pg.merge_base(main_oid, head)
    if base is None:
        return False
    if base == head:
        return True
    try:
        index = pg.merge_commits(main_oid, head)
    except KeyError:
        # A partial clone (`blob:none`) may not have fetched every blob this three-way tree
        # merge touches, and libgit2 has no lazy-fetch fallback for that — unlike the `git`
        # CLI (which `patches_landed_in_main` shells out to), it never fetches missing objects
        # from the promisor remote on demand. Treat as "can't prove it's already in main"
        # rather than crash. Patch IDs may still establish that the commits landed.
        logger.warning("content_in_main: missing objects to merge %s into %s; treating as unmerged", head, main)
        return False
    if index.conflicts is not None:  # real divergence
        return False
    return index.write_tree(pg) == main_commit.tree.id
