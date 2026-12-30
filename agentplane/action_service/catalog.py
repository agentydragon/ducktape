"""Action identifiers and the service-backed Action groups, shared by deployment synthesis and policies."""

from __future__ import annotations

from typing import Annotated

from pydantic import StringConstraints

from agentplane.action_service.api import action_service_pb2
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.egress.api import egress_admin_pb2, egress_rules_pb2
from agentplane.history_service.api import history_service_pb2
from agentplane.policy.api import policy_service_pb2
from agentplane.thread_service.api import threads_pb2

# The service a grpc executor names for each group. Each sets its group key as `action_group`, which the App's
# renderers key by.
SERVICE_BY_GROUP = {
    "environments": environment_service_pb2.DESCRIPTOR.services_by_name["EnvironmentService"].full_name,
    "sessions": session_dispatcher_pb2.DESCRIPTOR.services_by_name["SessionDispatcherService"].full_name,
    "threads": threads_pb2.DESCRIPTOR.services_by_name["ThreadService"].full_name,
    "history": history_service_pb2.DESCRIPTOR.services_by_name["HistoryService"].full_name,
    "actions": action_service_pb2.DESCRIPTOR.services_by_name["ActionService"].full_name,
    "policy": policy_service_pb2.DESCRIPTOR.services_by_name["PolicyService"].full_name,
    "egress_rules": egress_rules_pb2.DESCRIPTOR.services_by_name["EgressRulesService"].full_name,
    "egress_admin": egress_admin_pb2.DESCRIPTOR.services_by_name["EgressAdminService"].full_name,
}

Key = Annotated[str, StringConstraints(pattern=r"^[a-z][a-z0-9_-]*$", min_length=1, max_length=200)]
