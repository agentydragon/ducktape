"""Pod removal and archived history checks shared by resume scenarios."""

from __future__ import annotations

from tenacity import AsyncRetrying, retry_if_exception_type, stop_after_delay, wait_fixed

from agentplane.app.testing.client import Client
from agentplane.environments.testing.environment_ref import EnvironmentRef
from agentplane.environments.v1 import environment_service_pb2
from agentplane.proto import event_log_pb2

# gazelle:include_dep @pypi//protobuf


POD_TRANSITION_SECONDS = 300.0


def assert_history_prefix(before: list[event_log_pb2.EventEntry], after: list[event_log_pb2.EventEntry]) -> None:
    assert len(after) >= len(before)
    assert [entry.SerializeToString() for entry in after[: len(before)]] == [
        entry.SerializeToString() for entry in before
    ], "archived events, cursors or origins changed across suspension"


async def wait_until_suspended_without_pod(
    client: Client, target: EnvironmentRef, *, idle: bool = False
) -> environment_service_pb2.EnvironmentDescriptor:
    """Wait for Pod removal and, for idle suspension, the controller's final stop stage."""
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(POD_TRANSITION_SECONDS),
        wait=wait_fixed(1 if idle else 2),
        retry=retry_if_exception_type(AssertionError),
        reraise=True,
    ):
        with attempt:
            view = await client.get_environment(target)
            assert view.observed_state.operating_mode == environment_service_pb2.OPERATING_MODE_SUSPENDED, (
                f"{target.name} is still {view.observed_state.operating_mode}"
            )
            if idle:
                assert view.observed_state.suspended_by == "Idle", (
                    f"{target.name} stopped for {view.observed_state.suspended_by}, not idleness"
                )
                assert view.observed_state.stop_stage == "Stopped", (
                    f"{target.name} is still stopping at {view.observed_state.stop_stage!r}"
                )
            assert not view.kubernetes_diagnostics.HasField("pod"), (
                f"{target.name} still has its old Pod: {view.kubernetes_diagnostics.pod}"
            )
            return view
    raise AssertionError("unreachable")
