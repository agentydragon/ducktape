"""Render the real Agentplane dashboard against synthetic Prometheus metrics."""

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
_SHARED_PHASES = ("ready_to_result", "result_to_dispatch", "dispatch_to_commit", "commit_to_request")
_SEND_PHASES = ("begin_and_name", "owner_lock", "session_lock", "encode", "flush", "commit")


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
                "sampler_history_export_pending_sessions",
                "sampler_history_export_pending_entries",
                "cnpg_backends_total",
                "kube_pod_container_status_restarts_total",
            }:
                value = round(value)
            lines.append(f"{metric}{{{labels}}} {value} {timestamp}")

    # The new instance reports pool stats even before its first turn initializes the pending gauge.
    active = "a1234567-1234-1234-1234-123456789abc"
    idle = "b1234567-1234-1234-1234-123456789abc"
    lines.extend(
        f'target_info{{{job},instance="{instance}"}} 1 {timestamp}'
        for instance in (active, idle)
        for timestamp in range(_START - 300, _END + 1, 30)
    )
    series("sampler_pending_provider_events", f'{job},instance="{active}"', 12)
    for instance, used, limit, waits in [(active, 12, 32, 5), (idle, 0, 88, 0)]:
        labels = f'{job},instance="{instance}"'
        series("sampler_database_connections_open", labels, used + 4)
        series("sampler_database_connections_in_use", labels, used)
        lines.extend(
            f"sampler_database_connections_limit{{{labels}}} {limit} {timestamp}"
            for timestamp in range(_START - 300, _END + 1, 30)
        )
        series("sampler_database_pool_waits_total", labels, waits, counter=True)
        series("sampler_database_pool_wait_seconds_total", labels, waits * 0.01, counter=True)
    for phase, scale in [("begin", 0.01), ("name", 0.005)]:
        labels = f'{job},instance="{active}",phase="{phase}"'
        metric = "sampler_database_transaction_phase_seconds"
        series(f"{metric}_count", labels, 10, counter=True)
        series(f"{metric}_sum", labels, scale * 6, counter=True)
        for bucket, count in [(scale / 2, 5), (scale, 10), ("+Inf", 10)]:
            series(f"{metric}_bucket", f'{labels},le="{bucket}"', count, counter=True)
    series("sampler_oldest_unpersisted_event_age_seconds", job, 2)
    for stage, rate in [("received", 90), ("parsed", 75), ("persisted", 60)]:
        series("sampler_provider_events_total", f'{job},stage="{stage}"', rate, counter=True)
    for source, outcome, count in [
        ("empty", "reload", 3),
        ("settlement", "reuse", 20),
        ("steering", "reuse", 5),
        ("notification", "reuse", 2),
    ]:
        series(
            "sampler_turn_checkpoint_lookups_total", f'{job},source="{source}",outcome="{outcome}"', count, counter=True
        )
    series("sampler_terminal_wire_reads_count", job, 10, counter=True)
    series("sampler_terminal_wire_reads_bucket", f'{job},le="1"', 6, counter=True)
    for metric, extra, scale in [
        ("terminal_first_read_to_commit", "", 0.25),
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
    for operation, scale in [("execute", 0.3), ("wait", 0.2), ("other", 0.1)]:
        labels = f'{job},operation="{operation}"'
        for phase, weight in zip(_SEND_PHASES, [1, 3, 2, 4, 5, 6], strict=True):
            values = f'{labels},phase="{phase}"'
            series("sampler_javascript_send_phase_seconds_sum", values, scale * weight, counter=True)
            series("sampler_javascript_send_phase_seconds_count", values, 21, counter=True)
        for outcome, total in [("ok", 21), ("error", 2)]:
            for bucket, count in [(scale, total // 2), (2 * scale, total), ("+Inf", total)]:
                series(
                    "sampler_javascript_send_journal_seconds_bucket",
                    f'{labels},outcome="{outcome}",le="{bucket}"',
                    count,
                    counter=True,
                )
    for direction, scale in [("model_to_cell", 1), ("cell_to_model", 2)]:
        labels = f'{job},direction="{direction}"'
        shared = 20 * scale
        for path, total in [("separate", 12), ("shared", shared)]:
            series("sampler_handoff_to_request_seconds_count", f'{labels},commit_path="{path}"', total, counter=True)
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
        # Include shared sends from replicas that have yet to start reporting phases.
        measured = shared - 2 * scale
        durations = (0.07, 0.14, 0.05, 0.09)
        series(
            "sampler_handoff_to_request_seconds_sum",
            f'{labels},commit_path="shared"',
            sum(durations) * scale * shared,
            counter=True,
        )
        for phase, seconds in zip(_SHARED_PHASES, durations, strict=True):
            values = f'{labels},phase="{phase}"'
            series("sampler_shared_handoff_phase_seconds_sum", values, seconds * scale * measured, counter=True)
            series("sampler_shared_handoff_phase_seconds_count", values, measured, counter=True)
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
    # Eight of twelve renders reuse some rows, including two that outgrow the cache.
    # They reuse 75% of all rows, a different fraction from the render hit rate.
    for source, count in [("working_set", 90), ("database", 30)]:
        series("sampler_provider_render_cache_rows_total", f'{job},source="{source}"', count, counter=True)
    for reuse, result, count in [
        ("cold", "retained", 3),
        ("miss", "retained", 1),
        ("hit", "retained", 6),
        ("hit", "oversized", 2),
    ]:
        series(
            "sampler_provider_render_cache_renders_total",
            f'{job},reuse="{reuse}",result="{result}"',
            count,
            counter=True,
        )
    for service, amount in [("central-sampler", 2), ("actions", 1)]:
        container = f'{ns},container="{service}"'
        series("kube_deployment_status_replicas_available", f'{ns},deployment="{service}"', amount)
        series("kube_pod_container_status_restarts_total", container, 0.1 * amount, counter=True)
        series("container_cpu_usage_seconds_total", container + ',cpu="total"', amount * 5, counter=True)
        series("container_memory_working_set_bytes", container, amount * 2**28)
    series("cnpg_backends_total", ns + ',datname="central_sampler",state="active"', 10)
    for datname, scale in [("central_sampler", 12), ("actions", 4)]:
        labels = f'{ns},datname="{datname}",pod="postgres-1"'
        series("cnpg_sampler_wal_bytes_total", labels, scale * 1000, counter=True)
        series("cnpg_sampler_wal_records_total", labels, scale * 20, counter=True)
        series("cnpg_sampler_wal_fpi_total", labels, scale, counter=True)
    series("cnpg_sampler_wal_cluster_bytes_total", ns + ',pod="postgres-1"', 20_000, counter=True)
    series("cnpg_sampler_wal_cluster_fpi_total", ns + ',pod="postgres-1"', 20, counter=True)
    series("cnpg_pg_stat_archiver_archived_count", ns + ',pod="postgres-1"', 5, counter=True)
    series("cnpg_pg_stat_archiver_failed_count", ns + ',pod="postgres-1"', 0.1, counter=True)
    backup_bucket = 'namespace="seaweedfs",bucket="agentplane-staging-db-backups"'
    series("SeaweedFS_s3_bucket_size_bytes", backup_bucket, 8 * 2**30)
    series("SeaweedFS_s3_bucket_physical_size_bytes", backup_bucket, 7 * 2**30)
    series("sampler_history_export_pending_sessions", job, 3)
    series("sampler_history_export_pending_entries", job, 27)
    return "\n".join([*lines, "# EOF", ""])


@pytest.mark.asyncio
async def test_agentplane_dashboard_visual(tmp_path: Path, test_outputs: BoundTestOutputs) -> None:
    async with prometheus_dashboard(
        tmp_path, test_outputs, title="Agentplane Grafana dashboard", samples=_samples(), start=_START, end=_END
    ) as (view, url):
        page = view.page
        await page.goto(url, wait_until="domcontentloaded")
        await expect(page.get_by_text("Completion lag", exact=True)).to_be_visible()
        exporters = page.get_by_role("region", name="Sampler exporters", exact=True)
        await expect(exporters.get_by_text("2", exact=True)).to_be_visible()
        await capture_dashboard(view)
        await expect(page.get_by_text("No data", exact=True)).to_have_count(0)
        await expect(page.get_by_text("Tool result → model dispatch", exact=True)).to_be_visible()
        for legend in ("empty · reload", "settlement · reuse", "steering · reuse", "notification · reuse"):
            await expect(page.get_by_text(legend, exact=True)).to_be_visible()
        for legend in ("Completions", "Single read"):
            await expect(page.get_by_text(legend, exact=True)).to_be_visible()
        for title in (
            "PostgreSQL WAL · cluster and database attribution",
            "WAL bytes per full-page image · indicator",
            "Full-page images · cluster and statement activity",
            "Archived WAL · raw 16 MiB equivalents",
            "WAL archive failures · 15 min",
            "Agentplane database backup bucket size",
            "Agentplane backup bucket · net logical size change",
            "History export backlog · Sessions",
            "History export backlog · entries",
        ):
            await expect(page.get_by_role("region", name=title, exact=True)).to_be_visible()
        for title, wal_legends in [
            (
                "PostgreSQL WAL · cluster and database attribution",
                ("central_sampler · statements", "actions · statements", "Cluster total"),
            ),
            (
                "WAL bytes per full-page image · indicator",
                ("central_sampler · statements", "actions · statements", "Cluster total"),
            ),
            (
                "Full-page images · cluster and statement activity",
                ("central_sampler · statements", "actions · statements", "Cluster total"),
            ),
        ]:
            panel = page.get_by_role("region", name=title, exact=True)
            for legend in wal_legends:
                await expect(panel.get_by_text(legend, exact=True)).to_be_visible()
        latency = page.get_by_role("region", name="Completion · first read to commit", exact=True)
        for legend in ("Median", "p95"):
            await expect(latency.get_by_text(legend, exact=True)).to_be_visible()
        for operation in ("execute", "wait", "other"):
            title = f"JavaScript SEND · {operation} · mean time per phase"
            panel = page.get_by_role("region", name=title, exact=True)
            for phase in _SEND_PHASES:
                await expect(panel.get_by_text(phase, exact=True)).to_be_visible()
            for outcome in ("ok", "error"):
                for quantile in ("p50", "p95"):
                    await expect(page.get_by_text(f"{operation} {outcome} {quantile}", exact=True)).to_be_visible()
        for direction in ("Model → tool", "Tool → model"):
            phases = page.get_by_role("region", name=f"{direction} · shared commit · mean time per phase", exact=True)
            for phase in ("Shared mean", *_SHARED_PHASES):
                await expect(phases.get_by_text(phase, exact=True)).to_be_visible()
            coverage = page.get_by_role("region", name=f"{direction} · shared commit coverage · 5 min", exact=True)
            for legend in ("Shared sends", "Without phases"):
                await expect(coverage.get_by_text(legend, exact=True)).to_be_visible()
        for statistic in ("mean", "p95"):
            panel = page.get_by_role("region", name=f"Evidence transaction setup · {statistic}", exact=True)
            for phase in ("begin", "name"):
                await expect(panel.get_by_text(f"a1234567 · {phase}", exact=True)).to_be_visible()
            await expect(panel.get_by_text("b1234567", exact=False)).to_have_count(0)
        connections = page.get_by_role("region", name="Database pool connections", exact=True)
        for replica in ("a1234567", "b1234567"):
            for state in ("open", "in use"):
                await expect(connections.get_by_text(f"{replica} · {state}", exact=True)).to_be_visible()
            for title in (
                "Database pool utilization",
                "Database pool waits · 5 min",
                "Database pool wait time · 5 min",
            ):
                panel = page.get_by_role("region", name=title, exact=True)
                await expect(panel.get_by_text(replica, exact=True)).to_be_visible()
        for title, legends in [
            ("Provider content rows · 5 min", ("working_set", "database")),
            ("Provider content · fraction of rows reused", ("Rows reused",)),
            ("Provider renders · cache reuse · 5 min", ("cold", "miss", "hit")),
            ("Provider renders · cache retention · 5 min", ("retained", "oversized")),
        ]:
            panel = page.get_by_role("region", name=title, exact=True)
            for legend in legends:
                await expect(panel.get_by_text(legend, exact=True)).to_be_visible()
        for legend in (
            "shared p50",
            "shared p95",
            "paired_shared",
            "separate p50",
            "separate p95",
            "paired_separate",
            "missing_start",
            "missing_send",
        ):
            await expect(page.get_by_text(legend, exact=True)).to_have_count(2)


if __name__ == "__main__":
    pytest_bazel.main()
