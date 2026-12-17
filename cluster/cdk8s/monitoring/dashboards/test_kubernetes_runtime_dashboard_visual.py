"""Exercise the Kubernetes runtime dashboard against synthetic CRI and host metrics."""

from pathlib import Path

import pytest
import pytest_bazel
from playwright.async_api import expect

from devinfra.testing.output_writer import BoundTestOutputs
from grafana.visual_tests.visual_browser import capture_dashboard, prometheus_dashboard
from testing.frontend_visual.context import FROZEN_NOW_MS

_END = FROZEN_NOW_MS // 1000
_START = _END - 3600
_TIMESTAMPS = tuple(range(_START - 300, _END + 1, 30))
_HISTOGRAM_BUCKETS = (
    "0.005",
    "0.03125",
    "0.078125",
    "0.1953125",
    "1.220703125",
    "19.073486328125",
    "119.20928955078125",
    "+Inf",
)
_OPERATIONS = {
    "run_podsandbox": 12,
    "remove_container": 8,
    "pull_image": 5,
    "create_container": 10,
    "start_container": 9,
}


def _samples() -> str:
    lines: list[str] = []

    def emit(metric: str, labels: str, value: float, timestamp: int) -> None:
        lines.append(f"{metric}{{{labels}}} {value} {timestamp}")

    for node_index, node in enumerate(("node-a", "node-b"), start=1):
        runtime_labels = f'job="kubelet",node="{node}"'
        host_labels = f'job="talos-runtime",node="{node}",cgroup="podruntime/runtime"'

        for operation, step in _OPERATIONS.items():
            operation_labels = f'{runtime_labels},operation_type="{operation}"'
            for sample_index, timestamp in enumerate(_TIMESTAMPS):
                count = sample_index * step * node_index
                errors = sample_index * node_index if operation == "pull_image" else sample_index // 20
                emit("kubelet_runtime_operations_total", operation_labels, count, timestamp)
                emit("kubelet_runtime_operations_errors_total", operation_labels, errors, timestamp)

                # Most calls complete within 1.2s. A small, visible tail of
                # run_podsandbox calls crosses the 119.209s bucket boundary.
                slow = sample_index // 10 if operation == "run_podsandbox" else 0
                below_slow_boundary = count - slow
                cumulative = (
                    0,
                    count // 10,
                    count // 4,
                    count // 2,
                    below_slow_boundary,
                    below_slow_boundary,
                    below_slow_boundary,
                    count,
                )
                for boundary, bucket_count in zip(_HISTOGRAM_BUCKETS, cumulative, strict=True):
                    emit(
                        "kubelet_runtime_operations_duration_seconds_bucket",
                        f'{operation_labels},le="{boundary}"',
                        bucket_count,
                        timestamp,
                    )

        for sample_index, timestamp in enumerate(_TIMESTAMPS):
            emit("cgroup_memory_pgmajfault", host_labels, sample_index * (node_index + 2), timestamp)
            emit("cgroup_memory_workingset_refault_file", host_labels, sample_index * (node_index + 8), timestamp)
            emit("cgroup_io_pressure_stalled_seconds_total", host_labels, sample_index * node_index * 0.05, timestamp)
            emit("cgroup_io_pressure_waiting_seconds_total", host_labels, sample_index * node_index * 0.8, timestamp)
            for reclaimer, scan_step, steal_step in (("kswapd", 6, 4), ("direct", 2, 1), ("khugepaged", 1, 0.5)):
                emit(f"cgroup_memory_pgscan_{reclaimer}", host_labels, sample_index * node_index * scan_step, timestamp)
                emit(
                    f"cgroup_memory_pgsteal_{reclaimer}", host_labels, sample_index * node_index * steal_step, timestamp
                )
            emit(
                "cgroup_memory_pressure_stalled_seconds_total", host_labels, sample_index * node_index * 0.1, timestamp
            )
            emit(
                "cgroup_memory_pressure_waiting_seconds_total", host_labels, sample_index * node_index * 0.6, timestamp
            )

            for metric, base_bytes in (
                ("cgroup_memory_anon_bytes", 8),
                ("cgroup_memory_file_bytes", 5),
                ("cgroup_memory_file_mapped_bytes", 2),
            ):
                wave = (sample_index % 15) * 0.02
                emit(metric, host_labels, (base_bytes + wave) * 2**30 * node_index, timestamp)

            for device_index, device in enumerate(("8:0", "7:4"), start=1):
                disk_labels = f'{host_labels},device="{device}"'
                device_rate = device_index * node_index
                emit("cgroup_io_read_operations_total", disk_labels, sample_index * device_rate * 12, timestamp)
                emit("cgroup_io_write_operations_total", disk_labels, sample_index * device_rate * 7, timestamp)
                emit("cgroup_io_read_bytes_total", disk_labels, sample_index * device_rate * 512_000, timestamp)
                emit("cgroup_io_write_bytes_total", disk_labels, sample_index * device_rate * 256_000, timestamp)

    return "\n".join([*lines, "# EOF", ""])


@pytest.mark.asyncio
async def test_kubernetes_runtime_dashboard_visual(tmp_path: Path, test_outputs: BoundTestOutputs) -> None:
    async with prometheus_dashboard(
        tmp_path, test_outputs, title="Kubernetes Node Runtime", samples=_samples(), start=_START, end=_END
    ) as (view, url):
        page = view.page
        await page.goto(url, wait_until="domcontentloaded")
        await expect(page.get_by_text("CRI operation rate by type", exact=True)).to_be_visible()
        await capture_dashboard(view)
        await expect(page.get_by_text("Runtime cgroup I/O and memory context", exact=True)).to_be_visible()
        await expect(page.get_by_text("Runtime cgroup memory reclaim and pressure", exact=True)).to_be_visible()
        await expect(page.get_by_text("No data", exact=True)).to_have_count(0)

        for title, legends in (
            ("CRI operation rate by type", ("run_podsandbox", "pull_image")),
            ("CRI p99 duration by type", ("run_podsandbox", "create_container")),
            ("Major page faults and file refaults per second", ("Major faults · node-a", "File refaults · node-b")),
            ("I/O pressure time: full and some", ("Full · node-a", "Some · node-b")),
            ("Non-loop device reads and writes / second", ("Reads · node-a / 8:0",)),
            ("Loop-device reads and writes / second", ("Reads · node-a / 7:4",)),
            ("Runtime cgroup memory categories", ("Anonymous · node-a", "File mapped · node-b")),
            ("Pages scanned per second by reclaimer", ("kswapd · node-a", "direct · node-b", "khugepaged · node-a")),
            ("Pages reclaimed per second by reclaimer", ("kswapd · node-a", "direct · node-b", "khugepaged · node-a")),
            ("Memory pressure time: waiting and stalled", ("Waiting · node-a", "Stalled · node-b")),
        ):
            panel = page.get_by_role("region", name=title, exact=True)
            for legend in legends:
                await expect(panel.get_by_text(legend, exact=True)).to_be_visible()

        non_loop_iops = page.get_by_role("region", name="Non-loop device reads and writes / second", exact=True)
        loop_iops = page.get_by_role("region", name="Loop-device reads and writes / second", exact=True)
        await expect(non_loop_iops.get_by_text("Reads · node-a / 7:4", exact=True)).to_have_count(0)
        await expect(loop_iops.get_by_text("Reads · node-a / 8:0", exact=True)).to_have_count(0)


if __name__ == "__main__":
    pytest_bazel.main()
