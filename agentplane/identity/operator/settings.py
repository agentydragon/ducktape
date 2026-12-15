"""Shared OIDC settings for operator tokens."""

from enum import StrEnum

from pydantic import BaseModel, ConfigDict

from agentplane.identity.operator import config_pb2


class OperatorTokenProfile(StrEnum):
    AUTHENTIK = "authentik"
    DEX = "dex"


class OperatorOidcSettings(BaseModel):
    # CLEANUP(added 2026-12-15): Delete this model once every service's settings come from its config.proto
    #   (agentplane/identity/operator/config.proto holds `OperatorOidc`); `config()` bridges until then.
    model_config = ConfigDict(extra="forbid", frozen=True)

    issuer: str
    audience: str
    jwks_uri: str
    token_profile: OperatorTokenProfile = OperatorTokenProfile.AUTHENTIK

    def config(self) -> config_pb2.OperatorOidc:
        return config_pb2.OperatorOidc(
            issuer=self.issuer, audience=self.audience, jwks_uri=self.jwks_uri, token_profile=self.token_profile
        )
