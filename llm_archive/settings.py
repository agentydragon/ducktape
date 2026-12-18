"""Archiver settings from `LLM_ARCHIVE_*` environment variables, one class per `cli` command.

S3 credentials come from boto3's standard `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`.
"""

from __future__ import annotations

from pathlib import Path

from pydantic import Field, field_validator
from pydantic_settings import BaseSettings, SettingsConfigDict


class _Source(BaseSettings):
    model_config = SettingsConfigDict(env_prefix="LLM_ARCHIVE_", frozen=True)

    s3_endpoint_url: str = Field(description="S3 API endpoint serving the source bucket.")
    bucket: str = Field(description="Source bucket.")
    prefix: str = Field(description="Key prefix to archive; ends in `/`.")
    repository: Path = Field(description="Borg repository; created unencrypted if absent.")
    delete_source: bool = Field(description="Delete archived objects from the bucket once they verify.")
    max_read_bytes_per_second: int = Field(
        ge=1,
        description=(
            "Cap on object bytes read from the bucket. Also bounds Borg's repository writes, which "
            "are its deduplicated, compressed input."
        ),
    )
    max_gets_per_second: int | None = Field(
        default=None,
        ge=1,
        description=(
            "Cap on object GETs started; unset means no cap. Small objects cost the source disk "
            "seeks more than bytes, which the byte cap barely slows."
        ),
    )

    @field_validator("prefix")
    @classmethod
    def _folder_prefix(cls, value: str) -> str:
        if not value.endswith("/"):
            raise ValueError(f"prefix must end in '/': {value=}")
        return value


class Settings(_Source):
    """`cli days`: `prefix`'s children are `YYYY/MM/DD/` UTC day folders, archived one per day;
    `delete_source` deletes only days older than the live window."""

    label: str = Field(description="Archive name prefix: a day's archive is `<label>-YYYY-MM-DD`.")
    live_window_days: int = Field(ge=1, description="Days kept in the bucket; older archived days may be deleted.")


class PrefixSettings(_Source):
    """`cli prefix`: everything under `prefix` goes into one archive. For a source that no longer
    receives writes: a later write makes deletion refuse."""

    archive: str = Field(description="Name of the single archive.")
