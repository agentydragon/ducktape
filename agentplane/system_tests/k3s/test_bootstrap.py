"""What a k3s start that never becomes ready leaves behind."""

import subprocess
import sys
import time
from pathlib import Path

import pytest
import pytest_bazel

from agentplane.system_tests.k3s.bootstrap import Bootstrap

# Like a Go program: on SIGQUIT, write the stacks and exit 2.
_HANGING_SERVER = """
import os, signal, time
def dump(*_):
    print("goroutine 1 [chan receive]:", flush=True)
    os._exit(2)
signal.signal(signal.SIGQUIT, dump)
print("started", flush=True)
time.sleep(60)
"""


def test_expired_deadline_leaves_goroutine_stacks_in_the_log(tmp_path: Path) -> None:
    log_path = tmp_path / "k3s.log"
    with log_path.open("wb") as log, subprocess.Popen([sys.executable, "-c", _HANGING_SERVER], stdout=log) as process:
        try:
            while "started" not in log_path.read_text():
                assert process.poll() is None
                time.sleep(0.01)
            bootstrap = Bootstrap(
                process=process,
                binary=tmp_path / "unused",
                kubeconfig=tmp_path / "never-written",
                log_path=log_path,
                deadline=time.monotonic(),
            )
            with pytest.raises(RuntimeError, match="bootstrap deadline expired"):
                bootstrap.wait_for("get", "node", expected="True")
            assert "goroutine 1" in log_path.read_text()
            assert process.poll() == 2
        finally:
            process.kill()


if __name__ == "__main__":
    pytest_bazel.main()
