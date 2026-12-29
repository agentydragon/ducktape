"""Render an Agentplane dashboard against synthetic Prometheus metrics."""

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
_EVICTED = "evicted_writer()"
_COMBINED = "combined_write_a + combined_write_b"
# Each section's series as (database, tables label, WAL scale).
_SECTIONS = (
    ("GitHub Observer", (("notifications", _COMBINED, 5), ("notifications", "single_write", 3))),
    ("Sampler", (("central_sampler", _COMBINED, 6), ("central_sampler", "single_write", 3))),
    ("History", (("sandbox_service", _COMBINED, 7), ("sandbox_service", "single_write", 3))),
    ("Other databases", (("egress", "single_write", 4), ("session_dispatcher", _COMBINED, 2))),
)


def _samples() -> str:
    ns = 'namespace="agentplane-staging"'
    lines: list[str] = []

    def series(metric: str, labels: str, base: float, *, counter: bool = False) -> None:
        for i, timestamp in enumerate(range(_START - 300, _END + 1, 30)):
            wave = math.sin(i / 10 + base)
            value = base * (i + 5 * wave + 5 if counter else 1 + wave / 3)
            if metric.startswith("kube_deployment_"):
                value = base
            lines.append(f"{metric}{{{labels}}} {value} {timestamp}")

    for _, tables in _SECTIONS:
        for datname, table, scale in [*tables, *((datname, "other", 1) for datname, _, _ in tables)]:
            labels = f'{ns},datname="{datname}",pod="postgres-1",tables="{table}"'
            series("cnpg_sampler_wal_table_bytes_total", labels, scale * 1000, counter=True)
            series("cnpg_sampler_wal_table_fpi_total", labels, scale, counter=True)
            series("cnpg_sampler_wal_table_calls_total", labels, 4 + scale, counter=True)
            series("cnpg_sampler_wal_table_rows_total", labels, 0 if table == "other" else scale * 3, counter=True)
    # The only two samples for this series straddle an eviction. Plain rate() would show a spike.
    labels = f'{ns},pod="postgres-1"'
    for timestamp, value in [(_START + 1200, 900_000), (_START + 1230, 800_000)]:
        lines.append(
            f'cnpg_sampler_wal_table_bytes_total{{{labels},datname="central_sampler",tables="{_EVICTED}"}} {value} {timestamp}'
        )
    for i, timestamp in enumerate(range(_START - 300, _END + 1, 30)):
        lines.append(f"cnpg_sampler_wal_statements_deallocations_total{{{labels}}} {i // 45} {timestamp}")
        lines.append(
            f"cnpg_sampler_wal_statements_reset_timestamp_seconds{{{labels}}} {_START if i < 80 else _START + 2100} {timestamp}"
        )
    for operation, scale in [("github.ingest", 50), ("subscription.source_status", 100)]:
        series(
            "agentplane_github_observer_transactions_total",
            f'job="agentplane/github-observer",operation="{operation}",outcome="committed"',
            scale,
            counter=True,
        )
    for datname, scale in [("central_sampler", 10), ("actions", 4), ("notifications", 9), ("sandbox_service", 11)]:
        labels = f'{ns},datname="{datname}",pod="postgres-1"'
        series("cnpg_backends_total", labels + ',state="active"', scale)
        series("cnpg_sampler_wal_bytes_total", labels, scale * 1000, counter=True)
        series("cnpg_sampler_wal_records_total", labels, scale * 20, counter=True)
        series("cnpg_sampler_wal_fpi_total", labels, scale, counter=True)
    series("cnpg_sampler_wal_cluster_bytes_total", ns + ',pod="postgres-1"', 70_000, counter=True)
    series("cnpg_sampler_wal_cluster_fpi_total", ns + ',pod="postgres-1"', 70, counter=True)
    series("cnpg_pg_stat_archiver_archived_count", ns + ',pod="postgres-1"', 5, counter=True)
    series("cnpg_pg_stat_archiver_failed_count", ns + ',pod="postgres-1"', 0.1, counter=True)
    backup_bucket = 'namespace="seaweedfs",bucket="agentplane-staging-db-backups"'
    series("SeaweedFS_s3_bucket_size_bytes", backup_bucket, 8 * 2**30)
    series("SeaweedFS_s3_bucket_physical_size_bytes", backup_bucket, 7 * 2**30)
    return "\n".join([*lines, "# EOF", ""])


@pytest.mark.asyncio
async def test_postgres_dashboard_visual(tmp_path: Path, test_outputs: BoundTestOutputs) -> None:
    async with prometheus_dashboard(
        tmp_path, test_outputs, title="Agentplane • PostgreSQL", samples=_samples(), start=_START, end=_END
    ) as (view, url):
        page = view.page
        await page.goto(url, wait_until="domcontentloaded")
        await expect(page.get_by_text("Attributed statements", exact=True).first).to_be_visible()
        await capture_dashboard(view)
        await expect(page.get_by_text("No data", exact=True)).to_have_count(0)
        for section, tables in _SECTIONS:
            for metric in (
                "WAL by table",
                "full-page images by table",
                "WAL per statement call",
                "WAL per reported row",
            ):
                panel = page.get_by_role("region", name=f"{section} · {metric}", exact=True)
                for datname, table, _ in tables:
                    # The other-databases panels name each series' database too.
                    prefix = f"{datname} · " if section == "Other databases" else ""
                    await expect(panel.get_by_text(prefix + table, exact=True)).to_be_visible()
                    # Other reports no rows, so it has no WAL per row.
                    await expect(panel.get_by_text(prefix + "other", exact=True)).to_have_count(
                        0 if metric == "WAL per reported row" else 1
                    )
                await expect(panel.get_by_text(_EVICTED, exact=True)).to_have_count(0)
        for legend in (
            "Eviction cycles",
            "Global resets",
            "Table WAL decreases",
            "github.ingest",
            "subscription.source_status",
        ):
            await expect(page.get_by_text(legend, exact=True)).to_be_visible()
        for title in ("Statement WAL by database", "Statement full-page images by database"):
            panel = page.get_by_role("region", name=title, exact=True)
            for legend in ("central_sampler · statements", "actions · statements"):
                await expect(panel.get_by_text(legend, exact=True)).to_be_visible()
            await expect(panel.get_by_text("Cluster total", exact=True)).to_have_count(0)
        for title in (
            "WAL · cluster and attributed statements",
            "Full-page images · cluster and attributed statements",
        ):
            panel = page.get_by_role("region", name=title, exact=True)
            for legend in ("Cluster total", "Attributed statements"):
                await expect(panel.get_by_text(legend, exact=True)).to_be_visible()


if __name__ == "__main__":
    pytest_bazel.main()
