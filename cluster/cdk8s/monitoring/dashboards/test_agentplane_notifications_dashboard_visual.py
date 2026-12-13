"""Exercise the Notifications dashboard with webhook bursts and a shadow discrepancy."""

from __future__ import annotations

import math
from collections import Counter
from pathlib import Path

import pytest
import pytest_bazel
from playwright.async_api import expect

from devinfra.testing.output_writer import BoundTestOutputs
from grafana.visual_tests.visual_browser import capture_dashboard, prometheus_dashboard
from testing.frontend_visual.context import FROZEN_NOW_MS

_END = FROZEN_NOW_MS // 1000
_START = _END - 3600
_GITHUB = "agentplane_notifications_github"
_RECONCILIATION = "notification_github_subscription_reconciliation"


def _samples() -> str:
    lines: list[str] = []
    totals: Counter[tuple[str, str]] = Counter()

    def sample(metric: str, value: int, labels: str = "", *, gauge: bool = False) -> None:
        if not gauge:
            totals[metric, labels] += value
            value = totals[metric, labels]
        lines.append(f'{metric}{{job="agentplane/notifications"{labels}}} {value} {timestamp}')

    def histogram(metric: str, scale: float, labels: str = "") -> None:
        # Move observations from the fast bucket to the slow one as pressure rises.
        for bound, count in [(scale, 98 - pressure), (scale * 5, 100), ("+Inf", 100)]:
            sample(f"{metric}_bucket", count, f'{labels},le="{bound}"')

    pending = 0
    for timestamp in range(_START - 300, _END + 1, 30):
        i = (timestamp - _START + 300) // 30
        pressure = round(
            30 * math.exp(-(((i - 42) / 8) ** 2)) + 48 * math.exp(-(((i - 97) / 12) ** 2)) + 8 * (1 + math.sin(i / 6))
        )
        accepted = 30 + pressure * 3
        timeout = max(0, pressure - 20) // 3
        overflow = max(0, pressure - 40) // 2
        sample(f"{_GITHUB}_webhook_attempts_total", accepted + timeout + overflow + 2)
        sample(f"{_GITHUB}_webhook_accepted_total", accepted, ',outcome="new"')
        sample(f"{_GITHUB}_webhook_accepted_total", 2, ',outcome="duplicate"')
        sample(f"{_GITHUB}_webhook_failures_total", timeout, ',reason="admission_timeout"')
        sample(f"{_GITHUB}_webhook_failures_total", overflow, ',reason="ingress_busy"')
        sample(f"{_GITHUB}_webhook_active", min(8, 1 + pressure // 4), gauge=True)
        sample(f"{_GITHUB}_webhook_waiting", min(16, max(0, pressure - 28)), gauge=True)
        # A blocked queue head stalls publication for three minutes before the workers catch up.
        stalled = 90 <= i < 96
        applied = 0 if stalled else min(pending + accepted, accepted + 100)
        # After the stall, old receipts finish first. Charge their delay when they are published.
        delayed = min(pending, applied)
        fresh = applied - delayed
        slow = min(fresh, pressure // 3)
        publication = f"{_GITHUB}_receipt_queue_publication_seconds"
        sample(f"{publication}_count", applied)
        for bound, count in [
            ("0.1", fresh // 2),
            ("1.0", fresh - slow),
            ("10.0", fresh),
            ("30.0", fresh + delayed // 4),
            ("120.0", fresh + delayed // 2),
            ("300.0", applied),
            ("+Inf", applied),
        ]:
            sample(f"{publication}_bucket", count, f',le="{bound}"')
        pending += accepted - applied
        sample(f"{_GITHUB}_receipt_queue_enqueued_total", accepted)
        sample(f"{_GITHUB}_receipt_queue_applied_total", applied)
        sample(f"{_GITHUB}_receipt_queue_failures_total", 6 if stalled else 0)
        for replica in ("a", "b"):
            instance = f',instance="{replica}"'
            sample(f"{_GITHUB}_receipt_queue_depth", pending, instance, gauge=True)
            sample(f"{_GITHUB}_receipt_queue_oldest_seconds", round(30 * pending / accepted), instance, gauge=True)
        sample("agentplane_notifications_database_connections_in_use", min(16, 3 + pressure // 4), gauge=True)
        sample("agentplane_notifications_database_connections_open", min(16, 8 + pressure // 4), gauge=True)
        sample("agentplane_notifications_database_connections_limit", 16, gauge=True)
        sample("agentplane_notifications_database_pool_waits_total", max(0, pressure - 52))
        for operation, scale in [("github.ingest", 0.05), ("github.page_prepare", 0.02), ("github.checkpoint", 0.01)]:
            histogram(f"{_GITHUB}_lock_wait_seconds", scale, f',operation="{operation}",outcome="acquired"')
            histogram(f"{_GITHUB}_lock_hold_seconds", scale / 4, f',operation="{operation}",outcome="committed"')
        for phase, scale in [("wake", 0.01), ("raw_matching", 0.005), ("receipt", 0.002)]:
            histogram(f"{_GITHUB}_phase_seconds", scale, f',phase="{phase}"')
        sample(f"{_GITHUB}_wake_subscriptions_selected_total", accepted * 8)
        sample(f"{_GITHUB}_wake_subscriptions_rescheduled_total", accepted * 2)
        sample(f"{_GITHUB}_shadow_pages_total", accepted // 8, ',candidate="true",matched="true"')
        sample(f"{_GITHUB}_shadow_pages_total", accepted // 2, ',candidate="true",matched="false"')
        sample(f"{_GITHUB}_shadow_pages_total", accepted * 2, ',candidate="false",matched="false"')
        # One page at the first export, with no further increments.
        sample(f"{_GITHUB}_shadow_pages_total", int(i == 0), ',candidate="false",matched="true"')
        sample(f"{_GITHUB}_matches_total", accepted * 2, ',outcome="empty"')
        sample(f"{_GITHUB}_matches_total", accepted // 3, ',outcome="matched"')
        sample(f"{_GITHUB}_branch_observations_total", int(i % 5 == 0), ',webhook="seen"')
        sample(f"{_GITHUB}_branch_observations_total", int(i in (42, 97)), ',webhook="not_seen_at_poll"')
        sample(f"{_RECONCILIATION}_completed", accepted * 2, ',outcome="success"')
        sample(f"{_RECONCILIATION}_completed", pressure // 3, ',outcome="deferred"')
        histogram(f"{_RECONCILIATION}_start_delay", 0.25)
        histogram(f"{_RECONCILIATION}_duration", 0.05)
        histogram("agentplane_notifications_worker_oldest_overdue_seconds", 0.5)
        sample("agentplane_notifications_mailbox_append_rpc_total", accepted // 8, ',code="ok"')
        closed = 12 if 32 <= i < 86 else 0
        missing = 2 if 76 <= i < 105 else 0
        sample("agentplane_notifications_mailbox_append_rpc_total", closed + missing, ',code="failed_precondition"')
        for reason, source, count in [("session_closed", "github", closed), ("no_mailbox", "actions", missing)]:
            labels = f',reason="{reason}"'
            sample("agentplane_notifications_mailbox_retries_total", count, f'{labels},provider="{source}"')
            for replica in ("a", "b"):
                gauges = f'{labels},instance="{replica}"'
                sample("agentplane_notifications_mailbox_retry_subscriptions", count * 2, gauges, gauge=True)
                sample("agentplane_notifications_mailbox_retry_sessions", count, gauges, gauge=True)
    return "\n".join([*lines, "# EOF", ""])


@pytest.mark.asyncio
async def test_notifications_dashboard_visual(tmp_path: Path, test_outputs: BoundTestOutputs) -> None:
    async with prometheus_dashboard(
        tmp_path, test_outputs, title="Agentplane GitHub notifications", samples=_samples(), start=_START, end=_END
    ) as (view, url):
        page = view.page
        await page.goto(url, wait_until="domcontentloaded")
        discrepancy = page.get_by_role("region", name="Unpredicted nonempty pages", exact=True)
        await expect(discrepancy.get_by_text("1", exact=True)).to_be_visible()
        await capture_dashboard(view)
        await expect(page.get_by_text("No data", exact=True)).to_have_count(0)
        for legend in (
            "ingress_busy",
            "admission_timeout",
            "Deadlines advanced",
            "not_seen_at_poll",
            "failed_precondition",
            "github · session_closed",
            "actions · no_mailbox",
            "Subscriptions · session_closed",
            "Sessions · no_mailbox",
            "Pending receipts",
            "Queue head age",
            "Enqueued",
            "Applied",
            "Failed attempts",
            "p50",
            "p95",
            "p99",
            "Over 1 s",
            "Over 10 s",
            "Over 30 s",
        ):
            await expect(page.get_by_text(legend, exact=True)).to_be_visible()
        for legend in ("Predicted wake", "No predicted wake"):
            await expect(page.get_by_text(legend, exact=True)).to_have_count(2)


if __name__ == "__main__":
    pytest_bazel.main()
