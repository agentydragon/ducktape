"""Authentication allowlist and transport settings for a service listener."""

from pathlib import Path
from typing import Annotated, Literal, Self

from pydantic import BaseModel, ConfigDict, Field, model_validator

from agentplane.identity.auth import listener_pb2


class TLS(BaseModel):
    model_config = ConfigDict(extra="forbid")

    cert_file: Path
    key_file: Path

    @model_validator(mode="after")
    def absolute_paths(self) -> Self:
        if not self.cert_file.is_absolute() or not self.key_file.is_absolute():
            raise ValueError("tls requires absolute cert_file and key_file paths")
        return self


class SPIFFEAuth(BaseModel):
    model_config = ConfigDict(extra="forbid")

    mode: Literal["spiffe"] = "spiffe"
    ca_file: Path

    @model_validator(mode="after")
    def absolute_path(self) -> Self:
        if not self.ca_file.is_absolute():
            raise ValueError("spiffe requires an absolute ca_file")
        return self


class Listener(BaseModel):
    # CLEANUP(added 2026-12-15): Delete this model once every service's settings come from its config.proto
    #   (agentplane/identity/auth/listener.proto holds `Listener`); `config()` bridges until then.
    model_config = ConfigDict(extra="forbid")

    listen_address: str = Field(min_length=1)
    tls: TLS | None = None
    auth: list[Annotated[SPIFFEAuth, Field(discriminator="mode")]] = Field(min_length=1)

    @model_validator(mode="after")
    def authentication_modes(self) -> Self:
        modes = [method.mode for method in self.auth]
        if len(set(modes)) != len(modes):
            raise ValueError("duplicate authentication mode")
        if "spiffe" in modes and self.tls is None:
            raise ValueError("spiffe requires tls")
        return self

    def config(self) -> listener_pb2.Listener:
        return listener_pb2.Listener(
            listen_address=self.listen_address,
            tls=None
            if self.tls is None
            else listener_pb2.TLS(cert_file=str(self.tls.cert_file), key_file=str(self.tls.key_file)),
            auth=[listener_pb2.Auth(mode=method.mode, ca_file=str(method.ca_file)) for method in self.auth],
        )
