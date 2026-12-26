"""Trusted provider code comes from local files. Owner preferences live in each Chrome profile."""

import json
from pathlib import Path
from typing import Annotated, Literal, Self

from pydantic import AnyHttpUrl, BaseModel, ConfigDict, Field, model_validator
from ruamel.yaml import YAML

type Name = Annotated[str, Field(pattern="^[a-z][a-z0-9-]{0,62}$")]


class _Settings(BaseModel):
    model_config = ConfigDict(extra="forbid", frozen=True, strict=True)


class DesktopTimeout(_Settings):
    idle_seconds: int = Field(default=600, gt=0)
    confirmation_seconds: int = Field(default=60, gt=0)


class ProfileConfig(_Settings):
    """Each profile owns one persistent Chrome directory."""

    # Older images reject unknown fields during a rolling upgrade.
    desktop_timeout: DesktopTimeout = Field(default=DesktopTimeout(), exclude_if=lambda t: t == DesktopTimeout())


class ProviderConfig(_Settings):
    url: AnyHttpUrl
    api_base: AnyHttpUrl
    module: Path = Field(strict=False)
    login_url: AnyHttpUrl | None = None


class ConnectionConfig(_Settings):
    profile: Name
    provider: Name
    enabled: bool = True
    allow_query: bool = Field(default=False, exclude_if=lambda enabled: not enabled)
    account_id: str | None = Field(default=None, min_length=1)
    timeout_seconds: int = Field(default=30, ge=1, le=300)


class Config(_Settings):
    profiles: dict[Name, ProfileConfig] = Field(min_length=1)
    providers: dict[Name, ProviderConfig]
    connections: dict[Name, ConnectionConfig]

    @model_validator(mode="after")
    def check_references(self) -> Self:
        for name, connection in self.connections.items():
            if connection.profile not in self.profiles:
                raise ValueError(f"Unknown profile {connection.profile} for connection {name}")
            if connection.provider not in self.providers:
                raise ValueError(f"Unknown provider {connection.provider} for connection {name}")
        return self


def load_config(path: Path) -> Config:
    yaml = YAML(typ="safe", pure=True)
    yaml.allow_duplicate_keys = False
    data = yaml.load(path)
    if yaml.version and tuple(yaml.version) != (1, 2):
        raise ValueError("Expected YAML 1.2")
    config = Config.model_validate(data)
    providers = {
        name: provider.model_copy(update={"module": path.parent / provider.module})
        for name, provider in config.providers.items()
    }
    return config.model_copy(update={"providers": providers})


class Observation(BaseModel):
    state: Literal["ready", "sign_in_needed", "challenge_required", "upstream_unavailable"]
    account_id: str | None = Field(alias="accountId", default=None, min_length=1, max_length=512)


class Preferences(BaseModel):
    running: bool = True
    reset_pending: bool = False
    paused: bool = False
    enabled: dict[str, bool] = Field(default_factory=dict)

    @classmethod
    def load(cls, path: Path) -> Preferences:
        return cls.model_validate_json(path.read_bytes()) if path.exists() else cls()

    def save(self, path: Path) -> None:
        temporary = path.with_suffix(".tmp")
        temporary.write_text(json.dumps(self.model_dump()))
        temporary.replace(path)
