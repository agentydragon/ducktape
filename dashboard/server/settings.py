"""Dashboard server configuration. Preserve the deployed environment names."""

from __future__ import annotations

from datetime import timedelta
from pathlib import Path

from pydantic import BaseModel, ConfigDict, Field, SecretStr, field_validator, model_validator
from pydantic_settings import BaseSettings, SettingsConfigDict


class CoinbaseCredentials(BaseModel):
    model_config = ConfigDict(hide_input_in_errors=True)

    api_key: SecretStr
    api_secret: SecretStr

    @field_validator("api_key", "api_secret")
    @classmethod
    def reject_empty_secret(cls, value: SecretStr) -> SecretStr:
        if not value.get_secret_value().strip():
            raise ValueError("Coinbase credentials must not be empty")
        return value


class DashboardSettings(BaseSettings):
    """Shared HTTP and sign-in settings plus spending storage, under the deployed prefix."""

    model_config = SettingsConfigDict(env_prefix="PLAID_SPEND_", env_nested_delimiter="__", hide_input_in_errors=True)

    database_url: str = Field(validation_alias="DATABASE_URL")
    host: str = "0.0.0.0"
    port: int = Field(default=8080, ge=1, le=65535)
    config_path: Path = Path("/etc/plaid-spend/spend-policy.yaml")
    coinbase: CoinbaseCredentials | None = None

    view_bearer_token: SecretStr | None = None

    api_oidc_issuer: str
    api_oidc_client_id: str
    api_oidc_discovered_issuer: str
    api_oidc_jwks_uri: str
    api_oidc_signing_algorithms: str = "RS256"
    web_oidc_issuer: str
    web_oidc_public_base_url: str
    web_oidc_client_id: SecretStr
    web_oidc_client_secret: SecretStr
    web_oidc_session_secret: SecretStr
    web_oidc_session_seconds: int = Field(default=28_800, gt=0)

    @property
    def api_signing_algorithms(self) -> tuple[str, ...]:
        return tuple(
            algorithm.strip() for algorithm in self.api_oidc_signing_algorithms.split(",") if algorithm.strip()
        )


class QuotaSettings(BaseSettings):
    """Runtime configuration sourced from the AIQUOTA_ environment variables."""

    model_config = SettingsConfigDict(env_prefix="AIQUOTA_", extra="ignore", hide_input_in_errors=True)

    api_bearer_token: SecretStr
    config_path: Path = Field(default=Path("/etc/aiquota/config.toml"), validation_alias="AIQUOTA_CONFIG")
    cache_ttl_seconds: int = Field(default=120, ge=0)
    cli_proxy_api_key: SecretStr | None = Field(default=None, validation_alias="AIQUOTA_CLIPROXY_API_KEY")
    openai_platform_token: SecretStr | None = None
    anthropic_platform_token: SecretStr | None = None
    clickhouse_url: str | None = None
    clickhouse_username: str = "aiquota_ingest"
    clickhouse_password: SecretStr | None = None
    clickhouse_database: str = "aiquota"
    clickhouse_raw_table: str = "raw_http_observations"
    poll_interval_seconds: int = Field(default=300, gt=0)
    history_interval_seconds: int = Field(default=3600, gt=0)

    @model_validator(mode="after")
    def validate_clickhouse(self) -> QuotaSettings:
        if self.clickhouse_url and self.clickhouse_password is None:
            raise ValueError("AIQUOTA_CLICKHOUSE_PASSWORD is required when AIQUOTA_CLICKHOUSE_URL is set")
        return self

    @property
    def cache_ttl(self) -> timedelta:
        return timedelta(seconds=self.cache_ttl_seconds)
