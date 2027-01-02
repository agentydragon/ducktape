"""Render the real Piraeus dashboard against synthetic Prometheus metrics."""

from __future__ import annotations

from pathlib import Path

import pytest
import pytest_bazel
from playwright.async_api import expect

from cluster.cdk8s.monitoring.dashboards import piraeus_metrics
from devinfra.testing.output_writer import BoundTestOutputs
from grafana.visual_tests.visual_browser import capture_dashboard, prometheus_dashboard
from grafana.visual_tests.visual_harness import record_stage


@pytest.mark.asyncio
async def test_piraeus_dashboard_visual(tmp_path: Path, test_outputs: BoundTestOutputs) -> None:
    async with prometheus_dashboard(
        tmp_path,
        test_outputs,
        title="Piraeus Grafana dashboard",
        samples=piraeus_metrics.samples(),
        start=piraeus_metrics.START,
        end=piraeus_metrics.END,
    ) as (view, url):
        page = view.page
        await page.goto(f"{url}&var-node=All", wait_until="domcontentloaded")
        await expect(page.get_by_text("Piraeus thin-pool accounting by storage node", exact=True)).to_be_visible()
        capacity = page.get_by_role("region", name="Physical pool capacity")
        await expect(capacity.get_by_text("6 TiB", exact=True)).to_be_visible()
        await expect(capacity.get_by_text("3 TiB", exact=True)).to_be_visible()
        await expect(capacity.get_by_text("512 GiB", exact=True)).to_be_visible()
        for title in (
            "Physical pool used",
            "Physical pool capacity",
            "Physical pool free",
            "Diskful copy limits",
            "Uncommitted limit headroom",
            "Copy limits / pool capacity",
        ):
            # The per-node rows further down repeat some of these titles.
            panel = page.get_by_role("region", name=title, exact=True).first
            for pool in ("archive", "hdd", "ssd"):
                await expect(panel.get_by_text(pool, exact=True)).to_be_visible()
            text = await panel.inner_text()
            assert text.index("archive") < text.index("hdd") < text.index("ssd"), (title, text)
        record_stage("capturing full dashboard")
        await capture_dashboard(view)
        assert await page.get_by_text("No data", exact=True).count() == 0
        record_stage("checking pool selection on mixed-pool node")
        for pool, expected_capacity in (("hdd", "2 TiB"), ("ssd", "1 TiB"), ("archive", "512 GiB")):
            record_stage(f"checking {pool} on mixed-pool node")
            tier_page = await page.context.new_page()
            await tier_page.goto(f"{url}&var-node=storage-mixed&var-storage_pool={pool}", wait_until="domcontentloaded")
            tier_capacity = tier_page.get_by_role("region", name="Physical pool capacity")
            await expect(tier_capacity.get_by_text(expected_capacity, exact=True)).to_be_visible()
            await tier_page.close()
        record_stage("captures complete")


if __name__ == "__main__":
    pytest_bazel.main()
