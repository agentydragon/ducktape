"""Bounded API readiness probes while the k3s server starts."""

import contextlib
import signal
import subprocess
import time
from dataclasses import dataclass
from pathlib import Path

from agentplane.system_tests.driver.tracing import tracer


@dataclass(frozen=True)
class Bootstrap:
    process: subprocess.Popen[bytes]
    binary: Path
    kubeconfig: Path
    log_path: Path
    deadline: float

    @tracer.start_as_current_span("system_test.k3s.bootstrap")
    def wait_for(self, *args: str, expected: str) -> None:
        last_output = "kubeconfig has not been written"
        while True:
            code = self.process.poll()
            remaining = self.deadline - time.monotonic()
            if code is not None or remaining <= 0:
                reason = f"k3s exited with {code}" if code is not None else "bootstrap deadline expired"
                tail = self.log_path.read_text(errors="replace")[-6000:]
                if code is None:
                    self._dump_goroutines()
                raise RuntimeError(f"{reason} waiting for {args} to return {expected!r}: {last_output}\n{tail}")
            if self.kubeconfig.exists():
                try:
                    result = subprocess.run(
                        [str(self.binary), "kubectl", "--kubeconfig", str(self.kubeconfig), *args],
                        check=False,
                        capture_output=True,
                        text=True,
                        timeout=min(5, remaining),
                    )
                except subprocess.TimeoutExpired:
                    last_output = "kubectl probe timed out"
                else:
                    last_output = (result.stdout + result.stderr).strip()
                    if result.returncode == 0 and last_output == expected and self.process.poll() is None:
                        return
            time.sleep(min(1, max(0, self.deadline - time.monotonic())))

    def _dump_goroutines(self) -> None:
        """End k3s with SIGQUIT, which makes the Go runtime write every goroutine's stack to its log."""
        self.process.send_signal(signal.SIGQUIT)
        with contextlib.suppress(subprocess.TimeoutExpired):  # The caller kills a process that is still there.
            self.process.wait(timeout=10)
