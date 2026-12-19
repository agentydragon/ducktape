"""Render an Agentplane dashboard against synthetic Prometheus metrics."""

from __future__ import annotations

import math
from pathlib import Path

import pytest
import pytest_bazel
from playwright.async_api import expect

from devinfra.testing.output_writer import BoundTestOutputs
from grafana.visual_tests.visual_browser import capture_dashboard, prometheus_dashboard
from testing.frontend_visual.context import FROZEN_NOW_MS

_END = FROZEN_NOW_MS // 1000
_START = _END - 3600


def _samples() -> str:
    job = 'job="agentplane/history-service"'
    lines: list[str] = []

    def series(metric: str, labels: str, base: float, *, counter: bool = False) -> None:
        for i, timestamp in enumerate(range(_START - 300, _END + 1, 30)):
            wave = math.sin(i / 10 + base)
            value = base * (i + 5 * wave + 5 if counter else 1 + wave / 3)
            lines.append(f"{metric}{{{labels}}} {value} {timestamp}")

    exporter = 'job="agentplane/central-sampler"'
    for instance in ("a", "b"):
        labels = f'{exporter},instance="{instance}"'
        series("sampler_history_export_pending_entries", labels, 800)
        series("sampler_history_export_oldest_pending_age_seconds", labels, 4)
        series("agentplane_history_sampler_pending_fold_entries", f'{job},instance="{instance}"', 200)
    for metric, labels, scale in (
        ("agentplane_history_sampler_event_age_seconds_bucket", f'{job},stage="append"', 1),
        ("sampler_history_export_ack_age_seconds_bucket", exporter, 1.3),
        ("agentplane_history_sampler_event_age_seconds_bucket", f'{job},stage="thread"', 2),
    ):
        # Keep each interval's bucket increments cumulative, including during a burst.
        for le, fraction in ((0.1, 0.4), (1, 0.99), (5, 1), ("+Inf", 1)):
            total = 0.0
            for i, timestamp in enumerate(range(_START - 300, _END + 1, 30)):
                total += 100 if fraction == 1 else 100 * fraction / (scale + 0.2 * (1 + math.sin(i / 10)))
                lines.append(f'{metric}{{{labels},le="{le}"}} {total} {timestamp}')

    for writer, trigger in (("sampler", "sampler_batch"), ("runner", "heartbeat")):
        labels = f'{job},writer="{writer}",trigger="{trigger}"'
        for suffix, size in (("entries", 32), ("wire_bytes", 65536)):
            metric = f"agentplane_history_append_{suffix}"
            series(metric + "_count", labels, 20, counter=True)
            series(metric + "_sum", labels, 20 * size, counter=True)
            for le, count in ((size // 2, 6), (size, 14), (size * 2, 20), ("+Inf", 20)):
                series(metric + "_bucket", f'{labels},le="{le}"', count, counter=True)
    for kind, scale in (("TEXT_DELTA", 2), ("BOUNDARY_RECORD", 1)):
        labels = f'{job},kind="{kind}"'
        for operation, rate in (
            ("ordinary_insert", 80),
            ("packed_fresh", 120),
            ("packed_old_tail_delete", 70),
            ("settled_fresh", 20),
            ("settlement_survivor_insert", 5),
        ):
            series(
                "agentplane_history_storage_events_total",
                f'{labels},operation="{operation}"',
                scale * rate,
                counter=True,
            )
        for outcome, rate in (("partial_too_few_fresh", 5), ("full_sealed", 3), ("partial_sealed", 2)):
            series("agentplane_history_pack_cuts_total", f'{labels},outcome="{outcome}"', scale * rate, counter=True)
        for source, count in (("fresh", 12), ("old", 7)):
            series(f"agentplane_history_pack_{source}_entries_sum", labels, scale * count * 10, counter=True)
            series(f"agentplane_history_pack_{source}_entries_count", labels, 10, counter=True)
    return "\n".join([*lines, "# EOF", ""])


@pytest.mark.asyncio
async def test_history_dashboard_visual(tmp_path: Path, test_outputs: BoundTestOutputs) -> None:
    async with prometheus_dashboard(
        tmp_path, test_outputs, title="Agentplane • History", samples=_samples(), start=_START, end=_END
    ) as (view, url):
        page = view.page
        await page.goto(url, wait_until="domcontentloaded")
        await expect(page.get_by_text("Median", exact=True).first).to_be_visible()
        await capture_dashboard(view)
        await expect(page.get_by_text("No data", exact=True)).to_have_count(0)
        for title, legends in (
            ("Oldest Sampler event awaiting a completed snapshot", ("Oldest pending",)),
            ("Sampler cursors awaiting snapshot or projection", ("Snapshot pending", "Thread pending")),
            ("Sampler event age at each stage · median", ("History commit", "Sampler ACK", "Thread commit")),
            ("Sampler event age at each stage · p95", ("History commit", "Sampler ACK", "Thread commit")),
            ("Where new events went", ("ordinary_insert", "packed_fresh", "settled_fresh")),
            ("Packing decisions", ("partial_too_few_fresh", "partial_sealed", "full_sealed")),
            ("Ordinary row churn", ("New inserts", "Deleted by packing", "Settlement rewrites")),
        ):
            panel = page.get_by_role("region", name=title, exact=True)
            for legend in legends:
                await expect(panel.get_by_text(legend, exact=True)).to_be_visible()


if __name__ == "__main__":
    pytest_bazel.main()
