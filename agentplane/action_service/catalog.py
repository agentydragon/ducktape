"""Reviewed ActionGroup configuration shared by deployment synthesis and the Go service."""

from __future__ import annotations

from typing import Annotated, Literal

from mcp.types import ToolAnnotations
from pydantic import BaseModel, ConfigDict, Field, JsonValue, StringConstraints, field_serializer, model_validator

from agentplane.action_service.orchestration_v1.binding import OrchestrationExecutorBinding
from agentplane.action_service.sandbox.binding import PodExecutorBinding
from agentplane.action_service.session_delegation.binding import SessionDelegationExecutorBinding

_KEY = r"^[a-z][a-z0-9_-]*$"
Key = Annotated[str, StringConstraints(pattern=_KEY, min_length=1, max_length=200)]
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
        description="Execution profiles this Action accepts. Omit to retain its legacy executor behavior; an empty "
        "set is invalid.",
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
    title: str = Field(min_length=1, max_length=200)
    description: str = Field(min_length=1, max_length=2000)
    principal_description: str = Field(
        min_length=1,
        max_length=500,
        description="Agent-visible description of the principal used by this profile; never credential material.",
    )
    authorization_basis: str = Field(
        min_length=1,
        max_length=500,
        description="Agent- and operator-visible summary of the authorization check for this profile.",
    )
    requires_operator_decision: bool = Field(
        default=False, description="When true, existing auto-approval rules cannot decide a request using this profile."
    )

    @model_validator(mode="after")
    def privileged_profile_requires_operator(self) -> ExecutionProfile:
        if self.mode == "action_service" and not self.requires_operator_decision:
            raise ValueError("action_service profiles require an operator decision")
        return self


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


type ExecutorBinding = Annotated[
    McpExecutorBinding | PodExecutorBinding | OrchestrationExecutorBinding | SessionDelegationExecutorBinding,
    Field(discriminator="kind"),
]
"""Where a group's Actions run. `mcp` reaches a reviewed upstream server; `pod` runs in this
service, because the caller's own identity is what it acts as and an MCP hop would have to carry
that assertion over the wire; `orchestration_v1` runs in this service too, because it writes grants
for that same caller; `session_delegation` forwards the admitted caller's verified identity to the owning Session APIs.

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

    @field_serializer("direct_tools")
    def _sorted_direct_tools(self, direct_tools: frozenset[str] | None) -> list[str] | None:
        # A set's iteration order follows per-process string hashing, and the manifest generator
        # writes this group into a ConfigMap that has to come out the same on every run.
        return None if direct_tools is None else sorted(direct_tools)

    @field_serializer("hidden_actions")
    def _sorted_hidden_actions(self, actions: frozenset[str] | None) -> list[str] | None:
        return None if actions is None else sorted(actions)
