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
    ns = 'namespace="agentplane-staging"'
    samples = Samples()

    for service, amount in [("central-sampler", 2), ("actions", 1)]:
        container = f'{ns},container="{service}",pod="{service}-fixture"'
        samples.constant("kube_deployment_spec_replicas", f'{ns},deployment="{service}"', amount)
        samples.constant("kube_deployment_status_replicas_available", f'{ns},deployment="{service}"', amount)
        samples.series("kube_pod_container_status_restarts_total", container, 0.1 * amount, counter=True)
        samples.series("container_cpu_usage_seconds_total", container + ',cpu="total"', amount * 5, counter=True)
        samples.series("container_memory_working_set_bytes", container, amount * 2**28)
    return samples.render()


@pytest.mark.asyncio
async def test_services_dashboard_visual(tmp_path: Path, test_outputs: BoundTestOutputs) -> None:
    async with prometheus_dashboard(
        tmp_path, test_outputs, title="Agentplane • Services", samples=_samples(), start=START, end=END
    ) as (view, url):
        page = view.page
        await page.goto(url, wait_until="domcontentloaded")
        await expect(page.get_by_text("central-sampler", exact=True).first).to_be_visible()
        await capture_dashboard(view)
        await expect(page.get_by_text("No data", exact=True)).to_have_count(0)
        for title in ("Available replicas", "Container restarts · 15 min", "CPU usage", "Memory working set"):
            panel = page.get_by_role("region", name=title, exact=True)
            for legend in ("actions", "central-sampler"):
                await expect(panel.get_by_text(legend, exact=True)).to_be_visible()


if __name__ == "__main__":
    pytest_bazel.main()
