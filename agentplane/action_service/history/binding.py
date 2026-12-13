"""Reviewed executor binding for retained History Actions."""

from __future__ import annotations

from typing import Literal

from pydantic import BaseModel, ConfigDict, Field

SERVICE_PROFILE_PEERS = {
    name: {"session_service_history"}
    for name in ("get_session_summary", "read_session_events", "read_turns", "wait_for_turn")
}


class HistoryExecutorBinding(BaseModel):
    """An executor that calls the owning History API under the Action's selected profile."""

    model_config = ConfigDict(extra="forbid", frozen=True)

    kind: Literal["history"] = "history"
    description: str = Field(
        min_length=1, max_length=2000, description="Which execution authorities this executor can use."
    )
