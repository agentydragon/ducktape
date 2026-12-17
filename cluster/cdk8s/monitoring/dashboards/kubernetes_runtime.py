"""Kubelet CRI operation latency and node runtime I/O context."""

from grafana_foundation_sdk.models import dashboard, stat, text

from cluster.cdk8s.monitoring.dashboards.foundation import (
    last_value,
    mimir,
    mimir_multi_variable,
    mimir_query,
    series_options,
)

_CRI = 'job="kubelet",node=~"$node",operation_type=~"$operation_type"'
_RUNTIME_HISTOGRAM = "kubelet_runtime_operations_duration_seconds_bucket"
_SLOW_BOUNDARY = "119.20928955078125"
_RUNTIME_CGROUP = 'job="talos-runtime",node=~"$node",cgroup="podruntime/runtime"'
_NON_LOOP_DEVICES = f'{_RUNTIME_CGROUP},device!~"7:.*"'
_LOOP_DEVICES = f'{_RUNTIME_CGROUP},device=~"7:.*"'


def _slow_operations(*, by_operation: bool) -> str:
    grouping = " by (operation_type)" if by_operation else ""
    above_boundary = (
        f'sum{grouping} (increase({_RUNTIME_HISTOGRAM}{{{_CRI},le="+Inf"}}[1h])) - '
        f'sum{grouping} (increase({_RUNTIME_HISTOGRAM}{{{_CRI},le="{_SLOW_BOUNDARY}"}}[1h]))'
    )
    return f"clamp_min({above_boundary}, 0)"


def _timeseries(
    panel_id: int,
    title: str,
    description: str,
    queries: tuple[tuple[str, str], ...],
    *,
    x: int,
    y: int,
    w: int = 12,
    unit: str = "short",
    max_value: float | None = None,
) -> dashboard.Panel:
    targets = [
        mimir_query(expression, legend, chr(ord("A") + index)).build()
        for index, (expression, legend) in enumerate(queries)
    ]
    return dashboard.Panel(
        type_val="timeseries",
        id_val=panel_id,
        targets=targets,
        title=title,
        description=description,
        datasource=mimir(),
        grid_pos=dashboard.GridPos(h=8, w=w, x=x, y=y),
        options=series_options(),
        field_config=dashboard.FieldConfigSource(
            defaults=dashboard.FieldConfig(unit=unit, min_val=0, max_val=max_value)
        ),
    )


def _stat(panel_id: int, title: str, expression: str, description: str, *, x: int, unit: str) -> dashboard.Panel:
    return dashboard.Panel(
        type_val="stat",
        id_val=panel_id,
        targets=[mimir_query(expression).instant().build()],
        title=title,
        description=description,
        datasource=mimir(),
        grid_pos=dashboard.GridPos(h=4, w=6, x=x, y=5),
        options=stat.Options(reduce_options=last_value()),
        field_config=dashboard.FieldConfigSource(defaults=dashboard.FieldConfig(unit=unit, min_val=0, decimals=2)),
    )


def build_dashboard() -> dashboard.Dashboard:
    operation_rate = f"sum by (operation_type) (rate(kubelet_runtime_operations_total{{{_CRI}}}[5m]))"
    error_rate = f"sum by (operation_type) (rate(kubelet_runtime_operations_errors_total{{{_CRI}}}[5m]))"
    p99_by_operation = (
        f"histogram_quantile(0.99, sum by (operation_type, le) (rate({_RUNTIME_HISTOGRAM}{{{_CRI}}}[5m])))"
    )
    slow_by_operation = _slow_operations(by_operation=True)

    return dashboard.Dashboard(
        uid="kubernetes-runtime",
        title="Kubernetes Node Runtime",
        description=(
            "Kubelet CRI operation rates and latency alongside host page-fault, Linux I/O pressure, "
            "disk, and memory context. Host context panels use cgroup metrics for `podruntime/runtime` "
            "from the companion Talos runtime exporter update."
        ),
        tags=["kubernetes", "nodes", "runtime", "io"],
        graph_tooltip=dashboard.DashboardCursorSync.CROSSHAIR,
        time=dashboard.DashboardDashboardTime(from_val="now-6h", to="now"),
        refresh="1m",
        schema_version=39,
        version=1,
        panels=[
            dashboard.Panel(
                type_val="text",
                id_val=1,
                title="Reading this dashboard",
                grid_pos=dashboard.GridPos(h=5, w=24),
                options=text.Options(
                    content=(
                        "CRI panels use kubelet `kubelet_runtime_operations_*` counters, split by `operation_type` "
                        "and filtered by the node and operation selectors. The slow-operation panels count calls "
                        "above **119.209 seconds** in a rolling hour, computed from the `+Inf` and `le=119.20928955078125` "
                        "histogram buckets. This is a count of slow calls, not a timeout or error count.\n\n"
                        'The host row uses `job="talos-runtime"` cgroup metrics for `podruntime/runtime`; it will '
                        "populate when the companion exporter update is deployed. I/O **full** is the stalled-time "
                        "counter and **some** is the waiting-time counter. The anonymous, file, and file-mapped "
                        "memory gauges are separate lines; file-mapped overlaps file, so they are not additive. "
                        "Device IDs remain separate in every series: `7:4` is loop4 and `8:0` is sda. Loop devices "
                        "are split into their own panels; disk rates are not summed across devices."
                    )
                ),
            ),
            _stat(
                2,
                "CRI operations / second",
                f"sum(rate(kubelet_runtime_operations_total{{{_CRI}}}[5m]))",
                "Five-minute operation rate across the selected nodes and operation types.",
                x=0,
                unit="ops",
            ),
            _stat(
                3,
                "CRI errors / second",
                f"sum(rate(kubelet_runtime_operations_errors_total{{{_CRI}}}[5m]))",
                "Five-minute error rate from kubelet CRI operation error counters.",
                x=6,
                unit="ops",
            ),
            _stat(
                4,
                "CRI p99 duration",
                f"histogram_quantile(0.99, sum by (le) (rate({_RUNTIME_HISTOGRAM}{{{_CRI}}}[5m])))",
                "Weighted p99 across selected CRI operations and nodes, from the five-minute histogram rate.",
                x=12,
                unit="s",
            ),
            _stat(
                5,
                "CRI calls over 119.2 s · rolling 1h",
                _slow_operations(by_operation=False),
                "Estimated calls longer than 119.209 seconds in the preceding hour. Uses the histogram's +Inf minus le=119.20928955078125 buckets.",
                x=18,
                unit="short",
            ),
            dashboard.RowPanel(title="CRI operation detail", grid_pos=dashboard.GridPos(h=1, w=24, y=9), id_val=6),
            _timeseries(
                7,
                "CRI operation rate by type",
                "Five-minute rate of kubelet runtime operations, grouped by CRI operation type. Includes lifecycle, image, status, and exec calls.",
                ((operation_rate, "{{operation_type}}"),),
                x=0,
                y=10,
                unit="ops",
            ),
            _timeseries(
                8,
                "CRI errors per second by type",
                "Five-minute rate of kubelet runtime operation errors. A zero rate means no errors were observed in the window.",
                ((error_rate, "{{operation_type}}"),),
                x=12,
                y=10,
                unit="ops",
            ),
            _timeseries(
                9,
                "CRI p99 duration by type",
                "Five-minute p99 duration from kubelet runtime histogram buckets, grouped by operation type and combined across selected nodes.",
                ((p99_by_operation, "{{operation_type}}"),),
                x=0,
                y=18,
                unit="s",
            ),
            _timeseries(
                10,
                "CRI calls over 119.2 seconds · rolling 1h",
                "Estimated calls longer than 119.209 seconds in each preceding hour, grouped by operation type. Computed as +Inf bucket increase minus the le=119.20928955078125 bucket increase.",
                ((slow_by_operation, "{{operation_type}}"),),
                x=12,
                y=18,
                unit="short",
            ),
            dashboard.RowPanel(
                title="Runtime cgroup I/O and memory context", grid_pos=dashboard.GridPos(h=1, w=24, y=26), id_val=11
            ),
            _timeseries(
                12,
                "Major page faults and file refaults per second",
                "Five-minute rates from cgroup memory.stat for `podruntime/runtime`, grouped by node. The counters describe different VM events and are shown separately.",
                (
                    (f"rate(cgroup_memory_pgmajfault{{{_RUNTIME_CGROUP}}}[5m])", "Major faults · {{node}}"),
                    (
                        f"rate(cgroup_memory_workingset_refault_file{{{_RUNTIME_CGROUP}}}[5m])",
                        "File refaults · {{node}}",
                    ),
                ),
                x=0,
                y=27,
                unit="ops",
            ),
            _timeseries(
                13,
                "I/O pressure time: full and some",
                "Five-minute rate of cgroup I/O pressure time for `podruntime/runtime`. Full uses the stalled-time counter; some uses the waiting-time counter. Values are fractions of wall time.",
                (
                    (f"rate(cgroup_io_pressure_stalled_seconds_total{{{_RUNTIME_CGROUP}}}[5m])", "Full · {{node}}"),
                    (f"rate(cgroup_io_pressure_waiting_seconds_total{{{_RUNTIME_CGROUP}}}[5m])", "Some · {{node}}"),
                ),
                x=12,
                y=27,
                unit="percentunit",
                max_value=1,
            ),
            _timeseries(
                14,
                "Non-loop device reads and writes / second",
                "Five-minute per-device operation rates from `cgroup_io_*_operations_total`, scoped to `podruntime/runtime`. The `device` label is retained without aggregation: `8:0` is sda. Loop devices (major 7) are shown separately.",
                (
                    (
                        f"rate(cgroup_io_read_operations_total{{{_NON_LOOP_DEVICES}}}[5m])",
                        "Reads · {{node}} / {{device}}",
                    ),
                    (
                        f"rate(cgroup_io_write_operations_total{{{_NON_LOOP_DEVICES}}}[5m])",
                        "Writes · {{node}} / {{device}}",
                    ),
                ),
                x=0,
                y=35,
                unit="ops",
            ),
            _timeseries(
                15,
                "Loop-device reads and writes / second",
                'Five-minute per-device operation rates for loop devices (`device=~"7:.*"`), scoped to `podruntime/runtime`. The `device` label is retained without aggregation; for example, `7:4` is loop4.',
                (
                    (f"rate(cgroup_io_read_operations_total{{{_LOOP_DEVICES}}}[5m])", "Reads · {{node}} / {{device}}"),
                    (
                        f"rate(cgroup_io_write_operations_total{{{_LOOP_DEVICES}}}[5m])",
                        "Writes · {{node}} / {{device}}",
                    ),
                ),
                x=12,
                y=35,
                unit="ops",
            ),
            _timeseries(
                16,
                "Non-loop device read and write throughput",
                "Five-minute per-device byte rates from `cgroup_io_*_bytes_total`, scoped to `podruntime/runtime`. The `device` label is retained without aggregation: `8:0` is sda. Loop devices (major 7) are shown separately.",
                (
                    (f"rate(cgroup_io_read_bytes_total{{{_NON_LOOP_DEVICES}}}[5m])", "Read · {{node}} / {{device}}"),
                    (
                        f"rate(cgroup_io_write_bytes_total{{{_NON_LOOP_DEVICES}}}[5m])",
                        "Written · {{node}} / {{device}}",
                    ),
                ),
                x=0,
                y=43,
                unit="Bps",
            ),
            _timeseries(
                17,
                "Loop-device read and write throughput",
                'Five-minute per-device byte rates for loop devices (`device=~"7:.*"`), scoped to `podruntime/runtime`. The `device` label is retained without aggregation; for example, `7:4` is loop4.',
                (
                    (f"rate(cgroup_io_read_bytes_total{{{_LOOP_DEVICES}}}[5m])", "Read · {{node}} / {{device}}"),
                    (f"rate(cgroup_io_write_bytes_total{{{_LOOP_DEVICES}}}[5m])", "Written · {{node}} / {{device}}"),
                ),
                x=12,
                y=43,
                unit="Bps",
            ),
            _timeseries(
                18,
                "Runtime cgroup memory categories",
                "Unstacked cgroup memory gauges for `podruntime/runtime`. The anonymous, file, and file-mapped categories are separate lines; file-mapped memory overlaps the file category and should not be added to it.",
                (
                    (f"cgroup_memory_anon_bytes{{{_RUNTIME_CGROUP}}}", "Anonymous · {{node}}"),
                    (f"cgroup_memory_file_bytes{{{_RUNTIME_CGROUP}}}", "File · {{node}}"),
                    (f"cgroup_memory_file_mapped_bytes{{{_RUNTIME_CGROUP}}}", "File mapped · {{node}}"),
                ),
                x=0,
                y=51,
                w=24,
                unit="bytes",
            ),
        ],
        templating=dashboard.DashboardDashboardTemplating(
            list_val=[
                mimir_multi_variable(
                    name="node",
                    label="Node",
                    query='label_values(kubelet_runtime_operations_total{job="kubelet"}, node)',
                    all_value=".*",
                ),
                mimir_multi_variable(
                    name="operation_type",
                    label="CRI operation",
                    query='label_values(kubelet_runtime_operations_total{job="kubelet"}, operation_type)',
                    all_value=".*",
                ),
            ]
        ),
    )
