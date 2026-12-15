"""Worktree operations orchestrator layer that performs I/O and subprocess work."""

from __future__ import annotations

import asyncio
import contextlib
import logging
import shutil
from collections.abc import Callable
from pathlib import Path

import pygit2

from x.wt.server.copy_strategies import get_copy_strategy
from x.wt.server.git_manager import GitManager
from x.wt.server.github_client import GitHubInterface
from x.wt.shared.configuration import Configuration
from x.wt.shared.error_handling import ErrorContext, validate_worktree_name
from x.wt.shared.protocol import HookOutputEvent, HookRunResult, HookStream

logger = logging.getLogger(__name__)


class WorktreeService:
    """Worktree operations orchestrator.

    Responsibilities:
    - Validate names and configuration
    - Create branches and add worktrees (delegates to GitManager)
    - Optional hydration (copy or checkout) per configuration
    - Run post-creation hooks with streaming sink
    - Query processes that hold files in a worktree

    Note: This layer performs filesystem and subprocess I/O.
    """

    def __init__(self, git_manager: GitManager, github: GitHubInterface | None):
        self.git_manager = git_manager
        self.github = github

    def list_worktrees(self, config: Configuration) -> list[tuple[str, Path, bool]]:
        worktree_infos = self.git_manager.list_worktrees()
        return [
            (info.path.name, info.path, info.exists)
            for info in worktree_infos
            if self._is_managed_worktree(info.path, config) and not info.is_main
        ]

    def _is_managed_worktree(self, path: Path, config: Configuration) -> bool:
        # Skip the main repo
        if path.resolve() == config.main_repo.resolve():
            return False

        # Only include worktrees in our managed directory
        if not path.is_relative_to(config.worktrees_dir):
            return False

        # Filter out hidden worktrees using configurable patterns
        return not any(path.name.startswith(pattern) for pattern in config.hidden_worktree_patterns)

    def _require_post_creation_script_valid(self, config: Configuration) -> None:
        if config.post_creation_script:
            script = config.post_creation_script
            if not script.is_file():
                raise FileNotFoundError(f"Post-creation script {script} is not a file")

    def create_worktree(
        self, config: Configuration, name: str, source_worktree: Path | None = None, source_branch: str | None = None
    ) -> Path:
        validate_worktree_name(name)
        self._require_post_creation_script_valid(config)
        exclude: Path | None = None
        if config.hydrate_worktrees and source_worktree is not None:
            source_worktree = source_worktree.resolve()
            if not source_worktree.exists():
                raise RuntimeError(f"Source worktree does not exist: {source_worktree}")
            managed_dir = config.worktrees_dir.resolve()
            if managed_dir == source_worktree:
                raise RuntimeError(f"Managed worktrees directory is the copy source: {source_worktree}")
            if managed_dir.is_relative_to(source_worktree):
                exclude = managed_dir.relative_to(source_worktree)
        worktree_path: Path = config.worktrees_dir / name

        if worktree_path.exists():
            raise RuntimeError(f"Worktree '{name}' already exists at {worktree_path}")

        # Ensure worktrees directory exists
        config.worktrees_dir.mkdir(parents=True, exist_ok=True)

        with ErrorContext("create_worktree", name):
            branch_name = f"{config.branch_prefix}{name}"

            # Use provided source_branch if given; otherwise configured upstream
            self.git_manager.create_branch(branch_name, source_branch or config.upstream_branch)

            # Create worktree
            self.git_manager.worktree_add(worktree_path, branch_name)

            # Hydrate with dirty state if source provided
            if config.hydrate_worktrees:
                if source_worktree:
                    logger.info(f"Hydrating new worktree in {worktree_path} from {source_worktree}.")
                    self._hydrate_worktree(config, source_worktree, worktree_path, exclude=exclude)
                else:
                    logger.info(f"Hydrating new worktree in {worktree_path} by checking out {branch_name}.")
                    repo = pygit2.Repository(worktree_path)
                    repo.set_head(f"refs/heads/{branch_name}")
                    repo.checkout_head(strategy=pygit2.GIT_CHECKOUT_FORCE)
            else:
                logger.info("Not hydrating worktree.")
            return worktree_path

    def get_worktree_path(self, config: Configuration, name: str) -> Path:
        return config.worktrees_dir / name

    async def remove_worktree(self, config: Configuration, name: str, *, force: bool = False) -> None:
        """Remove a worktree by name and clean up its directory."""
        validate_worktree_name(name)
        worktree_path = self.get_worktree_path(config, name)
        if not worktree_path.exists():
            return
        self.git_manager.worktree_remove(worktree_path, force=force)
        with contextlib.suppress(Exception):
            shutil.rmtree(worktree_path, ignore_errors=True)

    def require_worktree_exists(self, config: Configuration, name: str) -> Path:
        worktree_path = self.get_worktree_path(config, name)
        if not worktree_path.exists():
            raise RuntimeError(f"Worktree '{name}' does not exist")
        return worktree_path

    def _hydrate_worktree(self, config: Configuration, src: Path, dst: Path, *, exclude: Path | None) -> None:
        # Worktree creation uses --no-checkout, so seed the index from HEAD without writing files.
        repo = self.git_manager.get_repo(dst)
        index = repo.index
        index.read_tree(repo.head.peel(pygit2.Commit).tree)
        index.write()
        get_copy_strategy(config.cow_method).copy(src, dst, exclude=exclude)

    @staticmethod
    async def run_post_creation_script(
        script: Path, worktree_path: Path, sink: Callable[[HookOutputEvent], None] | None = None, deadline: float = 60.0
    ) -> HookRunResult:
        # The script may have disappeared during checkout or hydration.
        if not await asyncio.to_thread(script.is_file):
            exists = await asyncio.to_thread(script.exists)
            return HookRunResult(ran=False, error="not_file" if exists else "not_found")

        proc = await asyncio.create_subprocess_exec(
            script,
            f"--worktree_root={worktree_path}",
            f"--worktree_name={worktree_path.name}",
            cwd=worktree_path,
            stdin=asyncio.subprocess.DEVNULL,  # ensure valid fd 0 for hook
            # avoids CPython init_sys_streams crashes if parent stdin is closed
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
        )

        assert proc.stdout is not None
        assert proc.stderr is not None

        async def read_output(reader: asyncio.StreamReader, stream: HookStream) -> str | None:
            if sink is None:
                return (await reader.read()).decode(errors="replace") or None
            preview = ""
            while chunk := await reader.read(4096):
                text = chunk.decode(errors="replace")
                preview = (preview + text)[-8192:]
                try:
                    sink(HookOutputEvent(stream=stream, output=text))
                except Exception:
                    logger.debug("hook sink failed", exc_info=True)
            return preview or None

        async with asyncio.TaskGroup() as readers:
            stdout = readers.create_task(read_output(proc.stdout, HookStream.STDOUT))
            stderr = readers.create_task(read_output(proc.stderr, HookStream.STDERR))
            try:
                await asyncio.wait_for(proc.wait(), timeout=deadline)
            except TimeoutError:
                with contextlib.suppress(ProcessLookupError):
                    proc.kill()
                await proc.wait()
                stdout.cancel()
                stderr.cancel()
                return HookRunResult(ran=True, error="timeout", timeout_secs=deadline)

        return HookRunResult(
            ran=True,
            exit_code=proc.returncode,
            stdout=stdout.result(),
            stderr=stderr.result(),
            streamed=True if sink is not None else None,
        )
