"""Render the real Agentplane dashboard against synthetic Prometheus metrics."""

from __future__ import annotations

import asyncio
import json
import math
import os
from pathlib import Path

import pytest
import pytest_bazel
from playwright.async_api import Response, async_playwright, expect
from python.runfiles import Runfiles

from devinfra.testing.output_writer import BoundTestOutputs
from grafana.visual_tests.visual_browser import capture_dashboard
from grafana.visual_tests.visual_harness import grafana_dashboard, record_stage
from testing.frontend_visual.capture import VisualPage
from testing.frontend_visual.context import FROZEN_NOW_MS, deterministic_browser_context

_END = FROZEN_NOW_MS // 1000
_START = _END - 3600


def _samples() -> str:
    job = 'job="agentplane/central-sampler"'
    ns = 'namespace="agentplane-staging"'
    lines: list[str] = []

    def series(metric: str, labels: str, base: float, *, counter: bool = False) -> None:
        for i, timestamp in enumerate(range(_START - 300, _END + 1, 30)):
            wave = math.sin(i / 10)
            value = base * (i + 5 * wave if counter else 1 + wave / 3)
            if metric in {
                "kube_deployment_status_replicas_available",
                "sampler_pending_provider_events",
                "cnpg_backends_total",
                "kube_pod_container_status_restarts_total",
            }:
                value = round(value)
            lines.append(f"{metric}{{{labels}}} {value} {timestamp}")

    series("sampler_pending_provider_events", job, 12)
    series("sampler_oldest_unpersisted_event_age_seconds", job, 2)
    for stage, rate in [("received", 90), ("parsed", 75), ("persisted", 60)]:
        series("sampler_provider_events_total", f'{job},stage="{stage}"', rate, counter=True)
    for metric, extra, scale in [
        ("provider_generation", "", 10),
        ("provider_completion_lag", "", 30),
        ("wire_to_projection", "", 2),
        ("evidence_transaction", ',outcome="ok"', 0.25),
        ("evidence_phase", ',phase="commit"', 0.05),
        ("evidence_phase", ',phase="append"', 0.1),
        ("sampling_result_to_cell_dispatch", "", 5),
        ("cell_result_to_sampling_dispatch", "", 1),
    ]:
        for bucket, rate in [(scale / 2, 5), (scale, 10), ("+Inf", 10)]:
            series(f"sampler_{metric}_seconds_bucket", f'{job}{extra},le="{bucket}"', rate, counter=True)
    for direction, scale in [("model_to_cell", 1), ("cell_to_model", 2)]:
        labels = f'{job},direction="{direction}"'
        paths = [("separate", 12)]
        if direction == "model_to_cell":
            paths.append(("shared", 20))
        for path, total in paths:
            for bucket, count in [
                ("1", total // 2 if path == "shared" else total // 4),
                ("2.5", total if path == "shared" else total // 2),
                ("5", total),
                ("+Inf", total),
            ]:
                series(
                    "sampler_handoff_to_request_seconds_bucket",
                    f'{labels},commit_path="{path}",le="{bucket}"',
                    count,
                    counter=True,
                )
            series("sampler_handoff_pairs_total", f'{labels},outcome="paired_{path}"', total, counter=True)
        for count, outcome in enumerate(["missing_start", "missing_send", "interrupted", "superseded"], start=1):
            series("sampler_handoff_pairs_total", f'{labels},outcome="{outcome}"', count, counter=True)
        for phase, seconds in [
            ("result_transaction_finish", 2),
            ("intervening_transactions", 6),
            ("outside_transactions", 1),
            ("dispatch_transaction_begin", 3),
        ]:
            values = f'{labels},phase="{phase}"'
            series("sampler_handoff_phase_seconds_sum", values, seconds * scale, counter=True)
            series("sampler_handoff_phase_seconds_count", values, 10, counter=True)
        for group, seconds in [("read", 4), ("execution", 2)]:
            series(
                "sampler_handoff_intervening_transaction_seconds_sum",
                f'{labels},operation_group="{group}"',
                seconds * scale,
                counter=True,
            )
    series("sampler_evidence_batch_size_sum", job, 90, counter=True)
    series("sampler_evidence_batch_size_count", job, 10, counter=True)
    for service, amount in [("central-sampler", 2), ("actions", 1)]:
        container = f'{ns},container="{service}"'
        series("kube_deployment_status_replicas_available", f'{ns},deployment="{service}"', amount)
        series("kube_pod_container_status_restarts_total", container, 0.1 * amount, counter=True)
        series("container_cpu_usage_seconds_total", container + ',cpu="total"', amount * 5, counter=True)
        series("container_memory_working_set_bytes", container, amount * 2**28)
    series("cnpg_backends_total", ns + ',datname="central_sampler",state="active"', 10)
    return "\n".join([*lines, "# EOF", ""])


@pytest.mark.asyncio
async def test_agentplane_dashboard_visual(tmp_path: Path, test_outputs: BoundTestOutputs) -> None:
    with grafana_dashboard(
        json.loads((Runfiles.CreateOrRaise().root() / os.environ["GRAFANA_DASHBOARD_RLOCATION"]).read_text()),
        prometheus_samples=(tmp_path, _samples()),
    ) as base_url:
        async with (
            async_playwright() as playwright,
            deterministic_browser_context(
                playwright, viewport={"width": 1440, "height": 900}, frozen_now_ms=FROZEN_NOW_MS, color_scheme="dark"
            ) as context,
        ):
            page = await context.new_page()
            with VisualPage(page, outputs=test_outputs, title="Agentplane Grafana dashboard") as view:
                query_errors: list[str] = []
                checks: list[asyncio.Task[None]] = []

                async def check_query(response: Response) -> None:
                    if "/api/ds/query" not in response.url:
                        return
                    if response.status >= 400:
                        query_errors.append(f"datasource HTTP {response.status}: {response.url}")
                        return
                    body = await response.json()
                    query_errors.extend(
                        str(result["error"]) for result in body.get("results", {}).values() if result.get("error")
                    )

                page.on("response", lambda response: checks.append(asyncio.create_task(check_query(response))))
                url = f"{base_url}/d/agentplane/agentplane?orgId=1&kiosk=1&render=1&fullPageImage=true&from={_START * 1000}&to={_END * 1000}"
                record_stage("loading Agentplane")
                await page.goto(url, wait_until="domcontentloaded")
                await expect(page.get_by_text("Completion lag", exact=True)).to_be_visible()
                await capture_dashboard(view)
                await asyncio.gather(*checks)
                assert not query_errors, query_errors
                await expect(page.get_by_text("No data", exact=True)).to_have_count(0)
                await expect(page.get_by_text("Tool result → model dispatch", exact=True)).to_be_visible()
                for legend in ("shared p50", "shared p95", "paired_shared"):
                    await expect(page.get_by_text(legend, exact=True)).to_be_visible()
                for legend in ("separate p50", "separate p95", "paired_separate", "missing_start", "missing_send"):
                    await expect(page.get_by_text(legend, exact=True)).to_have_count(2)


if __name__ == "__main__":
    pytest_bazel.main()
