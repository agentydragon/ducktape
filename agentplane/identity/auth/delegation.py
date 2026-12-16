"""Settings for service actors delegated to act on behalf of an Identity for named RPCs."""

from typing import Literal

from pydantic import BaseModel, ConfigDict, Field

from agentplane.identity.auth import delegation_pb2
from agentplane.net.peertls.config import ServiceSPIFFEID


class ServiceDelegator(BaseModel):
    model_config = ConfigDict(extra="forbid", frozen=True)
    spiffe_id: ServiceSPIFFEID
    connection_provenance: Literal[False] = False


class ServiceDelegation(BaseModel):
    # CLEANUP(added 2026-12-16): Delete these models once every service's settings come from its config.proto
    #   (agentplane/identity/auth/delegation.proto holds `ServiceDelegation`); `config()` bridges until then.
    model_config = ConfigDict(extra="forbid", frozen=True)
    actors: tuple[ServiceDelegator, ...] = Field(min_length=1)
    methods: tuple[str, ...] = Field(min_length=1)

    def config(self) -> delegation_pb2.ServiceDelegation:
        return delegation_pb2.ServiceDelegation(
            actors=[
                delegation_pb2.ServiceDelegator(
                    spiffe_id=actor.spiffe_id, connection_provenance=actor.connection_provenance
                )
                for actor in self.actors
            ],
            methods=self.methods,
        )
