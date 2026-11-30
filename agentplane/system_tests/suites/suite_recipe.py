"""Render one system-test suite fixture; each Bazel action renders only the fixture its suite reads."""

import argparse
import functools
from collections.abc import Callable
from pathlib import Path

from agentplane.system_tests.deployment import suite_deployment
from agentplane.system_tests.deployment.render_fixture import write_fixture
from agentplane.system_tests.deployment.rendered_fixture import (
    MCP_PLACEHOLDERS,
    MODEL_PLACEHOLDERS,
    Backend,
    SandboxRuntime,
)
from agentplane.system_tests.suites.mcp import mcp_deployment, mcp_services_deployment


def _write_suite(
    output: Path,
    *,
    runtime: SandboxRuntime = SandboxRuntime.POD,
    backend: Backend = Backend.LOCAL_MODEL,
    include_app: bool,
    include_mcp_edge: bool = False,
    include_central_sampler: bool = False,
    guest_root_host_disk: bool = False,
) -> None:
    fixture = suite_deployment.render(
        runtime=runtime,
        backend=backend,
        include_app=include_app,
        include_mcp_edge=include_mcp_edge,
        include_central_sampler=include_central_sampler,
        guest_root_host_disk=guest_root_host_disk,
    )
    write_fixture(output, fixture, models=MODEL_PLACEHOLDERS[backend], mcp=None)


def _write_mcp(output: Path, *, services_only: bool) -> None:
    fixture = mcp_services_deployment.render() if services_only else mcp_deployment.render()
    write_fixture(output, fixture, models=MODEL_PLACEHOLDERS[Backend.LOCAL_MODEL], mcp=MCP_PLACEHOLDERS)


# Keep in sync with SUITE_FIXTURES in BUILD.bazel, which declares one genrule per name.
FIXTURES: dict[str, Callable[[Path], None]] = {
    "pod": functools.partial(_write_suite, include_app=True),
    "probe": functools.partial(_write_suite, include_app=True, include_mcp_edge=True),
    "vm": functools.partial(_write_suite, runtime=SandboxRuntime.KUBEVIRT, include_app=True),
    "real_model": functools.partial(
        _write_suite, backend=Backend.PUBLIC_LITELLM, include_app=True, include_mcp_edge=True
    ),
    "pod_native": functools.partial(_write_suite, include_app=False),
    "vm_native": functools.partial(_write_suite, runtime=SandboxRuntime.KUBEVIRT, include_app=False),
    "vm_native_host_root": functools.partial(
        _write_suite, runtime=SandboxRuntime.KUBEVIRT, include_app=False, guest_root_host_disk=True
    ),
    "firecracker": functools.partial(_write_suite, runtime=SandboxRuntime.FIRECRACKER, include_app=False),
    "recovery": functools.partial(_write_suite, include_app=False, include_central_sampler=True),
    "history": functools.partial(_write_suite, include_app=True, include_mcp_edge=True, include_central_sampler=True),
    "mcp": functools.partial(_write_mcp, services_only=False),
    "mcp_services": functools.partial(_write_mcp, services_only=True),
}


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("fixture", choices=sorted(FIXTURES))
    parser.add_argument("output", type=Path)
    args = parser.parse_args()
    FIXTURES[args.fixture](args.output)


if __name__ == "__main__":
    main()
