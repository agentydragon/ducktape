"""Action identifiers and the service-backed Action groups, shared by deployment synthesis and policies."""

from __future__ import annotations

from typing import Annotated

from pydantic import StringConstraints

from agentplane.action_service.api import executor_kind_pb2
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.history_service.api import history_service_pb2
from agentplane.thread_service.api import threads_pb2

# config.proto's settings.service_group rule pins each service-backed group to its executor kind.
EXECUTOR_KIND_BY_GROUP = {
    "environments": executor_kind_pb2.EXECUTOR_KIND_ENVIRONMENTS,
    "sessions": executor_kind_pb2.EXECUTOR_KIND_SESSION_DISPATCHER,
    "threads": executor_kind_pb2.EXECUTOR_KIND_THREADS,
    "history": executor_kind_pb2.EXECUTOR_KIND_HISTORY,
    "history_wait": executor_kind_pb2.EXECUTOR_KIND_HISTORY_WAIT,
}

# The service a grpc executor names for each group. Each sets its group key as `action_group`, which the App's
# renderers key by.
SERVICE_BY_GROUP = {
    "environments": environment_service_pb2.DESCRIPTOR.services_by_name["EnvironmentService"].full_name,
    "sessions": session_dispatcher_pb2.DESCRIPTOR.services_by_name["SessionDispatcherService"].full_name,
    "threads": threads_pb2.DESCRIPTOR.services_by_name["ThreadService"].full_name,
    "history": history_service_pb2.DESCRIPTOR.services_by_name["HistoryService"].full_name,
}

Key = Annotated[str, StringConstraints(pattern=r"^[a-z][a-z0-9_-]*$", min_length=1, max_length=200)]
