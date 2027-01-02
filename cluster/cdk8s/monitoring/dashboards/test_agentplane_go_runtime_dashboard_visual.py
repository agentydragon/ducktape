"""Render the Agentplane Go runtime dashboard against synthetic OTLP-style and Prometheus-scraped metrics."""

from __future__ import annotations

from pathlib import Path

import pytest
import pytest_bazel
from playwright.async_api import expect

from cluster.cdk8s.monitoring.dashboards.agentplane_metrics import END, START, Samples
from devinfra.testing.output_writer import BoundTestOutputs
from grafana.visual_tests.visual_browser import capture_dashboard, prometheus_dashboard

_NS = 'namespace="agentplane-staging"'
_UNSET_LIMIT = 9223372036854775807


def _samples() -> str:
    samples = Samples()

    # Exported over OTLP by `agentplane/observability`.
    for service, scale in (("central-sampler", 4), ("actions", 1)):
        labels = f'job="agentplane/{service}",instance="{service}-fixture"'
        samples.series("process_memory_rss", labels, scale * 2**28)
        samples.series("runtime_go_mem_heap_inuse", labels, scale * 2**27)
        samples.series("runtime_go_goroutines", labels, scale * 60)
        samples.series("process_open_file_descriptors", labels, scale * 20)
        samples.series("process_cpu_time", labels, 0.05 * scale, counter=True)
        samples.series("runtime_go_gc_pause_total", labels, 0.0001 * scale, counter=True)
        samples.series(
            "container_memory_working_set_bytes",
            f'{_NS},container="{service}",pod="{service}-fixture"',
            scale * 2**28 + scale * 2**26,
        )
    samples.constant(
        "runtime_go_mem_limit", 'job="agentplane/central-sampler",instance="central-sampler-fixture"', 2**30
    )
    # Scraped from `/metrics` by a ServiceMonitor.
    for service, scale in (("environments", 1), ("policy-controller", 2)):
        labels = f'{_NS},job="{service}",pod="{service}-fixture"'
        samples.series("process_resident_memory_bytes", labels, scale * 2**26)
        samples.series("go_memstats_heap_inuse_bytes", labels, scale * 2**25)
        samples.series("go_goroutines", labels, scale * 100)
        samples.series("process_open_fds", labels, scale * 30)
        samples.series("process_cpu_seconds_total", labels, 0.02 * scale, counter=True)
        samples.series("go_gc_duration_seconds_sum", labels, 0.00005 * scale, counter=True)
        samples.series(
            "container_memory_working_set_bytes",
            f'{_NS},container="{service}",pod="{service}-fixture"',
            scale * 2**26 + 2**24,
        )
    samples.constant("go_gc_gomemlimit_bytes", f'{_NS},job="environments",pod="environments-fixture"', 2**29)
    samples.constant(
        "go_gc_gomemlimit_bytes", f'{_NS},job="policy-controller",pod="policy-controller-fixture"', _UNSET_LIMIT
    )
    return samples.render()


@pytest.mark.asyncio
async def test_go_runtime_dashboard_visual(tmp_path: Path, test_outputs: BoundTestOutputs) -> None:
    async with prometheus_dashboard(
        tmp_path, test_outputs, title="Agentplane • Go runtime", samples=_samples(), start=START, end=END
    ) as (view, url):
        page = view.page
        await page.goto(url, wait_until="domcontentloaded")
        await expect(page.get_by_text("central-sampler", exact=True).first).to_be_visible()
        await capture_dashboard(view)
        await expect(page.get_by_text("No data", exact=True)).to_have_count(0)
        for title in (
            "Process RSS",
            "Go heap in use",
            "Container memory outside the Go process",
            "Goroutines",
            "GC pause time",
            "Process CPU",
            "Open descriptors",
        ):
            panel = page.get_by_role("region", name=title, exact=True)
            for legend in ("actions", "central-sampler", "environments", "policy-controller"):
                await expect(panel.get_by_text(legend, exact=True)).to_be_visible()
        # The limit is set on one OTLP and one scraped service; the scraped maximum-int64 reading is dropped.
        headroom = page.get_by_role("region", name="Headroom to GOMEMLIMIT", exact=True)
        await expect(headroom.get_by_text("central-sampler", exact=True)).to_be_visible()
        await expect(headroom.get_by_text("environments", exact=True)).to_be_visible()
        await expect(headroom.get_by_text("policy-controller", exact=True)).to_have_count(0)


if __name__ == "__main__":
    pytest_bazel.main()
