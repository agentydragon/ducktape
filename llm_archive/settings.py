"""Archiver settings from `LLM_ARCHIVE_*` environment variables.

S3 credentials come from boto3's standard `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`.
"""

from __future__ import annotations

from pathlib import Path

from pydantic import Field, field_validator
from pydantic_settings import BaseSettings, SettingsConfigDict


class Settings(BaseSettings):
    model_config = SettingsConfigDict(env_prefix="LLM_ARCHIVE_", frozen=True)

    s3_endpoint_url: str = Field(description="S3 API endpoint serving the source bucket.")
    bucket: str = Field(description="Source bucket.")
    prefix: str = Field(description="Key prefix whose children are `YYYY/MM/DD/` UTC day folders; ends in `/`.")
    label: str = Field(description="Archive name prefix: a day's archive is `<label>-YYYY-MM-DD`.")
    repository: Path = Field(description="Borg repository; created unencrypted if absent.")
    live_window_days: int = Field(ge=1, description="Days kept in the bucket; older archived days may be deleted.")
    delete_source: bool = Field(
        description="Delete verified, archived days older than the live window from the bucket."
    )

    @field_validator("prefix")
    @classmethod
    def _folder_prefix(cls, value: str) -> str:
        if not value.endswith("/"):
            raise ValueError(f"prefix must end in '/': {value=}")
        return value
