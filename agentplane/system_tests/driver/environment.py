"""What system tests launch Environments on, and the launch callable their drivers share."""

from collections.abc import Callable, Coroutine
from dataclasses import dataclass
from typing import Any

from agentplane.controlplane.environments.api import environment_service_pb2

# gazelle:include_dep @pypi//protobuf


@dataclass(frozen=True)
class Backend:
    """An Environment's compute, and the kind of workspace storage it can attach."""

    name: str
    spec: environment_service_pb2.EnvironmentSpec
    workspace_storage_class: str
    workspace_bytes: int


# Sized so the Pod suites' concurrent Environments fit the nested node.
POD = Backend(
    name="pod",
    spec=environment_service_pb2.EnvironmentSpec(
        kubernetes_pod=environment_service_pb2.KubernetesPod(
            resources=environment_service_pb2.KubernetesResourceRequirements(
                requests=environment_service_pb2.KubernetesResources(cpu="250m", memory="128Mi"),
                limits=environment_service_pb2.KubernetesResources(cpu="2", memory="1Gi"),
            )
        )
    ),
    workspace_storage_class="local-path",
    workspace_bytes=1 << 30,
)
ENVIRONMENT_RUNTIME_CONTAINER = "environment-runtime"
VM_WORKING_DIRECTORY = "/state/workspaces/accept"
ENVIRONMENT_READY_SECONDS = 300.0
Environments = Callable[..., Coroutine[Any, Any, environment_service_pb2.EnvironmentDescriptor]]
