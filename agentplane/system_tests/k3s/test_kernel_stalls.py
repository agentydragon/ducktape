"""Keep only the kernel messages logged while the block runs."""

from pathlib import Path

import pytest
import pytest_bazel

from agentplane.system_tests.k3s.kernel_stalls import record_kernel_log


def _append(device: Path, message: str) -> None:
    with device.open("a") as log:
        log.write(message)


def test_log_survives_a_failing_body_and_leaves_out_earlier_messages(tmp_path: Path) -> None:
    device, setting, output = tmp_path / "kmsg", tmp_path / "stall_timeout", tmp_path / "kernel.log"
    device.write_text("earlier test\n")

    def body() -> None:
        with record_kernel_log(output, device=device, detectors={setting: "3"}):
            _append(device, "rcu: INFO: detected stalls\n")
            raise RuntimeError("body")

    with pytest.raises(RuntimeError, match="body"):
        body()

    assert output.read_text().splitlines()[1:] == ["rcu: INFO: detected stalls"]
    assert setting.read_text() == "3"


def test_missing_detector_does_not_stop_the_recording(tmp_path: Path) -> None:
    device, output = tmp_path / "kmsg", tmp_path / "kernel.log"
    device.touch()

    with record_kernel_log(output, device=device, detectors={tmp_path / "absent" / "setting": "3"}):
        _append(device, "message\n")

    assert output.read_text().splitlines()[1:] == ["message"]


if __name__ == "__main__":
    pytest_bazel.main()
