"""Environment Runtime's versioned file contract, shared by Pod and VM provisioning."""

from collections.abc import Mapping, Sequence
from pathlib import Path
from typing import Annotated, Literal, Self
from urllib.parse import urlsplit

from pydantic import (
    AnyHttpUrl,
    BaseModel,
    ConfigDict,
    Field,
    StrictBool,
    StrictFloat,
    StrictInt,
    StrictStr,
    field_validator,
    model_validator,
)

from agentplane.net.peertls.config import Security

CONFIG_DIRECTORY = "/run/agentplane/config"
CONFIG_FILE = f"{CONFIG_DIRECTORY}/environment-runtime.json"
LAUNCH_FILE = "/run/agentplane/sandbox/launch.json"
CA_BUNDLE = Path("/run/agentplane/trust/ca-certificates.crt")
JAVA_TRUST_STORE = "/run/agentplane/trust/ca-certificates.p12"
# Bound millisecond values before the Go loader converts them to signed nanosecond durations.
_MAX_DURATION_MS = (2**63 - 1) // 1_000_000
# Systemd takes an unsigned microsecond quota per second.
_MAX_SYSTEMD_CPU_QUOTA_MICROS = (2**64 - 1) // 10


class _RuntimeConfigModel(BaseModel):
    model_config = ConfigDict(extra="forbid", frozen=True, strict=True)


class SVIDEndpoint(_RuntimeConfigModel):
    server_uri: Literal["spiffe://agentplane/history-ingress"]
    proxy_address: str = Field(min_length=1, description="Local egress sidecar host:port for CONNECT.")

    @field_validator("proxy_address")
    @classmethod
    def proxy_host_port(cls, value: str) -> str:
        return _valid_host_port(value, "SVID proxy_address")


class Endpoint(_RuntimeConfigModel):
    target: str = Field(min_length=1, description="Service host:port.")
    bearer: str | None = Field(default=None, min_length=1, description="Bearer presented to a token platform route.")
    svid: SVIDEndpoint | None = None

    @model_validator(mode="after")
    def one_credential(self) -> Self:
        if (self.bearer is None) == (self.svid is None):
            raise ValueError("An endpoint requires exactly one of bearer and svid")
        return self


def _valid_host_port(value: str, field: str) -> str:
    try:
        parsed = urlsplit(f"//{value}")
        port = parsed.port
    except ValueError as error:
        raise ValueError(f"{field} must be host:port") from error
    if (
        not parsed.hostname
        or port is None
        or not 1 <= port <= 65535
        or parsed.username is not None
        or parsed.password is not None
        or parsed.path
        or parsed.query
        or parsed.fragment
    ):
        raise ValueError(f"{field} must be host:port")
    return value


class EnvironmentRuntimeControl(_RuntimeConfigModel):
    listen_address: str = Field(min_length=1, description="Environment Runtime gRPC listener host:port.")
    security: Security

    @field_validator("listen_address")
    @classmethod
    def valid_listen_address(cls, value: str) -> str:
        return _valid_host_port(value, "control.listen_address")


class ResourceLimits(_RuntimeConfigModel):
    """A cgroup-v2 budget; CPU quota is per fixed 100,000 microsecond period."""

    cpu_quota_micros: int = Field(gt=0, le=_MAX_SYSTEMD_CPU_QUOTA_MICROS)
    memory_max_bytes: int = Field(gt=0)
    pids_max: int = Field(gt=0)
    read_bps: int = Field(gt=0)
    write_bps: int = Field(gt=0)
    read_iops: int = Field(gt=0)
    write_iops: int = Field(gt=0)


class GuestResources(_RuntimeConfigModel):
    """VM size, enclosing systemd slice caps, and native service budgets."""

    guest_memory_bytes: int = Field(gt=0)
    guest_vcpu_count: int = Field(gt=0)
    os_reserve_bytes: int = Field(ge=0)
    service_memory_high_bytes: int = Field(gt=0)
    service_memory_max_bytes: int = Field(gt=0)
    service_cpu_quota_micros: int = Field(gt=0)
    service_pids_max: int = Field(gt=0)
    aggregate: ResourceLimits
    process: ResourceLimits
    executor: ResourceLimits | None = None
    executor_workload: ResourceLimits | None = None

    @model_validator(mode="after")
    def internally_consistent(self) -> GuestResources:
        if self.os_reserve_bytes >= self.guest_memory_bytes:
            raise ValueError("os_reserve_bytes must be smaller than guest_memory_bytes")
        if self.service_memory_high_bytes > self.service_memory_max_bytes:
            raise ValueError("service_memory_high_bytes must not exceed service_memory_max_bytes")
        if self.service_memory_max_bytes > self.guest_memory_bytes - self.os_reserve_bytes:
            raise ValueError("service_memory_max_bytes must leave the configured OS reserve")
        if self.aggregate.memory_max_bytes > self.service_memory_high_bytes:
            raise ValueError("aggregate memory max must not exceed service memory high")
        if self.aggregate.cpu_quota_micros > self.service_cpu_quota_micros:
            raise ValueError("aggregate CPU quota must not exceed service CPU quota")
        if self.aggregate.pids_max > self.service_pids_max:
            raise ValueError("aggregate PID max must not exceed service PID max")
        memory_headroom = self.service_memory_high_bytes - self.aggregate.memory_max_bytes
        pids_headroom = self.service_pids_max - self.aggregate.pids_max
        for name, limits in (("executor", self.executor), ("executor workload", self.executor_workload)):
            if limits is None:
                continue
            if limits.memory_max_bytes > memory_headroom:
                raise ValueError(f"{name} memory cap must fit within remaining service memory high")
            if limits.pids_max >= pids_headroom:
                raise ValueError(f"{name} PID cap must leave room for Environment Runtime and supervisors")
            if limits.cpu_quota_micros > self.service_cpu_quota_micros:
                raise ValueError(f"{name} CPU quota must fit within Environment Runtime service quota")
            memory_headroom -= limits.memory_max_bytes
            pids_headroom -= limits.pids_max
        if self.process.memory_max_bytes > self.aggregate.memory_max_bytes:
            raise ValueError("process memory max must not exceed aggregate memory max")
        if self.process.cpu_quota_micros > self.aggregate.cpu_quota_micros:
            raise ValueError("process CPU quota must not exceed aggregate CPU quota")
        if self.process.pids_max > self.aggregate.pids_max:
            raise ValueError("process PID max must not exceed aggregate PID max")
        if self.service_cpu_quota_micros > self.guest_vcpu_count * 100_000:
            raise ValueError("service CPU quota must not exceed guest vCPU capacity")
        if self.service_cpu_quota_micros % 1_000 != 0:
            raise ValueError("service CPU quota must convert to an integral systemd CPUQuota percent")
        return self


class EnvironmentVariables(_RuntimeConfigModel):
    """Inherited names are read first; explicit values take precedence."""

    inherit: Sequence[str] = Field(default_factory=list)
    values: Mapping[str, str] = Field(default_factory=dict)

    @model_validator(mode="after")
    def valid_names(self) -> EnvironmentVariables:
        if any(not name or "=" in name or "\0" in name for name in (*self.inherit, *self.values)):
            raise ValueError("environment names must be nonempty and contain neither '=' nor NUL")
        if any("\0" in value for value in self.values.values()):
            raise ValueError("environment values must not contain NUL")
        return self


class Harness(_RuntimeConfigModel):
    binary: str
    base_url: str
    token_env: str = Field(min_length=1, description="Environment Runtime variable containing the provider token.")

    @field_validator("base_url")
    @classmethod
    def valid_url(cls, value: str) -> str:
        url = AnyHttpUrl(value)
        if url.username is not None or url.password is not None or url.query or url.fragment or url.port == 0:
            raise ValueError("provider URL must not contain credentials, query, fragment, or port zero")
        return value.rstrip("/")

    @field_validator("binary")
    @classmethod
    def absolute_binary(cls, value: str) -> str:
        if not Path(value).is_absolute():
            raise ValueError("harness executable must be absolute")
        return value


CodexScalar = StrictBool | StrictInt | StrictFloat | StrictStr
CodexConfigValue = CodexScalar | list[CodexScalar]


class Codex(Harness):
    config: Mapping[str, CodexConfigValue] | None = Field(
        default=None,
        description=(
            "Codex config keys, as dotted paths to scalars or arrays of scalars, passed as `-c` overrides to the "
            "shared app-server. Keys Agentplane sets itself are rejected at startup."
        ),
    )
    turn_diff_notifications: bool | None = Field(
        default=None,
        description="Receive aggregate turn diff notifications on the shared app-server connection; omitted disables them.",
    )


class NativeExecutionLimits(_RuntimeConfigModel):
    max_sessions: int | None = Field(default=None, gt=0)
    max_processes_per_session: int | None = Field(default=None, gt=0)
    max_files_per_session: int | None = Field(default=None, gt=0)
    max_writes_per_process: int | None = Field(default=None, gt=0)
    max_processes: int | None = Field(default=None, gt=0)
    max_output_bytes_per_process: int | None = Field(default=None, gt=0)
    max_output_bytes: int | None = Field(default=None, gt=0)
    max_writes: int | None = Field(default=None, gt=0)
    max_read_bytes: int | None = Field(default=None, gt=0)
    max_stdin_queue_bytes_per_process: int | None = Field(default=None, gt=0)
    max_stdin_queue_bytes: int | None = Field(default=None, gt=0)
    max_stdin_queue_chunks_per_process: int | None = Field(default=None, gt=0)
    session_retention_seconds: int | None = Field(default=None, gt=0)
    process_retention_seconds: int | None = Field(default=None, gt=0)


class CodexProtocolLimits(_RuntimeConfigModel):
    max_message_bytes: int | None = Field(default=None, gt=0)
    max_concurrent_requests: int | None = Field(default=None, gt=0)
    max_open_files: int | None = Field(default=None, gt=0)
    max_buffered_http_bytes: int | None = Field(default=None, gt=0)
    max_walk_depth: int | None = Field(default=None, gt=0)
    max_walk_directories: int | None = Field(default=None, gt=0)
    max_walk_entries: int | None = Field(default=None, gt=0)
    max_walk_response_bytes: int | None = Field(default=None, gt=0)
    max_discovery_roots: int | None = Field(default=None, gt=0)
    max_discovery_depth: int | None = Field(default=None, gt=0)
    max_discovery_directories: int | None = Field(default=None, gt=0)
    max_discovery_entries: int | None = Field(default=None, gt=0)
    max_discovery_file_bytes: int | None = Field(default=None, gt=0)
    max_discovery_bundle_bytes: int | None = Field(default=None, gt=0)
    max_read_file_bytes: int | None = Field(default=None, gt=0)
    max_read_directory_entries: int | None = Field(default=None, gt=0)


class ExecutionLimits(_RuntimeConfigModel):
    native: NativeExecutionLimits | None = None
    codex: CodexProtocolLimits | None = None


class CompanionExecutorOwner(_RuntimeConfigModel):
    kind: Literal["companion"] = "companion"
    socket: str

    @field_validator("socket")
    @classmethod
    def absolute_socket(cls, value: str) -> str:
        if not Path(value).is_absolute():
            raise ValueError("companion ownership socket must be absolute")
        return value


class SystemdExecutorOwner(_RuntimeConfigModel):
    kind: Literal["systemd"] = "systemd"


class ExecutorShell(_RuntimeConfigModel):
    name: Literal["bash", "sh", "zsh"]
    path: str

    @field_validator("path")
    @classmethod
    def absolute_path(cls, value: str) -> str:
        if not Path(value).is_absolute():
            raise ValueError("executor shell path must be absolute")
        return value


class Executor(_RuntimeConfigModel):
    shell: ExecutorShell | None = None
    url: str
    owner: Annotated[CompanionExecutorOwner | SystemdExecutorOwner, Field(discriminator="kind")]
    placement: Literal["direct", "systemd"]
    implementation: Literal["native", "codex"] = "native"
    limits: ExecutionLimits | None = None

    @model_validator(mode="after")
    def valid_execution(self) -> Self:
        if self.implementation == "native" and self.shell is None:
            raise ValueError("executor shell is required for the native implementation")
        if self.implementation == "codex" and self.shell is not None:
            raise ValueError("executor shell is configurable only for the native implementation")
        if self.implementation == "codex" and self.limits is not None:
            raise ValueError("execution limits require the native implementation")
        if self.placement == "systemd":
            if self.implementation != "native":
                raise ValueError("systemd executor placement requires the native implementation")
            if not isinstance(self.owner, SystemdExecutorOwner):
                raise ValueError("systemd executor placement requires a systemd owner")
        return self

    @field_validator("url")
    @classmethod
    def loopback_endpoint(cls, value: str) -> str:
        endpoint = urlsplit(value)
        if (
            endpoint.scheme != "ws"
            or endpoint.hostname != "127.0.0.1"
            or not endpoint.port
            or endpoint.username is not None
            or endpoint.password is not None
            or endpoint.path
            or endpoint.query
            or endpoint.fragment
            or "?" in value
            or "#" in value
        ):
            raise ValueError("executor URL must be ws://127.0.0.1:<nonzero port>")
        return value


class PID1Environment(_RuntimeConfigModel):
    supervision: Literal["pid1"]
    executor: Executor | None = None

    @model_validator(mode="after")
    def valid_executor_owner(self) -> Self:
        if self.executor is not None and not isinstance(self.executor.owner, CompanionExecutorOwner):
            raise ValueError("PID 1 environment supervision requires a companion executor owner")
        return self


class SystemdEnvironment(_RuntimeConfigModel):
    supervision: Literal["systemd"]
    resources: GuestResources
    console_autologin: bool = False
    agent_uid: int = Field(ge=1, le=4_294_967_295)
    agent_gid: int = Field(ge=1, le=4_294_967_295)
    block_devices: Sequence[str] = Field(min_length=1)
    executor: Executor | None = None

    @model_validator(mode="after")
    def valid_supervision(self) -> SystemdEnvironment:
        if any(not Path(path).is_absolute() for path in self.block_devices):
            raise ValueError("block-device paths must be absolute")
        if self.executor is not None and not isinstance(self.executor.owner, SystemdExecutorOwner):
            raise ValueError("systemd environment supervision requires a systemd executor owner")
        if (self.executor is None) != (self.resources.executor is None):
            raise ValueError("executor endpoint and resource budget must be supplied together")
        systemd_placement = self.executor is not None and self.executor.placement == "systemd"
        if systemd_placement != (self.resources.executor_workload is not None):
            raise ValueError("systemd executor placement and executor workload budget must be supplied together")
        return self


class DebugCheckpoint(_RuntimeConfigModel):
    name: str = Field(min_length=1)
    command_id: str = Field(min_length=1)


class CodexReadiness(_RuntimeConfigModel):
    """Optional Codex startup windows; omitted values keep the Environment Runtime defaults."""

    exec_server_ready_timeout_ms: int | None = Field(default=None, gt=0, le=_MAX_DURATION_MS)
    exec_server_probe_timeout_ms: int | None = Field(default=None, gt=0, le=_MAX_DURATION_MS)
    exec_server_probe_interval_ms: int | None = Field(default=None, gt=0, le=_MAX_DURATION_MS)
    exec_server_dependency_timeout_ms: int | None = Field(default=None, gt=0, le=_MAX_DURATION_MS)
    app_server_start_timeout_ms: int | None = Field(default=None, gt=0, le=_MAX_DURATION_MS)
    app_server_initialize_timeout_ms: int | None = Field(default=None, gt=0, le=_MAX_DURATION_MS)


class Configuration(_RuntimeConfigModel):
    """All Environment Runtime policy supplied by its template, separate from Sandbox launch identity."""

    version: Literal[3]
    log_level: Literal["debug", "info", "warn", "error"] | None = Field(
        default=None,
        description="Runtime log threshold; omission keeps info. Debug includes journal failure caller stacks.",
    )
    session_reconcile_concurrency: int | None = Field(
        default=None,
        gt=0,
        description="Optional maximum concurrent Session COSI reconciliations; does not limit Session admission.",
    )
    state_dir: str
    workspace_root: str | None = None
    initialization_cwd: str
    control: EnvironmentRuntimeControl
    ingress: Endpoint
    model_config_target: str | None = Field(
        default=None, description="Local sidecar gRPC target for Claude model configuration."
    )
    platform_instructions: str = Field(min_length=1)
    environment_runtime_environment: EnvironmentVariables = Field(default_factory=EnvironmentVariables)
    harness_environment: EnvironmentVariables
    claude: Harness | None = None
    codex: Codex | None = None
    codex_readiness: CodexReadiness | None = None
    environment: Annotated[PID1Environment | SystemdEnvironment, Field(discriminator="supervision")]
    debug_checkpoint: DebugCheckpoint | None = None

    @model_validator(mode="after")
    def valid_configuration(self) -> Configuration:
        if self.model_config_target is not None:
            _valid_host_port(self.model_config_target, "model_config_target")
        if any(not Path(path).is_absolute() for path in (self.state_dir, self.initialization_cwd)):
            raise ValueError("state and initialization paths must be absolute")
        if self.workspace_root is not None and not Path(self.workspace_root).is_absolute():
            raise ValueError("workspace_root must be absolute when configured")
        if self.environment.executor is not None and self.codex is None:
            raise ValueError("executor requires Codex")
        return self
