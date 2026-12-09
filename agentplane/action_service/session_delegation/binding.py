"""Reviewed configuration for Actions on Environments, Sessions, and retained History."""

from __future__ import annotations

from typing import Literal

from pydantic import BaseModel, ConfigDict, Field

# Each supported Action and the direct peer settings its service profile calls.
SESSION_DELEGATION_PEERS = {
    "environments": {name: {"environment_service"} for name in ("list", "get", "resume")},
    "sessions": {
        **{
            name: {"environment_service", "session_service_dispatcher"}
            for name in ("create", "submit_input", "interrupt_turn", "change_model", "change_reasoning_effort")
        },
        **{name: {"session_service_dispatcher", "session_service_history"} for name in ("get", "observe_input")},
        **{
            name: {"session_service_dispatcher"}
            for name in ("cancel_input", "get_session", "list_sessions", "get_dispatch")
        },
        "read_turns": {"session_service_history"},
    },
    "history": {"get_session_summary": {"session_service_history"}, "read_session_events": {"session_service_history"}},
}


class SessionDelegationExecutorBinding(BaseModel):
    """An executor that calls the owning APIs under the execution profile selected for the Action."""

    model_config = ConfigDict(extra="forbid", frozen=True)

    kind: Literal["session_delegation"] = "session_delegation"
    description: str = Field(
        min_length=1, max_length=2000, description="Which execution authorities this executor can use."
    )
