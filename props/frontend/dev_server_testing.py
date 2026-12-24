"""Run the Props dev launcher on its documented ports and wait for the first page or API response."""

import os
import subprocess
import time
from collections.abc import Iterator
from contextlib import contextmanager

import httpx
from python.runfiles import Runfiles

from devinfra.testing.undeclared_outputs import undeclared_outputs_dir


@contextmanager
def dev_server(
    path: str, *args: str, env: dict[str, str] | None = None, headers: dict[str, str] | None = None
) -> Iterator[tuple[httpx.Client, httpx.Response]]:
    binary = Runfiles.CreateOrRaise().root() / os.environ["PROPS_DEV_RLOCATION"]
    log_path = undeclared_outputs_dir() / "dev-server.log"
    with (
        # Vite reads the whole import graph before it answers the first module request.
        httpx.Client(base_url="http://localhost:5173", trust_env=False, timeout=30) as client,
        log_path.open("w") as log,
        subprocess.Popen([binary, *args], env=env, stdout=log, stderr=subprocess.STDOUT) as process,
    ):
        try:
            deadline = time.monotonic() + 45
            while time.monotonic() < deadline:
                if process.poll() is not None:
                    raise AssertionError(f"dev server exited with {process.returncode}; see {log_path}")
                try:
                    response = client.get(path, headers=headers, timeout=1)
                except httpx.ConnectError, httpx.TimeoutException:
                    pass
                else:
                    # The proxy can start listening before the backend is ready.
                    if response.status_code != 502:
                        break
                time.sleep(0.25)
            else:
                raise AssertionError(f"dev server did not serve {path}; see {log_path}")
            response.raise_for_status()
            yield client, response
        finally:
            process.terminate()
            try:
                process.wait(timeout=5)
            except subprocess.TimeoutExpired:
                process.kill()
