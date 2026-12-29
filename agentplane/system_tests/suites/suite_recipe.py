"""Render all system-test suite fixtures in one Bazel action."""

import argparse
from pathlib import Path

from agentplane.system_tests.deployment import suite_deployment
from agentplane.system_tests.deployment.render_fixture import write_fixture
from agentplane.system_tests.deployment.rendered_fixture import MODEL_PLACEHOLDERS, Backend, EnvironmentRuntime


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("output_dir", type=Path)
    args = parser.parse_args()

    def render(
        filename: str,
        *,
        runtime: EnvironmentRuntime = EnvironmentRuntime.POD,
        backend: Backend = Backend.LOCAL_MODEL,
        include_app: bool,
        include_mcp_edge: bool = False,
        include_central_sampler: bool = False,
        include_observer: bool = False,
        guest_root_host_disk: bool = False,
        short_environment_claims: bool = False,
    ) -> None:
        fixture = suite_deployment.render(
            runtime=runtime,
            backend=backend,
            include_app=include_app,
            include_mcp_edge=include_mcp_edge,
            include_central_sampler=include_central_sampler,
            include_observer=include_observer,
            guest_root_host_disk=guest_root_host_disk,
            short_environment_claims=short_environment_claims,
        )
        write_fixture(args.output_dir / filename, fixture, models=MODEL_PLACEHOLDERS[backend])

    render("pod_manifests.json", include_app=True, include_observer=False)
    render("probe_manifests.json", include_app=True, include_mcp_edge=True, include_observer=True)
    render("vm_manifests.json", runtime=EnvironmentRuntime.KUBEVIRT, include_app=True, include_observer=False)
    render(
        "real_model_manifests.json",
        backend=Backend.PUBLIC_LITELLM,
        include_app=True,
        include_mcp_edge=True,
        include_observer=True,
    )
    render("pod_native_manifests.json", include_app=False, include_observer=False)
    render("dispatcher_manifests.json", include_app=False, include_observer=True, short_environment_claims=True)
    render("dispatcher_crash_manifests.json", include_app=False, include_observer=False, short_environment_claims=True)
    render("vm_native_manifests.json", runtime=EnvironmentRuntime.KUBEVIRT, include_app=False, include_observer=False)
    render(
        "vm_native_host_root_manifests.json",
        runtime=EnvironmentRuntime.KUBEVIRT,
        include_app=False,
        include_observer=False,
        guest_root_host_disk=True,
    )
    render("recovery_manifests.json", include_app=False, include_central_sampler=True, include_observer=False)
    render(
        "history_manifests.json",
        include_app=True,
        include_mcp_edge=True,
        include_central_sampler=True,
        include_observer=True,
    )


if __name__ == "__main__":
    main()
