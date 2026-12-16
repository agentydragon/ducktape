"""Reviewed ActionGroup configuration shared by deployment synthesis and the Go service."""

from __future__ import annotations

from typing import Annotated, Literal

from google.protobuf import json_format
from mcp.types import ToolAnnotations
from pydantic import BaseModel, ConfigDict, Field, JsonValue, StringConstraints, field_serializer, model_validator

from agentplane.action_service import config_pb2
from agentplane.action_service.environments.binding import (
    SERVICE_PROFILE_PEERS as ENVIRONMENTS_SERVICE_PROFILE_PEERS,
    EnvironmentsExecutorBinding,
)
from agentplane.action_service.history.binding import (
    SERVICE_PROFILE_PEERS as HISTORY_SERVICE_PROFILE_PEERS,
    HistoryExecutorBinding,
)
from agentplane.action_service.orchestration_v1.binding import OrchestrationExecutorBinding
from agentplane.action_service.sandbox.binding import PodExecutorBinding
from agentplane.action_service.session_dispatcher.binding import (
    SERVICE_PROFILE_PEERS as SESSION_DISPATCHER_SERVICE_PROFILE_PEERS,
    SessionDispatcherExecutorBinding,
)

DELEGATED_CALLER_PEER_FIELD_BY_GROUP = {
    "environments": "session_delegation_dispatcher",
    "sessions": "session_delegation_dispatcher",
    "history": "session_delegation_history",
}

SERVICE_PROFILE_PEERS_BY_GROUP = {
    "environments": ENVIRONMENTS_SERVICE_PROFILE_PEERS,
    # Sessions calls only the Session Dispatcher: retained turns and completion status are History questions.
    "sessions": SESSION_DISPATCHER_SERVICE_PROFILE_PEERS,
    "history": HISTORY_SERVICE_PROFILE_PEERS,
}

EXECUTOR_BINDING_BY_GROUP = {
    "environments": EnvironmentsExecutorBinding,
    "sessions": SessionDispatcherExecutorBinding,
    "history": HistoryExecutorBinding,
}

_KEY = r"^[a-z][a-z0-9_-]*$"
Key = Annotated[str, StringConstraints(pattern=_KEY, min_length=1, max_length=200)]
PresentationContract = Annotated[str, StringConstraints(pattern=r"^[a-z][a-z0-9_]*\.[a-z][a-z0-9_]*$", max_length=200)]
DIRECT_TOOL_SEPARATOR = "__"


class ActionDefinition(BaseModel):
    """One namespaced Action's Agent-facing description and parameter contract."""

    model_config = ConfigDict(extra="forbid")

    description: str | None = Field(
        default=None,
        min_length=1,
        max_length=20_000,
        description="Tool description; some MCP servers write long ones. Omit only for an allowed_profiles-only "
        "override of an executor-generated Action.",
    )
    input_schema: dict[str, JsonValue] | None = Field(
        default=None,
        description="A small JSON-Schema-shaped parameter contract, opaque to this catalog. Submission "
        "validates against this advertised schema; execution re-checks the current backend schema.",
    )
    title: str | None = Field(default=None, description="Human-readable display name, as MCP tools carry one.")
    annotations: ToolAnnotations | None = Field(
        default=None,
        description="MCP behavior hints (read-only, destructive, idempotent, open-world). Advisory: they "
        "shape how a client presents the Action as a direct tool, never what the service allows.",
    )
    allowed_profiles: frozenset[Key] | None = Field(
        default=None,
        min_length=1,
        description="Execution profiles this Action accepts. Omit to retain its existing executor behavior; an empty "
        "set is invalid.",
    )

    direct_tool_profile_id: Key | None = Field(
        default=None, description="Allowed profile used by this Action's flat direct MCP tool."
    )

    @field_serializer("allowed_profiles")
    def _sorted_allowed_profiles(self, profiles: frozenset[str] | None) -> list[str] | None:
        return None if profiles is None else sorted(profiles)

    @model_validator(mode="after")
    def profile_override_has_no_duplicate_schema(self) -> ActionDefinition:
        if self.description is None and (
            self.allowed_profiles is None
            or self.input_schema is not None
            or self.title is not None
            or self.annotations is not None
        ):
            raise ValueError("omit description only for an allowed_profiles-only Action override")
        return self


class ExecutionProfile(BaseModel):
    """A service-configured authority context that Agents may select on profile-aware Actions."""

    model_config = ConfigDict(extra="forbid")

    mode: Literal["caller_identity", "action_service"]
    description: str = Field(min_length=1, max_length=2000)

    # CLEANUP(added 2026-12-16): Delete once producers build `config_pb2.ExecutionProfile` directly.
    def config(self) -> config_pb2.ExecutionProfile:
        return json_format.ParseDict(self.model_dump(mode="json"), config_pb2.ExecutionProfile())


class McpExecutorBinding(BaseModel):
    """Where an ActionGroup's Actions execute. Reviewed runtime configuration, not a live registry."""

    model_config = ConfigDict(extra="forbid")

    kind: Literal["mcp"] = "mcp"
    description: str = Field(
        min_length=1,
        max_length=2000,
        description="Agent-visible executor description, e.g. account/credential ownership.",
    )
    config: dict[str, JsonValue] = Field(
        default_factory=dict,
        description="Adapter-specific backend configuration (e.g. server address, account reference). "
        "Never projected to an Agent; excluded from every discovery view.",
    )

    presentation_binding_id: Key | None = None
    presentation_contracts: dict[Key, PresentationContract] | None = Field(default=None, min_length=1)

    @model_validator(mode="after")
    def presentation_binding(self) -> McpExecutorBinding:
        if (self.presentation_binding_id is None) != (self.presentation_contracts is None):
            raise ValueError("presentation_binding_id and presentation_contracts must be set together")
        return self


type ExecutorBinding = Annotated[
    McpExecutorBinding
    | PodExecutorBinding
    | OrchestrationExecutorBinding
    | EnvironmentsExecutorBinding
    | SessionDispatcherExecutorBinding
    | HistoryExecutorBinding,
    Field(discriminator="kind"),
]
"""Where a group's Actions run. `mcp` reaches a reviewed upstream server; `pod` runs in this
service, because the caller's own identity is what it acts as and an MCP hop would have to carry
that assertion over the wire; `orchestration_v1` runs in this service too, because it writes grants
for that same caller; `environments`, `session_dispatcher`, and `history` forward the admitted caller's verified
identity to their respective owning Session APIs.

A PEP 695 alias and not a bare `Annotated`, so the discriminator survives on the field's own
annotation: pydantic folds `Annotated` metadata into its `FieldInfo`, where a deployment rendering
this settings model (`util/settings_contract.py`) reads the annotation and would find a union it
cannot pick a member of.
"""


class ActionGroup(BaseModel):
    """The discovery and ownership unit: one executor binding, many namespaced child Actions."""

    model_config = ConfigDict(extra="forbid")

    title: str = Field(min_length=1, max_length=200)
    description: str = Field(min_length=1, max_length=2000)
    executor: ExecutorBinding
    available: bool = Field(default=True, description="Whether this group is currently offered to Agents.")
    actions: dict[Key, ActionDefinition] = Field(default_factory=dict)
    direct_tools: frozenset[Key] | None = Field(
        default=None,
        min_length=1,
        description="Actions of this group external Connections also see as MCP tools of their own, named "
        f"`<group>{DIRECT_TOOL_SEPARATOR}<action>`. Only these: a new upstream tool is never exposed unreviewed.",
    )
    hidden_actions: frozenset[Key] | None = Field(
        default=None,
        min_length=1,
        description="Previously offered Actions retained only so admitted requests can finish; hidden from new "
        "discovery and submission.",
    )

    @model_validator(mode="after")
    def direct_tool_profile_selection(self) -> ActionGroup:
        for name, action in self.actions.items():
            selected = action.direct_tool_profile_id
            direct = name in (self.direct_tools or ())
            allowed = action.allowed_profiles or ()
            if selected is not None and (not direct or selected not in allowed):
                raise ValueError(f"{name}: direct_tool_profile_id must select an allowed profile of a direct tool")
            if direct and len(allowed) > 1 and selected is None:
                raise ValueError(f"{name}: select a direct_tool_profile_id for the direct tool")
        return self

    @field_serializer("direct_tools")
    def _sorted_direct_tools(self, direct_tools: frozenset[str] | None) -> list[str] | None:
        # A set's iteration order follows per-process string hashing, and the manifest generator
        # writes this group into a ConfigMap that has to come out the same on every run.
        return None if direct_tools is None else sorted(direct_tools)

    @field_serializer("hidden_actions")
    def _sorted_hidden_actions(self, actions: frozenset[str] | None) -> list[str] | None:
        return None if actions is None else sorted(actions)

    # CLEANUP(added 2026-12-16): Delete this model, its Actions' and its executor bindings once producers build
    #   `config_pb2.ActionGroup` directly.
    def config(self) -> config_pb2.ActionGroup:
        """The group as config.proto holds it, with every default the model renders set explicitly."""
        return json_format.ParseDict(self.model_dump(mode="json"), config_pb2.ActionGroup())
