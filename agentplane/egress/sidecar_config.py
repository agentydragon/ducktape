"""Authoring model for the Agentplane egress sidecar's Go process settings."""

from ipaddress import AddressValueError, IPv6Address
from pathlib import Path
from typing import ClassVar, Literal

from pydantic import BaseModel, ConfigDict, Field, field_validator

from agentplane.egress.platform_routes import PLATFORM_ROUTES_LISTEN_ADDRESS, PlatformRoutes

CONTAINER_NAME = "egress-sidecar"
READINESS_PATH = "/readyz"
READINESS_HOST = "0.0.0.0"
READINESS_PORT = 3129
READINESS_LISTEN_ADDRESS = f"{READINESS_HOST}:{READINESS_PORT}"
# Workload-facing port; the sidecar always CONNECTs centrally to postgres.agentplane.invalid:5432.
POSTGRES_LISTEN_PORT = 15432
POSTGRES_LISTEN_ADDRESS = f"127.0.0.1:{POSTGRES_LISTEN_PORT}"
RUNNER_TLS_MOUNT_PATH = "/run/agentplane/environment-runtime-tls"
# The workload CA alone, projected by the Sandbox Controller beside the runner's credential
# (`EnvironmentRuntimeWorkloadTrustFile` in agentplane/environments/internal/controller/environment_runtime_credential.go).
RUNNER_WORKLOAD_TRUST_FILE = Path(RUNNER_TLS_MOUNT_PATH) / "workload-ca.crt"
# Go stores durations as signed 64-bit nanosecond counts.
_MAX_TIMEOUT_SECONDS = (2**63 - 1) // 10**9
# The CONNECT helper reads one extra byte to detect an oversized refusal.
_MAX_CONNECT_REFUSAL_BODY_BYTES = 2**63 - 2


class SpiffeProxyAuth(BaseModel):
    """The workload SVID presented to the central proxy, the only hop authentication it accepts."""

    model_config = ConfigDict(extra="forbid", frozen=True, strict=True)

    mode: Literal["spiffe"] = "spiffe"
    cert_file: Path
    key_file: Path

    @field_validator("cert_file", "key_file")
    @classmethod
    def absolute_path(cls, value: Path) -> Path:
        if not value.is_absolute():
            raise ValueError("SPIFFE proxy authentication paths must be absolute")
        return value


class TLSProxyTransport(BaseModel):
    """mTLS to the central proxy, with explicit roots."""

    model_config = ConfigDict(extra="forbid", frozen=True, strict=True)

    mode: Literal["tls"] = "tls"
    ca_file: Path
    auth: SpiffeProxyAuth

    @field_validator("ca_file")
    @classmethod
    def absolute_path(cls, value: Path) -> Path:
        if not value.is_absolute():
            raise ValueError("proxy transport ca_file must be an absolute path")
        return value


class Proxy(BaseModel):
    """Central proxy endpoint, hop authentication, and connection transport."""

    model_config = ConfigDict(extra="forbid", frozen=True, strict=True)

    address: str = Field(description="Central proxy host:port.")
    transport: TLSProxyTransport = Field(description="mTLS to the proxy, presenting the workload SVID.")
    connect_handshake_timeout_seconds: int = Field(
        gt=0,
        le=_MAX_TIMEOUT_SECONDS,
        description="Time allowed for the CONNECT exchange after dialing the proxy. For TLS routes, a value above "
        "10 seconds also extends the overall setup budget.",
    )
    max_connect_refusal_body_bytes: int = Field(
        gt=0,
        le=_MAX_CONNECT_REFUSAL_BODY_BYTES,
        description="Maximum central proxy CONNECT refusal body the sidecar will read and relay.",
    )

    @field_validator("address")
    @classmethod
    def host_port(cls, value: str) -> str:
        if not value or any(character in value for character in "/\\?#@ \t\r\n"):
            raise ValueError("proxy address must be an exact host:port")
        if value.startswith("["):
            host, separator, port = value[1:].partition("]:")
            try:
                IPv6Address(host)
            except AddressValueError as error:
                raise ValueError("bracketed proxy address must contain an IPv6 host") from error
        else:
            host, separator, port = value.rpartition(":")
            if ":" in host:
                raise ValueError("IPv6 proxy addresses must use brackets")
        if not separator or not host or not port.isdecimal() or not 1 <= int(port) <= 65535:
            raise ValueError("proxy address must be an exact host:port")
        return value


class WorkloadRoute(BaseModel):
    """One HTTP origin reached over server-verified TLS through the central proxy."""

    model_config = ConfigDict(extra="forbid", frozen=True)

    upstream: str
    server_uri: str
    server_only: bool = Field(default=False, exclude_if=lambda value: not value)


class Settings(BaseModel):
    """The Go runtime reads the YAML file named by `AGENTPLANE_EGRESS_SIDECAR_CONFIG_FILE` and nothing
    else: no per-setting env variables and no flags."""

    model_config = ConfigDict(extra="forbid", strict=True)
    config_file_env: ClassVar[str] = "AGENTPLANE_EGRESS_SIDECAR_CONFIG_FILE"

    proxy: Proxy = Field(description="The central egress proxy hop.")
    read_header_timeout_seconds: int = Field(
        gt=0, le=_MAX_TIMEOUT_SECONDS, description="Time allowed to read each workload proxy request's headers."
    )
    idle_timeout_seconds: int = Field(
        gt=0, le=_MAX_TIMEOUT_SECONDS, description="Time a workload proxy connection can stay idle between requests."
    )
    workload_routes: dict[str, WorkloadRoute] = Field(
        default_factory=dict,
        description="Exact HTTP origin to service-owned SVID TLS through an opaque central CONNECT.",
    )
    platform_routes: PlatformRoutes = Field(
        default_factory=lambda: PlatformRoutes(listen_address=PLATFORM_ROUTES_LISTEN_ADDRESS),
        description="One local gRPC listener dispatching allowlisted service prefixes to isolated upstream "
        "connections and their own route authentication.",
    )
    listen_address: str = Field(
        default="127.0.0.1:3128", description="Address the runner container's HTTP(S)_PROXY names."
    )
    postgres_listen_address: str | None = Field(
        default=None,
        description="Optional raw PostgreSQL TCP listener; the sidecar opens a fixed authenticated central CONNECT.",
    )
    readiness_listen_address: str = Field(default=READINESS_LISTEN_ADDRESS, description="HTTP address serving /readyz.")

    @field_validator("postgres_listen_address")
    @classmethod
    def postgres_listener_address(cls, value: str | None) -> str | None:
        if value is None:
            return None
        if value.startswith("fd:"):
            descriptor = value.removeprefix("fd:")
            if descriptor.isdecimal() and int(descriptor) >= 3:
                return value
            raise ValueError("PostgreSQL listener must be a TCP host:port or inherited fd:N")
        if value.startswith("["):
            host, separator, port = value[1:].partition("]:")
            try:
                IPv6Address(host)
            except AddressValueError as error:
                raise ValueError("bracketed PostgreSQL listener must contain an IPv6 host") from error
        else:
            host, separator, port = value.rpartition(":")
            if ":" in host:
                raise ValueError("IPv6 PostgreSQL listener addresses must use brackets")
        if (
            not separator
            or not host
            or any(character in value for character in "/\\?#@ \t\r\n")
            or not port.isdecimal()
            or not 0 <= int(port) <= 65535
        ):
            raise ValueError("PostgreSQL listener must be an exact host:port")
        return value
