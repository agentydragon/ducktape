"""Synthetic Prometheus data for the Agentplane dashboard scenarios."""

import math

from testing.frontend_visual.context import FROZEN_NOW_MS

END = FROZEN_NOW_MS // 1000
START = END - 3600
# Seed five minutes of data before the visible hour for range queries.
TIMESTAMPS = range(START - 300, END + 1, 30)


class Samples:
    def __init__(self) -> None:
        self.lines: list[str] = []

    def series(self, metric: str, labels: str, base: float, *, counter: bool = False) -> None:
        for i, timestamp in enumerate(TIMESTAMPS):
            wave = math.sin(i / 10 + base)
            value = base * (i + 5 * wave + 5 if counter else 1 + wave / 3)
            self.lines.append(f"{metric}{{{labels}}} {value} {timestamp}")

    def constant(self, metric: str, labels: str, value: float) -> None:
        self.lines.extend(f"{metric}{{{labels}}} {value} {t}" for t in TIMESTAMPS)

    def render(self) -> str:
        return "\n".join([*self.lines, "# EOF", ""])
