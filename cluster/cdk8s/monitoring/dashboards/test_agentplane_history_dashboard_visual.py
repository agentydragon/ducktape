"""Render an Agentplane dashboard against synthetic Prometheus metrics."""

from __future__ import annotations

from pathlib import Path

import pytest
import pytest_bazel
from playwright.async_api import expect

from cluster.cdk8s.monitoring.dashboards.agentplane_metrics import END, START, Samples
from devinfra.testing.output_writer import BoundTestOutputs
from grafana.visual_tests.visual_browser import capture_dashboard, prometheus_dashboard


def _samples() -> str:
    job = 'job="agentplane/history-service"'
    samples = Samples()

    for writer, trigger in (("sampler", "sampler_batch"), ("runner", "heartbeat")):
        labels = f'{job},writer="{writer}",trigger="{trigger}"'
        for suffix, size in (("entries", 32), ("wire_bytes", 65536)):
            metric = f"agentplane_history_append_{suffix}"
            samples.series(metric + "_count", labels, 20, counter=True)
            samples.series(metric + "_sum", labels, 20 * size, counter=True)
            for le, count in ((size // 2, 6), (size, 14), (size * 2, 20), ("+Inf", 20)):
                samples.series(metric + "_bucket", f'{labels},le="{le}"', count, counter=True)
    for kind, scale in (("TEXT_DELTA", 2), ("BOUNDARY_RECORD", 1)):
        labels = f'{job},kind="{kind}"'
        for operation, rate in (
            ("ordinary_insert", 80),
            ("packed_fresh", 120),
            ("packed_old_tail_delete", 70),
            ("settled_fresh", 20),
            ("settlement_survivor_insert", 5),
        ):
            samples.series(
                "agentplane_history_storage_events_total",
                f'{labels},operation="{operation}"',
                scale * rate,
                counter=True,
            )
        for outcome, rate in (("partial_too_few_fresh", 5), ("full_sealed", 3), ("partial_sealed", 2)):
            samples.series(
                "agentplane_history_pack_cuts_total", f'{labels},outcome="{outcome}"', scale * rate, counter=True
            )
        for source, count in (("fresh", 12), ("old", 7)):
            samples.series(f"agentplane_history_pack_{source}_entries_sum", labels, scale * count * 10, counter=True)
            samples.series(f"agentplane_history_pack_{source}_entries_count", labels, 10, counter=True)
    return samples.render()


@pytest.mark.asyncio
async def test_history_dashboard_visual(tmp_path: Path, test_outputs: BoundTestOutputs) -> None:
    async with prometheus_dashboard(
        tmp_path, test_outputs, title="Agentplane • History", samples=_samples(), start=START, end=END
    ) as (view, url):
        page = view.page
        await page.goto(url, wait_until="domcontentloaded")
        await expect(page.get_by_text("Median", exact=True).first).to_be_visible()
        await capture_dashboard(view)
        await expect(page.get_by_text("No data", exact=True)).to_have_count(0)
        for title, legends in (
            ("Where new events went", ("ordinary_insert", "packed_fresh", "settled_fresh")),
            ("Packing decisions", ("partial_too_few_fresh", "partial_sealed", "full_sealed")),
            ("Ordinary row churn", ("New inserts", "Deleted by packing", "Settlement rewrites")),
        ):
            panel = page.get_by_role("region", name=title, exact=True)
            for legend in legends:
                await expect(panel.get_by_text(legend, exact=True)).to_be_visible()


if __name__ == "__main__":
    pytest_bazel.main()
