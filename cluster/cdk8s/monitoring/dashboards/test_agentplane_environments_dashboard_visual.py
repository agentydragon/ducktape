"""Render the Agentplane environment dashboard against synthetic Prometheus metrics."""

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

_NS = 'namespace="agentplane-staging"'
_ENVIRONMENT_LABEL = "label_agentplane_allegedly_works_environment_uid"


def _samples() -> str:
    lines: list[str] = []

    def series(metric: str, labels: str, base: float, *, counter: bool = False) -> None:
        for i, timestamp in enumerate(range(_START - 300, _END + 1, 30)):
            wave = math.sin(i / 10 + base)
            value = base * (i + 5 * wave + 5 if counter else 1 + wave / 3)
            if metric == "kube_pod_labels":
                value = base
            lines.append(f"{metric}{{{labels}}} {value} {timestamp}")

    for name, amount in [("fixture-environment-alpha", 2.0), ("fixture-environment-beta", 1.0)]:
        pod = f'{_NS},pod="{name}"'
        # The controller labels the Pod with its Environment name; kube-state-metrics
        # exports the allowlisted label with value one.
        series("kube_pod_labels", f'{pod},{_ENVIRONMENT_LABEL}="{name}"', 1)
        for container in ("environment-runtime", "codex-executor"):
            series(
                "container_cpu_usage_seconds_total",
                f'{pod},container="{container}",cpu="total"',
                amount * 5,
                counter=True,
            )
            series("container_memory_working_set_bytes", f'{pod},container="{container}"', amount * 2**28)
    # A service Pod without the Environment label must be excluded by the join.
    service = f'{_NS},pod="central-sampler-fixture"'
    series("kube_pod_labels", service, 1)
    series("container_cpu_usage_seconds_total", f'{service},container="central-sampler",cpu="total"', 5, counter=True)
    series("container_memory_working_set_bytes", f'{service},container="central-sampler"', 2**30)
    return "\n".join([*lines, "# EOF", ""])


@pytest.mark.asyncio
async def test_environments_dashboard_visual(tmp_path: Path, test_outputs: BoundTestOutputs) -> None:
    async with prometheus_dashboard(
        tmp_path, test_outputs, title="Agentplane • Environments", samples=_samples(), start=_START, end=_END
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
