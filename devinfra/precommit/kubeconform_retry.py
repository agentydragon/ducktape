"""Retry Kubeconform after transient public CRD catalog download failures."""

from __future__ import annotations

import subprocess
import sys
import time
from collections.abc import Callable, Sequence
from typing import TextIO

RETRYABLE_SCHEMA_URL_PREFIXES = (
    "https://raw.githubusercontent.com/datreeio/CRDs-catalog/",
    "https://raw.githubusercontent.com/yannh/kubernetes-json-schema/",
)
RETRY_DELAYS_SECONDS = (5, 20)


def _catalog_download_failures(output: str) -> tuple[str, ...]:
    """Return diagnostic lines for known transient GitHub raw schema failures."""
    return tuple(
        line
        for line in output.splitlines()
        if any("failed downloading schema at " + prefix in line for prefix in RETRYABLE_SCHEMA_URL_PREFIXES)
    )


def run_kubeconform(
    args: Sequence[str],
    *,
    command_runner: Callable[..., subprocess.CompletedProcess[str]] = subprocess.run,
    sleep: Callable[[float], None] = time.sleep,
    stdout: TextIO = sys.stdout,
    stderr: TextIO = sys.stderr,
    retry_delays: Sequence[float] = RETRY_DELAYS_SECONDS,
) -> int:
    """Run Kubeconform, retrying only public CRD catalog download failures.

    A successful retry still validates every file against its schema. Any final
    validation, schema, or command failure remains a failing hook.
    """
    command = ["kubeconform", *args]
    for attempt in range(len(retry_delays) + 1):
        result = command_runner(command, check=False, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
        output = result.stdout or ""
        if result.returncode == 0:
            if output:
                stdout.write(output)
            if attempt:
                stderr.write("Kubeconform passed after a public CRD catalog download retry.\n")
            return 0

        download_failures = _catalog_download_failures(output)
        if attempt < len(retry_delays) and download_failures:
            stderr.writelines(
                f"Kubeconform retryable schema download failure: {failure}\n" for failure in download_failures
            )
            delay = retry_delays[attempt]
            stderr.write(
                "Kubeconform could not download a public CRD schema; "
                f"retrying in {delay:g}s ({attempt + 1}/{len(retry_delays)}).\n"
            )
            sleep(delay)
            continue

        if output:
            stdout.write(output)
        return result.returncode

    raise AssertionError("retry loop must return or continue")


def main() -> int:
    """Run the command-line Kubeconform hook."""
    return run_kubeconform(sys.argv[1:])


if __name__ == "__main__":
    raise SystemExit(main())
