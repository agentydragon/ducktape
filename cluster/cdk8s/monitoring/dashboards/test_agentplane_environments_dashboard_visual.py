"""Render the Agentplane environment dashboard against synthetic Prometheus metrics."""

from __future__ import annotations

from pathlib import Path

import pytest
import pytest_bazel
from playwright.async_api import expect

from cluster.cdk8s.monitoring.dashboards.agentplane_metrics import END, START, Samples
from devinfra.testing.output_writer import BoundTestOutputs
from grafana.visual_tests.visual_browser import capture_dashboard, prometheus_dashboard

_NS = 'namespace="agentplane-staging"'
_ENVIRONMENT_LABEL = "label_agentplane_allegedly_works_environment_uid"


def _samples() -> str:
    samples = Samples()

    for name, amount in [("fixture-environment-alpha", 2.0), ("fixture-environment-beta", 1.0)]:
        pod = f'{_NS},pod="{name}"'
        # The controller labels the Pod with its Environment name; kube-state-metrics
        # exports the allowlisted label with value one.
        samples.constant("kube_pod_labels", f'{pod},{_ENVIRONMENT_LABEL}="{name}"', 1)
        for container in ("environment-runtime", "codex-executor"):
            samples.series(
                "container_cpu_usage_seconds_total",
                f'{pod},container="{container}",cpu="total"',
                amount * 5,
                counter=True,
            )
            samples.series("container_memory_working_set_bytes", f'{pod},container="{container}"', amount * 2**28)
    # A service Pod without the Environment label must be excluded by the join.
    service = f'{_NS},pod="central-sampler-fixture"'
    samples.constant("kube_pod_labels", service, 1)
    samples.series(
        "container_cpu_usage_seconds_total", f'{service},container="central-sampler",cpu="total"', 5, counter=True
    )
    samples.series("container_memory_working_set_bytes", f'{service},container="central-sampler"', 2**30)
    return samples.render()


@pytest.mark.asyncio
async def test_environments_dashboard_visual(tmp_path: Path, test_outputs: BoundTestOutputs) -> None:
    async with prometheus_dashboard(
        tmp_path, test_outputs, title="Agentplane • Environments", samples=_samples(), start=START, end=END
    ) as (view, url):
        page = view.page
        await page.goto(url, wait_until="domcontentloaded")
        for title in ("CPU usage · per environment", "Memory working set · per environment"):
            panel = page.get_by_role("region", name=title, exact=True)
            for name in ("fixture-environment-alpha", "fixture-environment-beta"):
                await expect(panel.get_by_text(name, exact=True)).to_be_visible()
        for title in ("CPU usage · all environments", "Memory working set · all environments"):
            panel = page.get_by_role("region", name=title, exact=True)
            await expect(panel.get_by_text("All environments", exact=True)).to_be_visible()
        await expect(page.get_by_text("No data", exact=True)).to_have_count(0)
        await capture_dashboard(view)


if __name__ == "__main__":
    pytest_bazel.main()
