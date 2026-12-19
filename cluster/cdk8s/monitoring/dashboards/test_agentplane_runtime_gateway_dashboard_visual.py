"""Render two replicas through a watch outage and recovery."""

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
    lines = []
    for replica in ("a", "b"):
        labels = f'namespace="agentplane-staging",pod="runtime-gateway-{replica}"'
        for i, timestamp in enumerate(range(_START - 300, _END + 1, 15)):
            lapse = max(0, min(6, i - 160)) if replica == "b" else 0
            stalled = lapse in range(1, 6)
            for metric, value in (
                ("snapshot_age_seconds", 15 * lapse if stalled else 1 + i % 4),
                ("authenticated_connections", 8 if stalled else 12),
                ("watch_reconnects_total", lapse),
            ):
                lines.append(f"agentplane_runtime_gateway_{metric}{{{labels}}} {value} {timestamp}")
            for reason, count in (("expired", max(0, lapse - 2)), ("disconnected", lapse)):
                lines.append(
                    f'agentplane_runtime_gateway_admission_rejections_total{{{labels},reason="{reason}"}} {count} {timestamp}'
                )
    return "\n".join([*lines, "# EOF", ""])


@pytest.mark.asyncio
async def test_runtime_gateway_dashboard_visual(tmp_path: Path, test_outputs: BoundTestOutputs) -> None:
    async with prometheus_dashboard(
        tmp_path, test_outputs, title="Agentplane • Runtime Gateway", samples=_samples(), start=_START, end=_END
    ) as (view, url):
        page = view.page
        await page.goto(url, wait_until="domcontentloaded")
        for title in (
            "Assignment snapshot age",
            "Authenticated Runtime connections",
            "Assignment watch reconnects · 5 min",
        ):
            panel = page.get_by_role("region", name=title, exact=True)
            for pod in ("runtime-gateway-a", "runtime-gateway-b"):
                await expect(panel.get_by_text(pod, exact=True)).to_be_visible()
        for reason in ("expired", "disconnected"):
            await expect(page.get_by_text(reason, exact=True)).to_be_visible()
        await expect(page.get_by_text("No data", exact=True)).to_have_count(0)
        await capture_dashboard(view)


if __name__ == "__main__":
    pytest_bazel.main()
