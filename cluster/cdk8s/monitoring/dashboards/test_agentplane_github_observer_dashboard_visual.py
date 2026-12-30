"""Exercise the GitHub Observer dashboard with webhook bursts and a shadow discrepancy."""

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
_GITHUB = "agentplane_github_observer"
_RECONCILIATION = "agentplane_github_observer_subscription_reconciliation"
_PR_API = "agentplane_github_observer_pr_"
_PR_API_RESOURCES = (
    "access",
    "pull_request",
    "check_run",
    "status",
    "pull_request_review",
    "issue_comment",
    "pull_request_review_comment",
)


def _samples() -> str:
    lines: list[str] = []
    totals: Counter[tuple[str, str]] = Counter()

    def sample(metric: str, value: int, labels: str = "", *, gauge: bool = False, job: str = "github-observer") -> None:
        if not gauge:
            totals[metric, labels] += value
            value = totals[metric, labels]
        lines.append(f'{metric}{{job="agentplane/{job}"{labels}}} {value} {timestamp}')

    def histogram(metric: str, scale: float, labels: str = "") -> None:
        # Move observations from the fast bucket to the slow one as pressure rises.
        for bound, count in [(scale, 98 - pressure), (scale * 5, 100), ("+Inf", 100)]:
            sample(f"{metric}_bucket", count, f'{labels},le="{bound}"')

    def api_wait_histogram(labels: str, pressure: int) -> None:
        fast = max(1, 8 - pressure // 20)
        for bound, count in [("0.25", fast), ("1", 9), ("5", 10), ("+Inf", 10)]:
            sample(f"{_PR_API}api_wait_seconds_bucket", count, f'{labels},le="{bound}"')

    pending = 0
    for timestamp in range(_START - 300, _END + 1, 30):
        i = (timestamp - _START + 300) // 30
        pressure = round(
            30 * math.exp(-(((i - 42) / 8) ** 2)) + 48 * math.exp(-(((i - 97) / 12) ** 2)) + 8 * (1 + math.sin(i / 6))
        )
        for provider, job in (("actions", "actions"), ("github", "github-observer")):
            labels = f',provider="{provider}"'
            prefix = "agentplane_notification_provider_"
            sample(prefix + "watch_ready", int(pressure < 54), labels, gauge=True, job=job)
            sample(prefix + "pending", pressure // 5, labels, gauge=True, job=job)
            sample(prefix + "oldest_pending_seconds", pressure * 3, labels, gauge=True, job=job)
            sample(prefix + "retries_total", pressure // 20, labels, job=job)
            sample(prefix + "disconnects_total", pressure // 50, labels, job=job)
        sample("agentplane_actions_subscription_checkpoint_writes_total", pressure, job="actions")
        for bound, count in (("1", 98 - pressure), ("10", 100), ("+Inf", 100)):
            sample(
                "agentplane_actions_subscription_delivery_lag_seconds_bucket", count, f',le="{bound}"', job="actions"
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
        sample("agentplane_github_observer_database_connections_in_use", min(16, 3 + pressure // 4), gauge=True)
        sample("agentplane_github_observer_database_connections_open", min(16, 8 + pressure // 4), gauge=True)
        sample("agentplane_github_observer_database_connections_limit", 16, gauge=True)
        sample("agentplane_github_observer_database_pool_waits_total", max(0, pressure - 52))
        for operation, scale in [("github.ingest", 0.05), ("github.page_prepare", 0.02), ("github.checkpoint", 0.01)]:
            histogram(f"{_GITHUB}_lock_wait_seconds", scale, f',operation="{operation}",outcome="acquired"')
            histogram(f"{_GITHUB}_lock_hold_seconds", scale / 4, f',operation="{operation}",outcome="committed"')
        for phase, scale in [("wake", 0.01), ("raw_matching", 0.005), ("receipt", 0.002)]:
            histogram(f"{_GITHUB}_phase_seconds", scale, f',phase="{phase}"')
        for resource_index, resource in enumerate(_PR_API_RESOURCES):
            scopes = ("app", "installation") if resource == "access" else ("installation",)
            for scope in scopes:
                labels = f',resource="{resource}",scope="{scope}"'
                weight = 1 if scope == "app" else 2
                sample(
                    f"{_PR_API}api_requests_total",
                    weight * (2 + resource_index % 3 + pressure // 20),
                    f'{labels},outcome="admitted"',
                )
                sample(f"{_PR_API}api_requests_total", weight * (pressure // 35), f'{labels},outcome="local_pacing"')
                sample(
                    f"{_PR_API}api_requests_total",
                    weight * (max(0, pressure - 18) // 18),
                    f'{labels},outcome="github_backoff"',
                )
                limited = int(pressure > 25 and (i + resource_index + (scope == "installation")) % 6 == 0)
                sample(f"{_PR_API}api_rate_limits_total", limited, labels)
            api_wait_histogram(f',resource="{resource}"', pressure)
            sample(
                f"{_PR_API}refresh_outstanding",
                1 + (pressure // 12 + resource_index) % 8,
                f',resource="{resource}"',
                gauge=True,
            )
            sample(
                f"{_PR_API}refresh_oldest_success_seconds",
                120 + resource_index * 45 + pressure * 8,
                f',resource="{resource}"',
                gauge=True,
            )
            without_success = int(resource_index in (2, 5) and 45 <= i % 120 <= 75)
            sample(f"{_PR_API}refresh_without_success", without_success, f',resource="{resource}"', gauge=True)
        sample(f"{_GITHUB}_wake_subscriptions_selected_total", accepted * 8)
        sample(f"{_GITHUB}_wake_subscriptions_rescheduled_total", accepted * 2)
        sample(f"{_GITHUB}_event_shadow_pages_total", accepted // 8, ',candidate="true",matched="true"')
        sample(f"{_GITHUB}_event_shadow_pages_total", accepted // 2, ',candidate="true",matched="false"')
        sample(f"{_GITHUB}_event_shadow_pages_total", accepted * 2, ',candidate="false",matched="false"')
        # One page at the first export, with no further increments.
        sample(f"{_GITHUB}_event_shadow_pages_total", int(i == 0), ',candidate="false",matched="true"')
        sample(f"{_GITHUB}_matches_total", accepted * 2, ',outcome="empty"')
        sample(f"{_GITHUB}_matches_total", accepted // 3, ',outcome="matched"')
        sample(f"{_GITHUB}_branch_observations_total", int(i % 5 == 0), ',webhook="seen"')
        sample(f"{_GITHUB}_branch_observations_total", int(i in (42, 97)), ',webhook="not_seen_at_poll"')
        for resource, pr_state in (("pull_request", "open"), ("issue_comment", "closed")):
            labels = f',resource="{resource}",pr_state="{pr_state}"'
            sample(f"{_GITHUB}_repair_observations_total", 3, f'{labels},outcome="unchanged"')
            sample(
                f"{_GITHUB}_repair_observations_total", int(i % 7 == 0), f'{labels},outcome="changed_not_seen_at_poll"'
            )
        histogram(f"{_GITHUB}_repair_change_age_seconds", 300.0, ',resource="issue_comment",pr_state="closed"')
        for reason, delivered in (("wake", 2), ("repair", 1), ("budget_deferral", 0)):
            labels = f',reason="{reason}"'
            sample(f"{_GITHUB}_passes_total", delivered, f'{labels},outcome="delivered"')
            sample(f"{_GITHUB}_passes_total", 1 + pressure // 10, f'{labels},outcome="empty"')
        for clock in ("received", "provider_update"):
            histogram(f"{_GITHUB}_delivery_latency_seconds", 1.0, f',family="pull_request",clock="{clock}"')
        sample(f"{_PR_API}api_budget_lag_seconds", pressure, gauge=True)
        for pr_state, live in (("open", 5), ("merged", 70), ("closed", 10)):
            labels = f',provider="github",subject_kind="pull_request",pr_state="{pr_state}"'
            sample("agentplane_github_observer_subscriptions", live, labels, gauge=True)
        sample("agentplane_github_observer_expired_subscriptions", 760, ',provider="github"', gauge=True)
        sample(f"{_RECONCILIATION}_completed", accepted * 2, ',outcome="success"')
        sample(f"{_RECONCILIATION}_completed", pressure // 3, ',outcome="deferred"')
        histogram(f"{_RECONCILIATION}_start_delay", 0.25)
        histogram(f"{_RECONCILIATION}_duration", 0.05)
        histogram("agentplane_github_observer_worker_oldest_overdue_seconds", 0.5)
        sample("agentplane_github_observer_mailbox_append_rpc_total", accepted // 8, ',code="ok"')
        closed = 12 if 32 <= i < 86 else 0
        other = 2 if 76 <= i < 105 else 0
        sample("agentplane_github_observer_mailbox_append_rpc_total", closed + other, ',code="failed_precondition"')
        for reason, source, count in [("session_closed", "github", closed), ("other", "actions", other)]:
            labels = f',reason="{reason}"'
            sample("agentplane_github_observer_mailbox_retries_total", count, f'{labels},provider="{source}"')
            for replica in ("a", "b"):
                gauges = f'{labels},instance="{replica}"'
                sample("agentplane_github_observer_mailbox_retry_subscriptions", count * 2, gauges, gauge=True)
    return "\n".join([*lines, "# EOF", ""])


@pytest.mark.asyncio
async def test_github_observer_dashboard_visual(tmp_path: Path, test_outputs: BoundTestOutputs) -> None:
    async with prometheus_dashboard(
        tmp_path, test_outputs, title="Agentplane GitHub Observer", samples=_samples(), start=_START, end=_END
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
            "actions · other",
            "Pending receipts",
            "Queue head age",
            "Enqueued",
            "Applied",
            "Failed attempts",
            "p50",
            "p95",
            "p99",
            "Action replay and delivery",
            "Over 1 s",
            "Over 10 s",
            "Over 30 s",
            "access · app",
            "pull_request · installation",
        ):
            await expect(page.get_by_text(legend, exact=True)).to_be_visible()
        for title in (
            "Pull request API · Admitted requests · App",
            "Pull request API · Admitted requests · Installation",
            "Pull request API · Local pacing deferrals · App",
            "Pull request API · Local pacing deferrals · Installation",
            "Pull request API · GitHub backoff deferrals · App",
            "Pull request API · GitHub backoff deferrals · Installation",
            "Pull request API budget wait · p50",
            "Pull request API budget wait · p95",
            "Pull request API budget wait · p99",
            "Pull request refresh work outstanding",
            "Age of oldest successful pull request refresh",
            "Pull request refreshes without a success",
        ):
            await expect(page.get_by_text(title, exact=True)).to_be_visible()
        await expect(page.get_by_text("pull_request · app", exact=True)).to_have_count(0)
        app_decisions = page.get_by_test_id("data-testid Panel header Pull request API · Admitted requests · App")
        await expect(app_decisions.get_by_role("button", name="access", exact=True)).to_be_visible()
        installation_decisions = page.get_by_test_id(
            "data-testid Panel header Pull request API · Admitted requests · Installation"
        )
        await expect(
            installation_decisions.get_by_role("button", name="pull_request_review_comment", exact=True)
        ).to_be_visible()
        mailbox_retry = page.get_by_test_id("data-testid Panel header Subscriptions awaiting mailbox retry")
        for reason in ("session_closed", "other"):
            await expect(mailbox_retry.get_by_role("button", name=reason, exact=True)).to_be_visible()
        refresh_work = page.get_by_test_id("data-testid Panel header Pull request refresh work outstanding")
        await expect(refresh_work.get_by_role("button", name="pull_request_review_comment", exact=True)).to_be_visible()
        for legend in ("Predicted wake", "No predicted wake"):
            await expect(page.get_by_text(legend, exact=True)).to_have_count(2)


if __name__ == "__main__":
    pytest_bazel.main()
