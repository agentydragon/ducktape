"""Shared Agentplane PostgreSQL write load, WAL archiving and backup storage."""

from grafana_foundation_sdk.models import dashboard

from cluster.cdk8s.monitoring.dashboards.agentplane_panels import AgentplaneDashboard

_NS = 'namespace="agentplane-staging"'
_BACKUP_BUCKET = 'namespace="seaweedfs",bucket="agentplane-staging-db-backups"'


def build_dashboard() -> dashboard.Dashboard:
    result = AgentplaneDashboard(
        "PostgreSQL",
        "agentplane-postgres",
        "All databases on the shared staging cluster. Statement attribution excludes background WAL.",
        "postgresql",
        crosshair=True,
    )
    cluster = f"max(rate(cnpg_sampler_wal_cluster_bytes_total{{{_NS}}}[5m]))"
    images = f"max(rate(cnpg_sampler_wal_cluster_fpi_total{{{_NS}}}[5m]))"
    failures = f"max(increase(cnpg_pg_stat_archiver_failed_count{{{_NS}}}[15m]))"
    logical = f"max(SeaweedFS_s3_bucket_size_bytes{{{_BACKUP_BUCKET}}})"
    result.summary(1, "WAL · 5 min", cluster, "All WAL generated on the primary.", unit="Bps")
    result.summary(
        2, "Full-page images · 5 min", images, "Cluster-wide rate of full-page images.", unit="suffix: FPIs/s"
    )
    result.summary(3, "Archive failures · 15 min", failures, "Increase in failed archive attempts.", warn=True)
    result.summary(4, "Backup bucket", logical, "Logical bytes including base backups and archived WAL.", unit="bytes")
    result.chart(
        0,
        "WAL · cluster and attributed statements",
        "Bps",
        "Compare total WAL with the sum attributed to top-level statements. Statement eviction can cause apparent resets.",
        (cluster, "Cluster total"),
        (f"sum(max by (datname) (rate(cnpg_sampler_wal_bytes_total{{{_NS}}}[5m])))", "Attributed statements"),
    )
    result.chart(
        2,
        "Full-page images · cluster and attributed statements",
        "suffix: FPIs/s",
        "Cluster activity includes background work. The second line sums the database contributions.",
        (images, "Cluster total"),
        (f"sum(max by (datname) (rate(cnpg_sampler_wal_fpi_total{{{_NS}}}[5m])))", "Attributed statements"),
    )
    result.chart(
        1,
        "Statement WAL by database",
        "Bps",
        "Five-minute rate of WAL bytes attributed to top-level statements by database. "
        "Rates are calculated per PostgreSQL Pod before selecting one series, so statistics resets are handled and "
        "replicas are not added together. The statement totals omit background and non-statement WAL. "
        "pg_stat_statements can evict entries; a resulting counter decrease can appear as a rate spike.",
        (f"max by (datname) (rate(cnpg_sampler_wal_bytes_total{{{_NS}}}[5m]))", "{{datname}} · statements"),
        stacked=True,
    )
    wal_bytes = f"cnpg_sampler_wal_bytes_total{{{_NS}}}"
    wal_fpi = f"cnpg_sampler_wal_fpi_total{{{_NS}}}"
    cluster_wal_bytes = f"cnpg_sampler_wal_cluster_bytes_total{{{_NS}}}"
    cluster_wal_fpi = f"cnpg_sampler_wal_cluster_fpi_total{{{_NS}}}"
    result.chart(
        4,
        "WAL bytes per full-page image · indicator",
        "bytes",
        "Five-minute ratio of WAL bytes to full-page images from top-level statements by database and from the full "
        "cluster counters. PostgreSQL does not expose pre-compression bytes saved by wal_compression; these "
        "workload-sensitive ratios are indicators, not compression ratios. They include non-image WAL bytes in the "
        "numerator and are absent when there are no full-page images.",
        (
            f"max by (datname) (rate({wal_bytes}[5m])) / (max by (datname) (rate({wal_fpi}[5m])) > 0)",
            "{{datname}} · statements",
        ),
        (f"max(rate({cluster_wal_bytes}[5m])) / (max(rate({cluster_wal_fpi}[5m])) > 0)", "Cluster total"),
    )
    result.chart(
        3,
        "Statement full-page images by database",
        "suffix: FPIs/s",
        "Five-minute rates. Cluster totals include background and non-statement WAL. Database series are the "
        "full-page images attributed to top-level statements by pg_stat_statements. Rates are calculated per Pod "
        "before selecting one value so replicas are not double-counted.",
        (f"max by (datname) (rate({wal_fpi}[5m]))", "{{datname}} · statements"),
        stacked=True,
    )
    result.chart(
        6,
        "Archived WAL · raw 16 MiB equivalents",
        "Bps",
        "Five-minute rate of successfully archived WAL segments converted to their raw PostgreSQL segment size. "
        "This is the pre-compression input equivalent; it is not the compressed size stored in SeaweedFS. "
        "Rates are calculated per Pod before selecting one value across the primary transition.",
        (
            f"max(rate(cnpg_pg_stat_archiver_archived_count{{{_NS}}}[5m])) * 16 * 1024 * 1024",
            "Raw WAL segment equivalents",
        ),
    )
    result.chart(
        7,
        "WAL archive failures · 15 min",
        "short",
        "Increase in PostgreSQL archive failures over 15 minutes, deduplicated across database instances.",
        (f"max(increase(cnpg_pg_stat_archiver_failed_count{{{_NS}}}[15m]))", "Failures"),
    )
    result.chart(
        8,
        "Agentplane database backup bucket size",
        "bytes",
        "SeaweedFS logical and physical bucket size for the shared Agentplane PostgreSQL Cluster's CNPG backup destination. "
        "It contains WAL and base backups for all databases in that Cluster, compressed with gzip; physical size is a "
        "SeaweedFS estimate and may include its own allocation effects.",
        (f"max by (bucket) (SeaweedFS_s3_bucket_size_bytes{{{_BACKUP_BUCKET}}})", "Logical · {{bucket}}"),
        (f"max by (bucket) (SeaweedFS_s3_bucket_physical_size_bytes{{{_BACKUP_BUCKET}}})", "Physical · {{bucket}}"),
    )
    result.chart(
        9,
        "Agentplane backup bucket · net logical size change",
        "Bps",
        "One-hour linear trend of the SeaweedFS logical bucket-size gauge. This includes compressed base backups and "
        "WAL for all Agentplane databases, and reflects retention deletions as well as new objects. Negative values "
        "show net shrinkage. Multiple metric reporters are deduplicated by taking the maximum slope for this bucket.",
        (f"max by (bucket) (deriv(SeaweedFS_s3_bucket_size_bytes{{{_BACKUP_BUCKET}}}[1h]))", "{{bucket}}"),
        min_value=None,
    )
    result.chart(
        5,
        "Connections by database",
        "short",
        "PostgreSQL backends across all staging instances.",
        (f"sum by (datname) (cnpg_backends_total{{{_NS}}})", "{{datname}}"),
        stacked=True,
    )
    return result.build()
