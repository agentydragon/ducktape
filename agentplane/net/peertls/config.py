"""TLS contracts and stable workload service identities shared across Agentplane clients."""

from pathlib import Path
from typing import Annotated, Final, Literal, Self
from urllib.parse import urlsplit

from pydantic import BaseModel, ConfigDict, Field, field_validator, model_validator

from agentplane.net.peertls import config_pb2

ACTIONS_URI: Final = "spiffe://agentplane/actions"
APP_URI: Final = "spiffe://agentplane/app"
POLICY_CONTROLLER_URI: Final = "spiffe://agentplane/policy-controller"
CENTRAL_SAMPLER_URI: Final = "spiffe://agentplane/central-sampler"
DOCS_URI: Final = "spiffe://agentplane/docs"
EGRESS_PROXY_URI: Final = "spiffe://agentplane/egress-proxy"
GATEWAY_SESSIONS_URI: Final = "spiffe://agentplane/sessions"
GATEWAY_RUNTIME_PROXY_URI: Final = "spiffe://agentplane/runtime-proxy"
HISTORY_SERVICE_URI: Final = "spiffe://agentplane/history-ingress"
LLM_INGRESS_URI: Final = "spiffe://agentplane/llm-ingress"
MCP_EDGE_URI: Final = "spiffe://agentplane/mcp-edge"
NOTIFICATIONS_URI: Final = "spiffe://agentplane/notifications"
SESSION_DISPATCHER_URI: Final = "spiffe://agentplane/session-dispatcher"
SANDBOX_CONTROLLER_URI: Final = "spiffe://agentplane/sandbox-controller"
CROSSPLANE_PROVIDER_AGENTPLANE_URI: Final = "spiffe://agentplane/crossplane-provider-agentplane"


# Service IDs never use the agent Identity workload grammar.
type ServiceSPIFFEID = Annotated[
    str,
    Field(
        pattern=r"^spiffe://agentplane/(app|docs|mcp-edge|sessions|runtime-proxy|environments|runner-gateway|sandbox-controller|egress-proxy|history-ingress|notifications|llm-ingress|session-dispatcher|actions|policy-controller|central-sampler|crossplane-provider-agentplane|system-test-runtime-proxy-reader)$"
    ),
]


class TLS(BaseModel):
    model_config = ConfigDict(extra="forbid", frozen=True, strict=True)

    cert_file: str | None = None
    key_file: str | None = None
    ca_file: str | None = None
    # Replaces `ca_file` for the client certificates this side verifies as a server.
    client_ca_file: str | None = None
    workload_api_socket: str | None = None

    @field_validator("cert_file", "key_file", "ca_file", "client_ca_file")
    @classmethod
    def absolute_path(cls, value: str | None) -> str | None:
        if value is not None and not Path(value).is_absolute():
            raise ValueError("Runner control TLS paths must be absolute")
        return value

    @field_validator("workload_api_socket")
    @classmethod
    def unix_socket_uri(cls, value: str | None) -> str | None:
        if value is None:
            return value
        endpoint = urlsplit(value)
        if (
            endpoint.scheme != "unix"
            or endpoint.netloc
            or not Path(endpoint.path).is_absolute()
            or endpoint.query
            or endpoint.fragment
            or value != f"unix://{endpoint.path}"
        ):
            raise ValueError("workload_api_socket must be a unix:///absolute/path URI")
        return value

    @model_validator(mode="after")
    def one_source(self) -> Self:
        files = (self.cert_file, self.key_file, self.ca_file)
        if self.workload_api_socket is not None:
            if any(path is not None for path in (*files, self.client_ca_file)):
                raise ValueError(
                    "workload_api_socket cannot be combined with cert_file, key_file, ca_file, or client_ca_file"
                )
        elif any(path is None for path in files):
            raise ValueError("cert_file, key_file, and ca_file are all required without workload_api_socket")
        return self

    def config(self) -> config_pb2.TLS:
        return config_pb2.TLS(
            cert_file=self.cert_file,
            key_file=self.key_file,
            ca_file=self.ca_file,
            client_ca_file=self.client_ca_file,
            workload_api_socket=self.workload_api_socket,
        )


class MTLS(BaseModel):
    model_config = ConfigDict(extra="forbid", frozen=True, strict=True)

    mode: Literal["mtls"] = "mtls"
    tls: TLS

    def config(self) -> config_pb2.Security:
        return config_pb2.Security(mode=self.mode, tls=self.tls.config())


class Insecure(BaseModel):
    model_config = ConfigDict(extra="forbid", frozen=True, strict=True)

    mode: Literal["insecure"] = "insecure"

    def config(self) -> config_pb2.Security:
        return config_pb2.Security(mode=self.mode)


Security = Annotated[MTLS | Insecure, Field(discriminator="mode")]


class ClientTLS(BaseModel):
    """Verify a backend SVID, optionally authenticating with a service SVID."""

    # CLEANUP(added 2026-12-15): Delete this model once every service's settings come from its config.proto
    #   (agentplane/net/peertls/config.proto holds the shared messages); `config()` bridges until then.

    model_config = ConfigDict(extra="forbid", frozen=True)

    ca_file: Path
    server_uri: str = Field(
        pattern=r"^spiffe://agentplane/(docs|runner-gateway|egress-proxy|history-ingress|notifications|llm-ingress|session-dispatcher|actions|policy-controller|central-sampler|mcp-edge|sandbox-controller)$"
    )
    cert_file: Path | None = None
    key_file: Path | None = None
    client_uri: ServiceSPIFFEID | None = None

    @model_validator(mode="after")
    def absolute_path(self) -> Self:
        if not self.ca_file.is_absolute():
            raise ValueError("client TLS requires an absolute ca_file")
        if self.uses_svid and (
            self.cert_file is None
            or self.key_file is None
            or self.client_uri is None
            or not self.cert_file.is_absolute()
            or not self.key_file.is_absolute()
        ):
            raise ValueError("service SVID requires absolute cert_file and key_file paths and a service client_uri")
        return self

    @property
    def uses_svid(self) -> bool:
        return any(value is not None for value in (self.cert_file, self.key_file, self.client_uri))

    def config(self) -> config_pb2.ClientTLS:
        return config_pb2.ClientTLS(
            ca_file=str(self.ca_file),
            server_uri=self.server_uri,
            cert_file=None if self.cert_file is None else str(self.cert_file),
            key_file=None if self.key_file is None else str(self.key_file),
            client_uri=self.client_uri,
        )

    def validate_caller(self, token_file: str | Path | None, client_uri: str) -> None:
        if self.uses_svid:
            if token_file:
                raise ValueError("service SVID and bearer token authentication cannot be combined")
            if self.client_uri != client_uri:
                raise ValueError(f"client_uri must be {client_uri!r}")
        elif not token_file:
            raise ValueError("a bearer token file or service SVID is required")


class PolicyServicePeer(BaseModel):
    """A service's `policy_service` block: PolicyService over mutual TLS with the service's SVID.

    Mirrors `identitycache.Peer`; each service's settings check `tls.client_uri` is its own.
    """

    # CLEANUP(added 2026-12-15): Delete this model once every service's settings come from its config.proto
    #   (agentplane/net/peertls/config.proto holds the shared messages); `config()` bridges until then.

    model_config = ConfigDict(extra="forbid", frozen=True)

    target: str = Field(min_length=1)
    tls: ClientTLS

    def config(self) -> config_pb2.PolicyServicePeer:
        return config_pb2.PolicyServicePeer(target=self.target, tls=self.tls.config())

    @model_validator(mode="after")
    def mutual_tls_to_policy_controller(self) -> Self:
        if not self.tls.uses_svid:
            raise ValueError("policy_service.tls requires the caller's service SVID")
        if self.tls.server_uri != POLICY_CONTROLLER_URI:
            raise ValueError(f"policy_service.tls.server_uri must be {POLICY_CONTROLLER_URI!r}")
        return self


class ServerTLSListener(BaseModel):
    """An additional gRPC listener serving a workload-CA server SVID and bearer-authenticated RPCs."""

    # CLEANUP(added 2026-12-15): Delete this model once every service's settings come from its config.proto
    #   (agentplane/net/peertls/config.proto holds the shared messages); `config()` bridges until then.

    model_config = ConfigDict(extra="forbid", frozen=True, strict=True)

    listen: str = Field(min_length=1)
    cert_file: Path
    key_file: Path
    client_ca_file: Path | None = None

    @field_validator("cert_file", "key_file", "client_ca_file")
    @classmethod
    def absolute_path(cls, value: Path | None) -> Path | None:
        if value is not None and not value.is_absolute():
            raise ValueError("server TLS certificate and key paths must be absolute")
        return value

    def config(self) -> config_pb2.ServerTLSListener:
        return config_pb2.ServerTLSListener(
            listen=self.listen,
            cert_file=str(self.cert_file),
            key_file=str(self.key_file),
            client_ca_file=None if self.client_ca_file is None else str(self.client_ca_file),
        )
