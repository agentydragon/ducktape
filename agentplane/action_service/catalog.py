"""Action identifiers and the service-backed Action groups' executors, shared by deployment synthesis and policies."""

from __future__ import annotations

from typing import Annotated

from pydantic import StringConstraints

from agentplane.action_service.api import executor_kind_pb2

VOLUME_ACTIONS = ("CreateVolume", "GetVolume", "ListVolumes", "DeleteVolume")
POOL_READ_ACTIONS = ("GetStoragePool", "ListStoragePools")
DIRECT_ENVIRONMENT_ACTIONS = ("CreateEnvironment", "DeleteEnvironment")

# config.proto's settings.service_group rule pins each service-backed group to its executor kind.
EXECUTOR_KIND_BY_GROUP = {
    "environments": executor_kind_pb2.EXECUTOR_KIND_ENVIRONMENTS,
    "sessions": executor_kind_pb2.EXECUTOR_KIND_SESSION_DISPATCHER,
    "threads": executor_kind_pb2.EXECUTOR_KIND_THREADS,
    "history": executor_kind_pb2.EXECUTOR_KIND_HISTORY,
    "history_wait": executor_kind_pb2.EXECUTOR_KIND_HISTORY_WAIT,
}

Key = Annotated[str, StringConstraints(pattern=r"^[a-z][a-z0-9_-]*$", min_length=1, max_length=200)]
