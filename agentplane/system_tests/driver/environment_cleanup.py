"""Suspend and delete an exact system-test Environment incarnation."""

from __future__ import annotations

from agentplane.proto import identity_pb2
from agentplane.system_tests.driver.environment_transport import EnvironmentServiceClient, is_stopped
from agentplane.system_tests.driver.tracing import tracer

# `identity_pb2.pyi` imports google.protobuf, which mypy follows for this direct dependency.
# gazelle:include_dep @pypi//protobuf

STOP_SECONDS = 300
DELETE_SECONDS = 120


async def delete_environment(environment: EnvironmentServiceClient, target: identity_pb2.EnvironmentTarget) -> None:
    """Stop and delete only the acknowledged Environment UID, then wait until it is gone."""
    with tracer.start_as_current_span(
        "system_test.environment_cleanup", record_exception=False, set_status_on_exception=False
    ):
        await environment.suspend_environment(target)
        await environment.wait_for_environment(target, is_stopped, timeout_s=STOP_SECONDS)
        await environment.delete_environment(target)
        await environment.wait_for_environment_removal(target, timeout_s=DELETE_SECONDS)
