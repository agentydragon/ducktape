"""Deliver Git metadata changes from watchdog's thread to the daemon's event loop."""

import asyncio
import logging
from collections.abc import Awaitable, Callable
from pathlib import Path

from watchdog.events import FileSystemEvent, FileSystemEventHandler
from watchdog.observers import Observer
from watchdog.observers.api import BaseObserver

logger = logging.getLogger(__name__)


def worktree_git_dir(worktree: Path) -> Path | None:
    """Linked worktrees point at their own Git metadata via a gitdir file."""
    path = worktree / ".git"
    if path.is_dir():
        return path
    if path.is_file():
        try:
            content = path.read_text(encoding="utf-8", errors="ignore").strip()
        except OSError:
            return None
        if content.startswith("gitdir:"):
            target = Path(content.removeprefix("gitdir:").strip())
            return target if target.is_absolute() else (worktree / target).resolve()
    return None


class GitDirectoryWatcher(FileSystemEventHandler):
    """Coalesce file creates and modifications into a refresh after a quiet period."""

    def __init__(self, refresh: Callable[[], Awaitable[None]], debounce_delay: float) -> None:
        self._refresh = refresh
        self._delay = debounce_delay
        self._loop: asyncio.AbstractEventLoop | None = None
        self._observer: BaseObserver | None = None
        self._pending: asyncio.Task[None] | None = None

    def start(self, git_dir: Path) -> bool:
        """Return true only when starting a new observer."""
        if self._observer is not None:
            return False
        self._loop = asyncio.get_running_loop()
        observer = Observer()
        observer.schedule(self, str(git_dir), recursive=True)
        observer.start()
        self._observer = observer
        return True

    def on_any_event(self, event: FileSystemEvent) -> None:
        loop = self._loop
        if loop is not None and not event.is_directory and event.event_type in {"created", "modified"}:
            loop.call_soon_threadsafe(self._schedule)

    def _schedule(self) -> None:
        if self._loop is None:  # An event queued before stop() can run during the join.
            return
        if self._pending:
            self._pending.cancel()
        self._pending = asyncio.create_task(self._debounced())

    async def _debounced(self) -> None:
        await asyncio.sleep(self._delay)
        await self._refresh()

    async def stop(self) -> None:
        self._loop = None
        if self._pending:
            self._pending.cancel()
            self._pending = None
        if self._observer:
            observer, self._observer = self._observer, None
            observer.stop()
            await asyncio.to_thread(observer.join)
