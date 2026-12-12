"""Action Service configuration contract shared by deployment synthesis and runtime."""

from __future__ import annotations

from collections.abc import Set
from typing import ClassVar, Literal, Self

from pydantic import BaseModel, ConfigDict, Field, field_serializer, field_validator, model_validator

from agentplane.action_service.catalog import (
    DELEGATED_CALLER_PEER_FIELD_BY_GROUP,
    EXECUTOR_BINDING_BY_GROUP,
    SERVICE_PROFILE_PEERS_BY_GROUP,
    ActionGroup,
    ExecutionProfile,
    Key,
)
from agentplane.action_service.mcp_settings import McpClientMetadataSettings, McpOAuthServer
from agentplane.action_service.orchestration_v1.binding import OrchestrationExecutorBinding
from agentplane.action_service.push_settings import WebPushSettings
from agentplane.identity.auth.listener import Listener
from agentplane.identity.operator.settings import OperatorOidcSettings
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    CENTRAL_SAMPLER_URI,
    HISTORY_SERVICE_URI,
    SANDBOX_CONTROLLER_URI,
    SESSION_DISPATCHER_URI,
    ClientTLS,
    PolicyServicePeer,
    ServiceSPIFFEID,
)

DEFAULT_DIRECT_WAIT_SECONDS = 30.0
DEFAULT_ARGUMENT_PATTERN_BUDGET_SECONDS = 1.0
_SESSION_EXECUTOR_BINDING_TYPES = tuple(EXECUTOR_BINDING_BY_GROUP.values())


class ServicePeer(BaseModel):
    """A gRPC service this one calls as its workload."""

    model_config = ConfigDict(extra="forbid", frozen=True)

    target: str = Field(min_length=1, description="gRPC host:port.")
    token_file: str = Field(default="", description="Projected token path; empty when the peer uses a service SVID.")
    request_timeout_s: float = Field(gt=0, allow_inf_nan=False)
    tls: ClientTLS | None = Field(
        default=None, description="Verify the peer SVID, optionally presenting the Action Service SVID."
    )

    @model_validator(mode="after")
    def caller_authentication(self) -> Self:
        if self.tls is not None:
            self.tls.validate_caller(self.token_file, ACTIONS_URI)
        elif not self.token_file:
            raise ValueError("a bearer token file or service SVID is required")
        return self


class EnvironmentServicePeer(ServicePeer):
    """Dedicated EnvironmentService endpoint on the Sandbox Controller."""

    @model_validator(mode="after")
    def controller_svid(self) -> Self:
        if self.tls is None or self.tls.server_uri != SANDBOX_CONTROLLER_URI:
            raise ValueError(f"environment_service.tls.server_uri must identify {SANDBOX_CONTROLLER_URI}")
        if not self.tls.uses_svid:
            raise ValueError("environment_service must present the Actions service SVID")
        return self


class Settings(BaseModel):
    """Complete non-secret deployment settings, read from a required YAML file."""

    config_file_env: ClassVar[str] = "AGENTPLANE_ACTIONS_CONFIG_FILE"
    database_url_env: ClassVar[str] = "AGENTPLANE_ACTIONS_DATABASE_URL"
    web_push_private_key_env: ClassVar[str] = "AGENTPLANE_ACTIONS_WEB_PUSH__PRIVATE_KEY_PEM"
    model_config = ConfigDict(extra="forbid", hide_input_in_errors=True)

    rpc: Listener = Field(description="The single gRPC listener and its explicitly enabled authentication methods.")
    service_readers: list[ServiceSPIFFEID] = Field(
        exclude_if=lambda value: not value,
        default_factory=list,
        description="Exact service SPIFFE IDs granted read-only request access.",
    )
    operator_services: list[ServiceSPIFFEID] = Field(
        exclude_if=lambda value: not value,
        default_factory=list,
        description="Exact service SPIFFE IDs allowed to carry separately verified operator ID tokens.",
    )
    connection_delegation_service: ServiceSPIFFEID | Literal[""] = Field(
        exclude_if=lambda value: not value,
        default="",
        description="Exact MCP edge service SPIFFE ID allowed to delegate Connection operations.",
    )
    session_delegation_service: ServiceSPIFFEID | Literal[""] = Field(
        exclude_if=lambda value: not value,
        default="",
        description="Exact Central Sampler service SPIFFE ID allowed to delegate Session operations.",
    )
    policy_namespace: str = Field(
        description="Kubernetes namespace whose PolicySets and PolicyBindings this service watches; "
        "it keeps a local policy index and derives its diagnostics from the rules used for admission."
    )
    policy_service: PolicyServicePeer = Field(
        description="PolicyService, the one source of every Identity this service reads outside orchestration_v1."
    )
    caller_service_account_namespaces: Set[str] = Field(
        default_factory=frozenset,
        exclude_if=lambda value: not value,
        description="Kubernetes namespaces whose workload SVIDs may be resolved through PolicyService; "
        "leave empty when this service accepts only service SVIDs and delegated service calls. "
        "It does not grant Action approval.",
    )
    direct_wait_seconds: float = Field(
        default=DEFAULT_DIRECT_WAIT_SECONDS,
        ge=0,
        allow_inf_nan=False,
        description="Maximum duration for orchestration_v1 Session operations.",
    )
    argument_pattern_budget_seconds: float = Field(
        default=DEFAULT_ARGUMENT_PATTERN_BUDGET_SECONDS,
        gt=0,
        allow_inf_nan=False,
        description="Bound on the regular-expression matches of one Action argument-schema validation; "
        "waiting behind other validations of the same schema is not counted.",
    )
    operator_oidc: OperatorOidcSettings | None = None
    action_groups: dict[Key, ActionGroup] = Field(
        default_factory=dict, description="Reviewed ActionGroup catalog, keyed by stable namespaced group key."
    )
    execution_profiles: dict[Key, ExecutionProfile] = Field(
        default_factory=dict,
        exclude_if=lambda profiles: not profiles,
        description="Service-configured authority contexts, keyed by the stable IDs Actions reference.",
    )
    mcp_servers: dict[Key, McpOAuthServer] = Field(default_factory=dict)
    mcp_client_metadata: McpClientMetadataSettings | None = None
    web_push: WebPushSettings | None = Field(default=None, description="Optional Web Push delivery identity.")
    session_dispatcher: ServicePeer | None = Field(
        default=None, description="Where orchestration_v1 groups send Session commands; set exactly when one exists."
    )
    history_service: ServicePeer | None = Field(
        default=None, description="Where orchestration_v1 groups read Sessions; set exactly when one exists."
    )
    session_delegation_dispatcher: ServicePeer | None = Field(
        default=None,
        description=(
            "Environment/Session Dispatcher peer carrying forwarded caller Identity for environments or sessions "
            "or orchestration caller_identity profiles."
        ),
    )
    session_service_dispatcher: ServicePeer | None = Field(
        default=None,
        description="Session Dispatcher peer called with the Actions service SVID for action_service profiles.",
    )
    session_service_history: ServicePeer | None = Field(
        default=None, description="History peer called with the Actions service SVID for action_service profiles."
    )
    environment_service: EnvironmentServicePeer | None = Field(
        default=None,
        description="Optional separate Sandbox Controller EnvironmentService endpoint; omission uses the configured Dispatcher peer.",
    )
    session_delegation_history: ServicePeer | None = Field(
        default=None,
        description=(
            "History peer carrying forwarded caller Identity for history groups or orchestration "
            "caller_identity profiles."
        ),
    )

    _serialize_namespaces = field_serializer("caller_service_account_namespaces", return_type=list[str])(sorted)

    @field_validator("action_groups", mode="before")
    @classmethod
    def resolve_deployed_executor_kinds(cls, value: object) -> object:
        """Read the same pinned ConfigMaps as the Go catalog during rollout."""
        if not isinstance(value, dict):
            return value
        groups = value.copy()
        for key in EXECUTOR_BINDING_BY_GROUP:
            group = groups.get(key)
            if not isinstance(group, dict):
                continue
            executor = group.get("executor")
            if isinstance(executor, dict) and executor.get("kind") == "session_delegation":
                kind = "session_dispatcher" if key == "sessions" else key
                groups[key] = group | {"executor": executor | {"kind": kind}}
        return groups

    @model_validator(mode="after")
    def action_profiles_are_configured(self) -> Self:
        profiles = self.execution_profiles
        for group_key, group in self.action_groups.items():
            expected_executor = EXECUTOR_BINDING_BY_GROUP.get(group_key)
            if isinstance(group.executor, _SESSION_EXECUTOR_BINDING_TYPES) and not isinstance(
                group.executor, expected_executor or ()
            ):
                raise ValueError(
                    f"action_groups.{group_key}.executor kind {group.executor.kind!r} does not match its group"
                )
            for action_key, action in group.actions.items():
                if action.allowed_profiles is None:
                    continue
                unknown = action.allowed_profiles.difference(profiles)
                if unknown:
                    raise ValueError(
                        f"action_groups.{group_key}.actions.{action_key}.allowed_profiles names unconfigured "
                        f"profiles: {sorted(unknown)}"
                    )
                if isinstance(group.executor, _SESSION_EXECUTOR_BINDING_TYPES):
                    supported = action_key in SERVICE_PROFILE_PEERS_BY_GROUP.get(group_key, {})
                elif isinstance(group.executor, OrchestrationExecutorBinding):
                    caller_identity_actions = {
                        "create_session",
                        "submit_input",
                        "interrupt_turn",
                        "change_model",
                        "change_reasoning_effort",
                        "get_session",
                        "list_sessions",
                        "read_turns",
                        "wait_for_turn",
                    }
                    supported = (
                        group_key == "orchestration_v1"
                        and action_key != "list_launch_presets"
                        and all(
                            profiles[profile_id].mode == "action_service" or action_key in caller_identity_actions
                            for profile_id in action.allowed_profiles
                        )
                    )
                else:
                    supported = False
                if not supported:
                    raise ValueError(
                        f"action_groups.{group_key}.actions.{action_key} does not have a profile-aware executor"
                    )
        return self

    @model_validator(mode="after")
    def action_service_profile_peers(self) -> Self:
        required = {
            peer
            for group_key, group in self.action_groups.items()
            if isinstance(group.executor, _SESSION_EXECUTOR_BINDING_TYPES)
            for action_key, action in group.actions.items()
            if any(
                self.execution_profiles[profile_id].mode == "action_service"
                for profile_id in action.allowed_profiles or ()
            )
            for peer in SERVICE_PROFILE_PEERS_BY_GROUP[group_key][action_key]
        }
        if "environment_service" in required and self.environment_service is None:
            raise ValueError("configure environment_service when an Action with an action_service profile calls it")
        for key, peer, server_uri in (
            ("session_service_dispatcher", self.session_service_dispatcher, SESSION_DISPATCHER_URI),
            ("session_service_history", self.session_service_history, HISTORY_SERVICE_URI),
        ):
            if (peer is not None) != (key in required):
                raise ValueError(f"configure {key} exactly when an Action with an action_service profile calls it")
            if peer is not None and (peer.tls is None or peer.tls.server_uri != server_uri or not peer.tls.uses_svid):
                raise ValueError(f"{key} must present the Actions SVID to {server_uri}")
        return self

    @model_validator(mode="after")
    def validate_service_trust(self) -> Settings:
        if self.session_delegation_service and self.session_delegation_service != CENTRAL_SAMPLER_URI:
            raise ValueError(f"session_delegation_service must be {CENTRAL_SAMPLER_URI}")
        if not any(auth.mode == "spiffe" for auth in self.rpc.auth):
            raise ValueError("rpc must configure TLS and spiffe client trust")
        self.policy_service.tls.validate_caller(None, ACTIONS_URI)
        return self

    @model_validator(mode="after")
    def shared_mcp_client_metadata(self) -> Settings:
        uses_shared_cimd = any(server.use_shared_cimd for server in self.mcp_servers.values())
        if uses_shared_cimd != (self.mcp_client_metadata is not None):
            raise ValueError("configure mcp_client_metadata exactly when an MCP server uses the shared CIMD")
        return self

    @model_validator(mode="after")
    def orchestration_peers(self) -> Settings:
        # Checks at synthesis what the service checks at startup (config.go validateOrchestration).
        orchestration = [
            group.executor
            for group in self.action_groups.values()
            if isinstance(group.executor, OrchestrationExecutorBinding)
        ]
        if any(binding.namespace != self.policy_namespace for binding in orchestration):
            raise ValueError(
                "an orchestration_v1 group launches in policy_namespace, where its launcher grants are read"
            )
        if (self.session_dispatcher is None, self.history_service is None) != (not orchestration, not orchestration):
            raise ValueError(
                "configure session_dispatcher and history_service exactly when an orchestration_v1 group calls them"
            )
        return self

    @model_validator(mode="after")
    def session_delegation_peers(self) -> Settings:
        required = {
            DELEGATED_CALLER_PEER_FIELD_BY_GROUP[group_key]
            for group_key, group in self.action_groups.items()
            if isinstance(group.executor, _SESSION_EXECUTOR_BINDING_TYPES)
            and not (group_key == "environments" and self.environment_service is not None)
        }
        if any(
            isinstance(group.executor, OrchestrationExecutorBinding)
            and any(
                self.execution_profiles[profile_id].mode == "caller_identity"
                for action in group.actions.values()
                for profile_id in action.allowed_profiles or ()
            )
            for group in self.action_groups.values()
        ):
            required.update({"session_delegation_dispatcher", "session_delegation_history"})
        peers = {
            "session_delegation_dispatcher": self.session_delegation_dispatcher,
            "session_delegation_history": self.session_delegation_history,
        }
        for key, peer in peers.items():
            if (peer is not None) != (key in required):
                raise ValueError(
                    f"configure {key} exactly when its executor group or an orchestration caller_identity profile "
                    "requires it"
                )
        return self
