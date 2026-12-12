"""Watcher for git refs to cache ahead/behind computations.

Watches config.main_repo/.git/ for changes and recomputes ahead/behind
for all active branches. All worktrees share the same underlying .git,
so a single watcher suffices.

# TODO: Currently watches all .git changes. Could be refined to only watch
# refs/heads/ and refs/remotes/ since that's what affects ahead/behind.
"""

from __future__ import annotations

import logging
from typing import TYPE_CHECKING

import pygit2
from reaktiv import Signal

from x.wt.server.git_directory_watcher import GitDirectoryWatcher
from x.wt.shared.protocol import BranchAheadBehind

if TYPE_CHECKING:
    from x.wt.server.git_manager import GitManager
    from x.wt.server.stores import DaemonStore
    from x.wt.shared.configuration import Configuration

logger = logging.getLogger(__name__)


class GitRefsWatcher:
    """Watches main repo's .git for changes, caches ahead/behind per branch.

    Uses reactive pattern:
    - Reads from store.active_branches to know which branches to compute for
    - Writes to ahead_behind_cache signal (keyed by branch name)
    - status_handler reads from ahead_behind_cache
    """

    def __init__(
        self, store: DaemonStore, git_manager: GitManager, config: Configuration, debounce_delay: float = 0.3
    ) -> None:
        self._store = store
        self._git_manager = git_manager
        self._config = config
        self._watcher = GitDirectoryWatcher(self._compute_ahead_behind, debounce_delay)

        # Output: cached ahead/behind per branch name
        # Branches that fail to compute are omitted from the dict (consumer handles missing keys)
        self.ahead_behind_cache: Signal[dict[str, BranchAheadBehind]] = Signal({})

    async def start(self) -> None:
        git_dir = self._config.main_repo / ".git"
        if not git_dir.exists():
            logger.warning("Main repo .git not found: %s", git_dir)
            return
        if self._watcher.start(git_dir):
            logger.info("Watching main repo .git for refs changes: %s", git_dir)
            await self._compute_ahead_behind()

    async def stop(self) -> None:
        await self._watcher.stop()

    async def _compute_ahead_behind(self) -> None:
        """Compute ahead/behind for all active branches."""
        branches = self._store.active_branches()
        result: dict[str, BranchAheadBehind] = {}

        for branch in branches:
            try:
                ahead, behind = self._compute_for_branch(branch)
                result[branch] = BranchAheadBehind(ahead=ahead, behind=behind)
            except (pygit2.GitError, KeyError, ValueError, OSError) as e:
                # Branch that fails to compute is omitted - consumer handles missing keys
                logger.warning("Failed to compute ahead/behind for branch %s: %s", branch, e)

        self.ahead_behind_cache.set(result)

    def _compute_for_branch(self, branch: str) -> tuple[int, int]:
        """Compute ahead/behind for a branch vs config.upstream_branch.

        The upstream branch itself has no divergence. The caller omits failed lookups.
        """
        if branch == self._config.upstream_branch:
            return (0, 0)

        main_repo = self._git_manager.get_repo(self._config.main_repo)

        # Resolve local branch tip
        local_branch = main_repo.branches.local[branch]
        local_id = local_branch.target

        # Resolve upstream branch tip
        upstream_branch = main_repo.branches.local[self._config.upstream_branch]
        upstream_id = upstream_branch.target

        ahead, behind = main_repo.ahead_behind(local_id, upstream_id)
        return (ahead, behind)
