"""Check the node-exporter textfile against representative cgroup v2 files."""

from pathlib import Path

import pytest_bazel
from cdk8s import App
from more_itertools import one
from prometheus_client.parser import text_string_to_metric_families

from cluster.cdk8s.monitoring import stack, talos_runtime
from cluster.cdk8s.testing.promtool import PromtoolRules


def test_runtime_textfile(tmp_path: Path) -> None:
    group = tmp_path / "runtime"
    devices = tmp_path / "block"
    output = tmp_path / "runtime.prom"
    group.mkdir()
    devices.mkdir()
    (group / "memory.stat").write_text(
        "anon 12\nfile 23\nfile_mapped 7\nworkingset_refault_file 19\npgmajfault 11\nslab 22\n"
    )
    (group / "io.pressure").write_text("some avg10=0.10 total=1500000\nfull avg10=0.01 total=250000\n")
    (group / "io.stat").write_text(
        "8:0 rbytes=20480 wbytes=8192 rios=5 wios=2 dbytes=0 dios=0\n"
        "259:0 wios=3 rios=7 wbytes=4096 rbytes=32768\n"
        "8:16 rbytes=4096 wbytes=0 rios=1 wios=0\n"
    )
    (devices / "8:0").symlink_to("../../devices/virtual/block/sda")
    (devices / "259:0").symlink_to("../../devices/pci/block/nvme0n1")
    talos_runtime.publish(group, devices, "worker", output)
    families = list(text_string_to_metric_families(output.read_text()))
    samples = [s for family in families for s in family.samples]
    assert all(s.labels["node"] == "worker" for s in samples)
    assert {s.name: s.value for s in samples if len(s.labels) == 1} == {
        "talos_runtime_major_page_faults_total": 11,
        "talos_runtime_file_refaults_total": 19,
        "talos_runtime_io_waiting_seconds_total": 1.5,
        "talos_runtime_io_stalled_seconds_total": 0.25,
        "talos_runtime_collection_success": 1,
    }
    assert {s.labels["kind"]: s.value for s in samples if s.name == "talos_runtime_memory_bytes"} == {
        "anon": 12,
        "file": 23,
        "file_mapped": 7,
    }
    assert {s.labels["device"]: s.value for s in samples if s.name == "talos_runtime_disk_reads_total"} == {
        "sda": 5,
        "nvme0n1": 7,
    }
    assert {s.name: s.value for s in samples if s.labels.get("device") == "sda"} == {
        "talos_runtime_disk_read_bytes_total": 20480,
        "talos_runtime_disk_written_bytes_total": 8192,
        "talos_runtime_disk_reads_total": 5,
        "talos_runtime_disk_writes_total": 2,
    }
    # Bad samples must not leave apparently fresh counters in the next scrape.
    (group / "memory.stat").write_text("anon 10\n")
    talos_runtime.publish(group, devices, "worker", output)
    assert output.read_text() == 'talos_runtime_collection_success{node="worker"} 0\n'
    talos_runtime.publish(tmp_path / "absent", devices, "worker", output)
    assert not output.exists()


def test_runtime_coverage(promtool: PromtoolRules, scratch_app: App) -> None:
    rule = one(m for m in stack.chart(scratch_app).to_json() if m["kind"] == "PrometheusRule")
    promtool("ducktape/cluster/cdk8s/monitoring/testdata/talos_runtime.yaml", {"runtime.yaml": rule["spec"]})


if __name__ == "__main__":
    pytest_bazel.main()
