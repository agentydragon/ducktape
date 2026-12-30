"""Deploy-time Agent access-profile catalog."""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field, model_validator


class AccessProfile(BaseModel):
    """Configured identity profile ID retained on an Agent."""

    model_config = ConfigDict(extra="forbid")

    id: str = Field(min_length=1, pattern=r"^[a-z][a-z0-9_-]*$")


class ConsoleConfigFile(BaseModel):
    """Non-secret catalog of Agent access-profile identities."""

    model_config = ConfigDict(extra="forbid")

    access_profiles: list[AccessProfile] = Field(min_length=1)
    # CLEANUP(added 2026-11-07): Unused. Once every haku-console Pod runs an image where this is
    #   optional, stop setting it in cluster/cdk8s/haku/console_config.py; remove it here once every
    #   Pod reads a ConfigMap without it, because images reject unknown keys.
    default_access_profile_id: str | None = None

    @model_validator(mode="after")
    def _require_unique_identity(self) -> ConsoleConfigFile:
        profile_ids: set[str] = set()
        for profile in self.access_profiles:
            if profile.id in profile_ids:
                raise ValueError(f"duplicate access profile id {profile.id!r}")
            profile_ids.add(profile.id)
        return self
