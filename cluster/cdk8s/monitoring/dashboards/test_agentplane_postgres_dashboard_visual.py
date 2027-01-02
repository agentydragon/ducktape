"""Render an Agentplane dashboard against synthetic Prometheus metrics."""

from __future__ import annotations

from pathlib import Path

import pytest
import pytest_bazel
from playwright.async_api import expect

from cluster.cdk8s.monitoring.dashboards.agentplane_metrics import END, START, TIMESTAMPS, Samples
from devinfra.testing.output_writer import BoundTestOutputs
from grafana.visual_tests.visual_browser import capture_dashboard, prometheus_dashboard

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
    samples = Samples()

    for _, tables in _SECTIONS:
        for datname, table, scale in [*tables, *((datname, "other", 1) for datname, _, _ in tables)]:
            labels = f'{ns},datname="{datname}",pod="postgres-1",tables="{table}"'
            samples.series("cnpg_sampler_wal_table_bytes_total", labels, scale * 1000, counter=True)
            samples.series("cnpg_sampler_wal_table_fpi_total", labels, scale, counter=True)
            samples.series("cnpg_sampler_wal_table_calls_total", labels, 4 + scale, counter=True)
            samples.series(
                "cnpg_sampler_wal_table_rows_total", labels, 0 if table == "other" else scale * 3, counter=True
            )
    # The only two samples for this series straddle an eviction. Plain rate() would show a spike.
    labels = f'{ns},pod="postgres-1"'
    for timestamp, value in [(START + 1200, 900_000), (START + 1230, 800_000)]:
        samples.lines.append(
            f'cnpg_sampler_wal_table_bytes_total{{{labels},datname="central_sampler",tables="{_EVICTED}"}} {value} {timestamp}'
        )
    for i, timestamp in enumerate(TIMESTAMPS):
        samples.lines.append(f"cnpg_sampler_wal_statements_deallocations_total{{{labels}}} {i // 45} {timestamp}")
        samples.lines.append(
            f"cnpg_sampler_wal_statements_reset_timestamp_seconds{{{labels}}} {START if i < 80 else START + 2100} {timestamp}"
        )
    for operation, scale in [("github.ingest", 50), ("subscription.source_status", 100)]:
        samples.series(
            "agentplane_github_observer_transactions_total",
            f'job="agentplane/github-observer",operation="{operation}",outcome="committed"',
            scale,
            counter=True,
        )
    for datname, scale in [("central_sampler", 10), ("actions", 4), ("notifications", 9), ("sandbox_service", 11)]:
        labels = f'{ns},datname="{datname}",pod="postgres-1"'
        samples.series("cnpg_backends_total", labels + ',state="active"', scale)
        samples.series("cnpg_sampler_wal_bytes_total", labels, scale * 1000, counter=True)
        samples.series("cnpg_sampler_wal_records_total", labels, scale * 20, counter=True)
        samples.series("cnpg_sampler_wal_fpi_total", labels, scale, counter=True)
    samples.series("cnpg_sampler_wal_cluster_bytes_total", ns + ',pod="postgres-1"', 70_000, counter=True)
    samples.series("cnpg_sampler_wal_cluster_fpi_total", ns + ',pod="postgres-1"', 70, counter=True)
    samples.series("cnpg_pg_stat_archiver_archived_count", ns + ',pod="postgres-1"', 5, counter=True)
    samples.series("cnpg_pg_stat_archiver_failed_count", ns + ',pod="postgres-1"', 0.1, counter=True)
    backup_bucket = 'namespace="seaweedfs",bucket="agentplane-staging-db-backups"'
    samples.series("SeaweedFS_s3_bucket_size_bytes", backup_bucket, 8 * 2**30)
    samples.series("SeaweedFS_s3_bucket_physical_size_bytes", backup_bucket, 7 * 2**30)
    return samples.render()


@pytest.mark.asyncio
async def test_postgres_dashboard_visual(tmp_path: Path, test_outputs: BoundTestOutputs) -> None:
    async with prometheus_dashboard(
        tmp_path, test_outputs, title="Agentplane • PostgreSQL", samples=_samples(), start=START, end=END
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
