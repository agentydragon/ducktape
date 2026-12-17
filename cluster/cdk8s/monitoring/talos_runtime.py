"""Publish Talos CRI containerd's cgroup v2 counters to node-exporter.

Talos places containerd in /podruntime/runtime, a sibling of the kubelet.
The kubelet's cAdvisor endpoint omits this cgroup from our scraped series.
"""

import logging
import os
import time
from pathlib import Path

_CGROUP = Path("/host/cgroup/podruntime/runtime")
_DEVICES = Path("/host/block")
_OUTPUT = Path("/textfiles/talos_runtime.prom")
_DISK_COUNTERS = {
    "rios": "disk_reads_total",
    "wios": "disk_writes_total",
    "rbytes": "disk_read_bytes_total",
    "wbytes": "disk_written_bytes_total",
}


def collect(cgroup: Path, devices: Path, node: str) -> str:
    """Keep the kernel counters cumulative, including PSI totals in seconds."""
    lines: list[str] = []

    def metric(name: str, samples: dict[str, int | float]) -> None:
        kind = "counter" if name.endswith("_total") else "gauge"
        lines.append(f"# TYPE talos_runtime_{name} {kind}")
        lines.extend(f'talos_runtime_{name}{{node="{node}"{labels}}} {value}' for labels, value in samples.items())

    memory = dict(line.split() for line in (cgroup / "memory.stat").read_text().splitlines())
    metric("major_page_faults_total", {"": int(memory["pgmajfault"])})
    metric("file_refaults_total", {"": int(memory["workingset_refault_file"])})
    metric("memory_bytes", {f',kind="{key}"': int(memory[key]) for key in ("anon", "file", "file_mapped")})

    pressure = {}
    for line in (cgroup / "io.pressure").read_text().splitlines():
        scope, *fields = line.split()
        pressure[scope] = int(dict(field.split("=") for field in fields)["total"]) / 1_000_000
    metric("io_waiting_seconds_total", {"": pressure["some"]})
    metric("io_stalled_seconds_total", {"": pressure["full"]})

    disks: dict[str, dict[str, int]] = {}
    for line in (cgroup / "io.stat").read_text().splitlines():
        number, *fields = line.split()
        # Only the symlink name is needed. The host device tree is not mounted.
        try:
            device = (devices / number).readlink().name
        except FileNotFoundError:
            # An unplugged device can outlive its sysfs link in io.stat.
            continue
        disks[f',device="{device}"'] = {key: int(value) for key, value in (field.split("=") for field in fields)}
    for key, name in _DISK_COUNTERS.items():
        if disks:
            metric(name, {labels: stats[key] for labels, stats in disks.items()})
    return "\n".join(lines) + "\n"


def publish(cgroup: Path, devices: Path, node: str, output: Path) -> None:
    # The same DaemonSet also runs on non-Talos hosts.
    if not cgroup.exists():
        output.unlink(missing_ok=True)
        return
    try:
        contents = collect(cgroup, devices, node)
    except OSError, KeyError, ValueError:
        logging.getLogger(__name__).exception("Failed to read Talos runtime counters")
        contents = ""
    temporary = output.with_suffix(".tmp")
    temporary.write_text(contents + f'talos_runtime_collection_success{{node="{node}"}} {int(bool(contents))}\n')
    temporary.replace(output)


if __name__ == "__main__":
    while True:
        publish(_CGROUP, _DEVICES, os.environ["NODE_NAME"], _OUTPUT)
        time.sleep(15)
