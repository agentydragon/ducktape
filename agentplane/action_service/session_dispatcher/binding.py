"""Reviewed executor binding for Session Dispatcher Actions."""

from __future__ import annotations

from typing import Literal

from pydantic import BaseModel, ConfigDict, Field

SERVICE_PROFILE_PEERS = {
    "create": {"environment_service", "session_service_dispatcher"},
    **{
        name: {"session_service_dispatcher"}
        for name in (
            "submit_input",
            "interrupt_turn",
            "change_model",
            "change_reasoning_effort",
            "cancel_input",
            "get_session",
            "list_sessions",
            "get_dispatch",
        )
    },
}


class SessionDispatcherExecutorBinding(BaseModel):
    """An executor that calls the owning Session Dispatcher under the Action's selected profile."""

    model_config = ConfigDict(extra="forbid", frozen=True)

    kind: Literal["session_dispatcher"] = "session_dispatcher"
    description: str = Field(
        min_length=1, max_length=2000, description="Which execution authorities this executor can use."
    )
