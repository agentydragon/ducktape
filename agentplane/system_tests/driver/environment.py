"""Environment template identifiers and descriptor types shared by system test drivers."""

from collections.abc import Callable, Coroutine
from typing import Any

from agentplane.controlplane.environments.api import environment_service_pb2

# gazelle:include_dep @pypi//protobuf

POD_TEMPLATE = "environment-tools"
# The fixture Pod template with native Codex in Responses WebSocket mode.
CODEX_WEBSOCKETS_TEMPLATE = "environment-tools-codex-websockets"
ENVIRONMENT_RUNTIME_CONTAINER = "environment-runtime"
VM_TEMPLATE = "environment-vm"
VM_WORKING_DIRECTORY = "/state/workspaces/accept"
ENVIRONMENT_READY_SECONDS = 300.0
Environments = Callable[..., Coroutine[Any, Any, environment_service_pb2.EnvironmentDescriptor]]
