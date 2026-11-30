from __future__ import annotations

import threading
from collections.abc import Mapping
from dataclasses import dataclass

from rich.console import Console
from rich.live import Live
from rich.progress_bar import ProgressBar
from rich.table import Table
from rich.text import Text

_SCAN_COLUMNS = {"PRUNE": "prune", "KEEP": "keep", "REVIEW": "review"}
_REMOVAL_COLUMNS = {"REMOVED": "removed", "SKIPPED": "skipped", "FAILED": "failed"}
_PROGRESS_BAR_WIDTH = 24


@dataclass(slots=True)
class _PhaseProgress:
    total: int
    counts: dict[str, int]


class ProgressReporter:
    """Live per-phase progress rendered as a borderless table: one row per phase, with its
    outcome counts in aligned columns and a bar; a no-op off a TTY (`rich.live.Live` detects
    this itself).

    A scan over hundreds of worktrees and branches, or the removal of large trees, can take
    minutes with nothing else to show for it in the meantime — this renders in place instead
    of the wall of `logger.info` lines underneath (still there, for `--verbose`). Updates take
    a lock, which the classification worker pools rely on. `transient=True` clears the table
    on completion — the CLI's own report print, right after, is the record of the outcome.

    Used as a context manager around each scan or removal step: `Live` owns the terminal's
    bottom region while live, so any other output must happen with it stopped, not
    interleaved. Each entry starts with an empty table.
    """

    def __init__(self, columns: Mapping[str, str]) -> None:
        self._columns = columns  # outcome key → column header
        self._console = Console(stderr=True)
        self._phases: dict[str, _PhaseProgress] = {}
        self._live: Live | None = None
        self._lock = threading.Lock()

    @classmethod
    def for_scans(cls) -> ProgressReporter:
        return cls(_SCAN_COLUMNS)

    @classmethod
    def for_removals(cls) -> ProgressReporter:
        return cls(_REMOVAL_COLUMNS)

    def __enter__(self) -> ProgressReporter:
        self._phases.clear()
        self._live = Live(self.render(), console=self._console, transient=True)
        self._live.start()
        return self

    def __exit__(self, *exc_info: object) -> None:
        assert self._live is not None
        self._live.stop()
        self._live = None

    def render(self) -> Table:
        table = Table.grid(padding=(0, 2))
        table.add_column()
        for _ in self._columns:
            table.add_column(justify="right")
        table.add_column()
        table.add_column(justify="right")
        table.add_row("", *(Text(label, style="dim") for label in self._columns.values()), "", "")
        for phase, state in self._phases.items():
            done = sum(state.counts.values())
            table.add_row(
                phase,
                *(str(state.counts[key]) for key in self._columns),
                ProgressBar(total=state.total, completed=done, width=_PROGRESS_BAR_WIDTH),
                f"{done}/{state.total}",
            )
        return table

    def _refresh(self) -> None:
        assert self._live is not None
        self._live.update(self.render())

    def start_phase(self, phase: str, total: int) -> None:
        with self._lock:
            self._phases[phase] = _PhaseProgress(total, dict.fromkeys(self._columns, 0))
            self._refresh()

    def record(self, phase: str, outcome: str) -> None:
        with self._lock:
            self._phases[phase].counts[outcome] += 1
            self._refresh()
