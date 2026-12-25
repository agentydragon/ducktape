"""Trusted provider code comes from local files. Only owner preferences go on the profile volume."""

import json
import re
from pathlib import Path
from typing import Literal

from pydantic import AnyHttpUrl, BaseModel, ConfigDict, Field, TypeAdapter

NAME = re.compile("[a-z][a-z0-9-]{0,62}")


class ConnectionConfig(BaseModel):
    model_config = ConfigDict(extra="forbid", frozen=True)
    profile: str
    url: AnyHttpUrl
    api_base: AnyHttpUrl
    module: Path
    login_url: AnyHttpUrl | None = None
    enabled: bool = True
    account_id: str | None = Field(default=None, min_length=1)
    timeout_seconds: int = Field(default=30, ge=1, le=300)


class Observation(BaseModel):
    state: Literal["ready", "sign_in_needed", "challenge_required", "upstream_unavailable"]
    account_id: str | None = Field(alias="accountId", default=None, min_length=1, max_length=512)


def load_connections(path: Path) -> dict[str, ConnectionConfig]:
    configs = TypeAdapter(dict[str, ConnectionConfig]).validate_json(path.read_bytes())
    return {name: cfg.model_copy(update={"module": path.parent / cfg.module}) for name, cfg in configs.items()}


class Preferences(BaseModel):
    paused: bool = False
    manual_login: str | None = None
    enabled: dict[str, bool] = Field(default_factory=dict)
    accounts: dict[str, str] = Field(default_factory=dict)

    @classmethod
    def load(cls, path: Path) -> Preferences:
        return cls.model_validate_json(path.read_bytes()) if path.exists() else cls()

    def save(self, path: Path) -> None:
        temporary = path.with_suffix(".tmp")
        temporary.write_text(json.dumps(self.model_dump()))
        temporary.replace(path)
