"""Controller-owned runner kind projected into an EnvironmentDescriptor."""

from __future__ import annotations

from enum import StrEnum

# gazelle:include_dep @pypi//protobuf
from agentplane.controlplane.environments.api import environment_service_pb2


class RunnerCredentialKind(StrEnum):
    POD = "Pod"
    VM = "VM"


def runner_credential_kind(view: environment_service_pb2.EnvironmentDescriptor) -> RunnerCredentialKind | None:
    """Read the controller's accepted runner kind, or None before it binds an incarnation."""
    if not view.observed_state.HasField("runner_credential_kind"):
        return None
    kind = view.observed_state.runner_credential_kind
    try:
        return RunnerCredentialKind(kind)
    except ValueError as error:
        raise ValueError(f"unknown runner credential kind {kind!r}") from error
