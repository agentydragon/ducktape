"""Render Code Mode panels against fixture metrics with the staging labels."""

from pathlib import Path

import pytest
import pytest_bazel
from playwright.async_api import expect

from cluster.cdk8s.monitoring.dashboards.agentplane_metrics import END, START, Samples
from devinfra.testing.output_writer import BoundTestOutputs
from grafana.visual_tests.visual_browser import capture_dashboard, prometheus_dashboard


def _samples() -> str:
    samples = Samples()
    supervisor = 'job="agentplane/code-mode-supervisor"'
    sampler = 'job="agentplane/central-sampler"'
    for name, number in (
        ("pending_cells", 8),
        ("oldest_pending_cell_seconds", 4),
        ("supervisor_active_cells", 3),
        ("supervisor_cell_limit", 6),
        ("queue_snapshot_up", 1),
        ("supervisor_draining", 0),
    ):
        samples.constant(f"code_mode_{name}", supervisor, number)
    for trigger, count in (("notification", 12), ("rescan", 2), ("slot_freed", 4)):
        samples.series("code_mode_cells_claimed_total", f'{supervisor},trigger="{trigger}"', count, counter=True)
    for job, stage in ((sampler, "dispatch"), (supervisor, "result")):
        for trigger, count in (("notify", 10), ("rescan", 2)):
            samples.series(
                "code_mode_call_discoveries_total", f'{job},stage="{stage}",trigger="{trigger}"', count, counter=True
            )
    for job, operation, outcome in (
        (supervisor, "code_mode.claim", "40P01"),
        (sampler, "sampler.code_mode_observe", "40001"),
    ):
        labels = f'{job},operation="{operation}",outcome="{outcome}"'
        samples.series("code_mode_transactions_total", labels, 4, counter=True)
        for bucket, count in (("0.1", 2), ("0.5", 4), ("+Inf", 4)):
            samples.series(
                "code_mode_transaction_duration_seconds_bucket", f'{labels},le="{bucket}"', count, counter=True
            )
    for metric, outcomes in (
        ("cell_claim_duration", ("succeeded", "worker_lost")),
        ("worker_launch_duration", ("ready", "early_exit")),
    ):
        for outcome in outcomes:
            labels = f'{supervisor},outcome="{outcome}"'
            if metric == "cell_claim_duration":
                samples.series("code_mode_cells_finished_total", labels, 6, counter=True)
            for bucket, count in (("0.1", 3), ("1", 6), ("+Inf", 6)):
                samples.series(f"code_mode_{metric}_seconds_bucket", f'{labels},le="{bucket}"', count, counter=True)
    for reason in ("memory", "runtime"):
        labels = f'{supervisor},outcome="limit",limit_reason="{reason}"'
        samples.series("code_mode_cells_finished_total", labels, 3, counter=True)
        for bucket, count in (("0.1", 1), ("1", 3), ("+Inf", 3)):
            samples.series(
                "code_mode_cell_claim_duration_seconds_bucket", f'{labels},le="{bucket}"', count, counter=True
            )
    samples.series("code_mode_worker_exits_total", f'{supervisor},reason="exited"', 6, counter=True)
    for labels, count in (
        (f'{supervisor},operation="store",outcome="ok"', 40),
        (f'{sampler},operation="notify",outcome="ok"', 28),
        (f'{supervisor},operation="load",outcome="no_saved_value"', 12),
        (f'{supervisor},operation="load",outcome="failed"', 4),
        (f'{supervisor},operation="tool_call",outcome="missing"', 2),
        (f'{supervisor},operation="store",outcome="limit",limit_reason="saved_value"', 7),
        (f'{supervisor},operation="tool_call",outcome="limit",limit_reason="call_result_bytes"', 5),
        (f'{sampler},operation="notify",outcome="limit",limit_reason="call_result_bytes"', 3),
    ):
        samples.series("code_mode_callbacks_total", labels, count, counter=True)
    for bucket, count in (("16777216", 2), ("33554432", 5), ("+Inf", 6)):
        samples.series(
            "code_mode_worker_sampled_peak_pss_bytes_bucket", f'{supervisor},le="{bucket}"', count, counter=True
        )
    for metric, labels, amount in (
        ("callback_bytes_total", f'{supervisor},operation="store"', 4096),
        ("output_backpressure_total", supervisor, 3),
        ("cells_recovered_total", sampler, 4),
        ("calls_abandoned_total", sampler, 2),
        ("expired_waits_total", sampler, 1),
        ("evicted_results_total", f'{sampler},reason="age"', 6),
        ("evicted_payload_bytes_total", f'{sampler},reason="byte_cap"', 65536),
    ):
        samples.series(f"code_mode_{metric}", labels, amount, counter=True)
    for metric, labels in (
        ("queue_wait_seconds", supervisor),
        ("callback_duration_seconds", f'{sampler},operation="notify"'),
        ("saved_value_budget_fraction", f'{supervisor},budget="bytes"'),
    ):
        for bucket, count in (("0.1", 2), ("1", 5), ("+Inf", 6)):
            samples.series(f"code_mode_{metric}_bucket", f'{labels},le="{bucket}"', count, counter=True)
    return samples.render()


@pytest.mark.asyncio
async def test_code_mode_dashboard_visual(tmp_path: Path, test_outputs: BoundTestOutputs) -> None:
    async with prometheus_dashboard(
        tmp_path, test_outputs, title="Agentplane • Code Mode", samples=_samples(), start=START, end=END
    ) as (view, url):
        page = view.page
        await page.goto(url, wait_until="domcontentloaded")
        await capture_dashboard(view)
        await expect(page.get_by_text("No data", exact=True)).to_have_count(0)
        for title, legend in (
            ("Transaction failures", "code_mode.claim · 40P01"),
            ("Cells by outcome", "worker_lost"),
            ("Cells by outcome", "limit · memory"),
            ("Cell claim duration · p95", "limit · runtime"),
            ("Claims by scan trigger", "rescan"),
            ("Tool calls by scan trigger", "dispatch · notify"),
            ("Tool calls by scan trigger", "result · rescan"),
            ("Callbacks by outcome", "load · failed"),
            ("Callbacks by outcome", "tool_call · missing"),
            ("Callbacks by outcome", "store · limit · saved_value"),
            ("Callbacks by outcome", "tool_call · limit · call_result_bytes"),
            ("Callbacks by outcome", "notify · limit · call_result_bytes"),
        ):
            await expect(
                page.get_by_role("region", name=title, exact=True).get_by_text(legend, exact=True)
            ).to_be_visible()
        callbacks = page.get_by_role("region", name="Callbacks by outcome", exact=True)
        for legend in ("store · ok", "notify · ok", "load · no_saved_value"):
            await expect(callbacks.get_by_text(legend, exact=True)).to_have_count(0)


if __name__ == "__main__":
    pytest_bazel.main()
