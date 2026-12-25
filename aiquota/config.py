from __future__ import annotations

import tomllib
from pathlib import Path

from platformdirs import user_config_dir
from pydantic import BaseModel, Field, SecretStr, model_validator

CONFIG_DIR = Path(user_config_dir("aiquota"))
DEFAULT_CONFIG_PATH = CONFIG_DIR / "config.toml"


class AnthropicPlatformSettings(BaseModel):
    enabled: bool = False
    url: str | None = None
    token_path: Path | None = None


class ClaudeSettings(BaseModel):
    enabled: bool = True
    credentials_path: Path = Path.home() / ".claude" / ".credentials.json"


class CodexSettings(BaseModel):
    enabled: bool = True
    auth_path: Path = Path.home() / ".codex" / "auth.json"


class OpenAIPlatformAccountSettings(BaseModel):
    url: str
    label: str | None = None


class OpenAIPlatformSettings(BaseModel):
    enabled: bool = False
    url: str | None = None
    token_path: Path | None = None
    # Keys identify the configured session instances, not upstream account IDs.
    accounts: dict[str, OpenAIPlatformAccountSettings] = Field(default_factory=dict)

    @model_validator(mode="after")
    def validate_accounts(self) -> OpenAIPlatformSettings:
        if self.accounts and self.url:
            raise ValueError("configure either the OpenAI Platform URL or accounts, not both")
        if any(not key.strip() for key in self.accounts):
            raise ValueError("OpenAI Platform session names must not be empty")
        urls = [account.url.rstrip("/") for account in self.accounts.values()]
        if len(urls) != len(set(urls)):
            raise ValueError("OpenAI Platform accounts must use distinct proxy URLs")
        return self


class ZaiSettings(BaseModel):
    enabled: bool = True
    # No sensible default — user must point this at a file containing the key.
    api_key_path: Path | None = None


class CLIProxyAPISettings(BaseModel):
    """Connection settings for the shared CLIProxyAPI integration."""

    url: str | None = None


class RemoteAPISettings(BaseModel):
    """Optional remote aiquota API used by local clients."""

    url: str | None = None
    bearer_token: SecretStr | None = None


class PollingSettings(BaseModel):
    """Server polling policy. Unset intervals use the deployment settings."""

    poll_interval_seconds: int | None = Field(default=None, gt=0)
    history_interval_seconds: int | None = Field(default=None, gt=0)
    cache_ttl_seconds: int | None = Field(default=None, ge=0)
    refresh_on_read: bool = True


class AccountMetadata(BaseModel):
    """Optional owner-supplied labels for a provider account."""

    label: str | None = None
    tier: str | None = None


class Config(BaseModel):
    """AIQuota client, server polling, and provider configuration.

    Each provider section in the TOML maps to its typed settings class:

        [cli_proxy_api]
        url = "http://cli-proxy-api:8317/v0/management"

        [remote_api]
        url = "https://dashboard.allegedly.works"
        bearer_token = "<quota read credential for standalone use>"

        [claude]
        credentials_path = "/some/path/.credentials.json"

        [codex]
        enabled = false

        [zai]
        api_key_path = "~/.config/zai/api_key"
    """

    cli_proxy_api: CLIProxyAPISettings = Field(default_factory=CLIProxyAPISettings)
    remote_api: RemoteAPISettings = Field(default_factory=RemoteAPISettings)
    polling: PollingSettings = Field(default_factory=PollingSettings)
    # Keys are "provider:<provider account id>"; no local account ID is minted.
    accounts: dict[str, AccountMetadata] = Field(default_factory=dict)
    claude: ClaudeSettings = Field(default_factory=ClaudeSettings)
    codex: CodexSettings = Field(default_factory=CodexSettings)
    openai_platform: OpenAIPlatformSettings = Field(default_factory=OpenAIPlatformSettings)
    anthropic_platform: AnthropicPlatformSettings = Field(default_factory=AnthropicPlatformSettings)
    zai: ZaiSettings = Field(default_factory=ZaiSettings)


def load(path: Path) -> Config:
    return Config.model_validate(tomllib.loads(path.read_text()))
