"""Render the Agentplane Go runtime dashboard against synthetic OTLP-style and Prometheus-scraped metrics."""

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
_UNSET_LIMIT = 9223372036854775807


def _samples() -> str:
    lines: list[str] = []

    def series(metric: str, labels: str, base: float, *, counter: bool = False) -> None:
        for i, timestamp in enumerate(range(_START - 300, _END + 1, 30)):
            wave = math.sin(i / 10 + base)
            value = base * (i + 5 * wave + 5) if counter else base * (1 + wave / 3)
            lines.append(f"{metric}{{{labels}}} {value} {timestamp}")

    def constant(metric: str, labels: str, value: float) -> None:
        lines.extend(f"{metric}{{{labels}}} {value} {t}" for t in range(_START - 300, _END + 1, 30))

    # Exported over OTLP by `agentplane/observability`.
    for service, scale in (("central-sampler", 4), ("actions", 1)):
        labels = f'job="agentplane/{service}",instance="{service}-fixture"'
        series("process_memory_rss", labels, scale * 2**28)
        series("runtime_go_mem_heap_inuse", labels, scale * 2**27)
        series("runtime_go_goroutines", labels, scale * 60)
        series("process_open_file_descriptors", labels, scale * 20)
        series("process_cpu_time", labels, 0.05 * scale, counter=True)
        series("runtime_go_gc_pause_total", labels, 0.0001 * scale, counter=True)
        series(
            "container_memory_working_set_bytes",
            f'{_NS},container="{service}",pod="{service}-fixture"',
            scale * 2**28 + scale * 2**26,
        )
    constant("runtime_go_mem_limit", 'job="agentplane/central-sampler",instance="central-sampler-fixture"', 2**30)
    # Scraped from `/metrics` by a ServiceMonitor.
    for service, scale in (("environments", 1), ("policy-controller", 2)):
        labels = f'{_NS},job="{service}",pod="{service}-fixture"'
        series("process_resident_memory_bytes", labels, scale * 2**26)
        series("go_memstats_heap_inuse_bytes", labels, scale * 2**25)
        series("go_goroutines", labels, scale * 100)
        series("process_open_fds", labels, scale * 30)
        series("process_cpu_seconds_total", labels, 0.02 * scale, counter=True)
        series("go_gc_duration_seconds_sum", labels, 0.00005 * scale, counter=True)
        series(
            "container_memory_working_set_bytes",
            f'{_NS},container="{service}",pod="{service}-fixture"',
            scale * 2**26 + 2**24,
        )
    constant("go_gc_gomemlimit_bytes", f'{_NS},job="environments",pod="environments-fixture"', 2**29)
    constant("go_gc_gomemlimit_bytes", f'{_NS},job="policy-controller",pod="policy-controller-fixture"', _UNSET_LIMIT)
    return "\n".join([*lines, "# EOF", ""])


@pytest.mark.asyncio
async def test_go_runtime_dashboard_visual(tmp_path: Path, test_outputs: BoundTestOutputs) -> None:
    async with prometheus_dashboard(
        tmp_path, test_outputs, title="Agentplane • Go runtime", samples=_samples(), start=_START, end=_END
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
