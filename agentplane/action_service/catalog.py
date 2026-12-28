"""Action identifiers and the service-backed Action groups' executors, shared by deployment synthesis and policies."""

from __future__ import annotations

from typing import Annotated

from pydantic import StringConstraints

from agentplane.action_service.api import executor_kind_pb2

VOLUME_ACTIONS = ("create_volume", "get_volume", "list_volumes", "delete_volume")
POOL_READ_ACTIONS = ("get_storage_pool", "list_storage_pools")
DIRECT_ENVIRONMENT_ACTIONS = ("create", "delete")

# The service peers each Action of a service-backed group calls under an action_service profile.
SERVICE_PROFILE_PEERS_BY_GROUP: dict[str, dict[str, set[str]]] = {
    "environments": {
        name: {"environment_service"}
        for name in ("list", "get", "resume", *VOLUME_ACTIONS, *POOL_READ_ACTIONS, *DIRECT_ENVIRONMENT_ACTIONS)
    },
    # Sessions calls only the Session Dispatcher: retained turns and completion status are History questions.
    "sessions": {
        "create": {"environment_service", "session_service_dispatcher"},
        **{
            name: {"session_service_dispatcher"}
            for name in (
                "submit_input",
                "interrupt_turn",
                "change_model",
                "change_reasoning_effort",
                "cancel_dispatch",
                "get_session",
                "list_sessions",
                "get_dispatch",
            )
        },
    },
    "threads": {name: set() for name in ("read_thread", "read_message", "post_message", "edit_message")},
    "history": {
        name: {"session_service_history"}
        for name in ("get_session_summary", "read_session_events", "list_session_turns", "wait_for_turn")
    },
}

# config.proto's settings.service_group rule pins each service-backed group to its executor kind.
EXECUTOR_KIND_BY_GROUP = {
    "environments": executor_kind_pb2.EXECUTOR_KIND_ENVIRONMENTS,
    "sessions": executor_kind_pb2.EXECUTOR_KIND_SESSION_DISPATCHER,
    "threads": executor_kind_pb2.EXECUTOR_KIND_THREADS,
    "history": executor_kind_pb2.EXECUTOR_KIND_HISTORY,
}

Key = Annotated[str, StringConstraints(pattern=r"^[a-z][a-z0-9_-]*$", min_length=1, max_length=200)]
