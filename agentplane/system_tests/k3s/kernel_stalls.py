"""Record what the CPUs were doing when the VM that runs a K3s test stops making progress.

The guest sometimes freezes for 10 to 20 seconds with every virtual CPU busy. Nothing in the guest runs, so K3s
and its clients only log the missed deadlines afterwards. The kernel's stall detectors do print the stacks, but
their default limits are longer than these freezes. See `agentplane/debug/k3s_vm_freezes.md`.
"""

import contextlib
import json
import logging
import os
import time
from collections.abc import Iterator, Mapping
from pathlib import Path

logger = logging.getLogger(__name__)

# Seconds without progress before the kernel prints stacks. 3 is the lowest RCU limit the kernel accepts. A soft
# lockup is reported after twice `watchdog_thresh`.
DETECTORS = {
    Path("/sys/module/rcupdate/parameters/rcu_cpu_stall_timeout"): "3",
    Path("/proc/sys/kernel/watchdog_thresh"): "2",
    Path("/proc/sys/kernel/softlockup_all_cpu_backtrace"): "1",
}


@contextlib.contextmanager
def record_kernel_log(
    output: Path, *, device: Path = Path("/dev/kmsg"), detectors: Mapping[Path, str] = DETECTORS
) -> Iterator[None]:
    """Shorten the stall limits, and write the kernel messages logged inside the block to `output`.

    Kernel messages carry only microseconds since boot, so the first line pairs that clock with the wall clock.
    The settings apply to the whole kernel and stay set, so the caller must own the VM."""
    for setting, value in detectors.items():
        try:
            setting.write_text(value)
        except OSError:
            logger.warning("kernel stall detector %s is unavailable", setting, exc_info=True)
    header = {
        "time": time.time(),
        "since_boot": time.monotonic(),
        "detectors": {str(setting): setting.read_text().strip() for setting in detectors if setting.exists()},
    }
    log = os.open(device, os.O_RDONLY | os.O_NONBLOCK)
    try:
        # A resumed VM still holds the messages of earlier tests.
        os.lseek(log, 0, os.SEEK_END)
        try:
            yield
        finally:
            with output.open("wb") as destination:
                destination.write(json.dumps(header).encode() + b"\n")
                for record in _records(log):
                    destination.write(record)
    finally:
        os.close(log)


def _records(log: int) -> Iterator[bytes]:
    while True:
        try:
            # `/dev/kmsg` returns one record per read.
            record = os.read(log, 8192)
        except BlockingIOError:
            return
        except BrokenPipeError:
            # The ring buffer overwrote the next record. The following read continues at the oldest one left.
            continue
        if not record:
            return
        yield record
