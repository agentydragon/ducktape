"""Database configuration for production and test environments.

Database connection parameters come from the `PG*` environment variables (`props/.envrc` sets them on the host)
and must be present. Tests construct their own DatabaseConfig with per-test database names.
"""

from __future__ import annotations

import base64

import asyncpg
import psycopg2
from pydantic import Field
from pydantic_settings import BaseSettings, SettingsConfigDict
from sqlalchemy.engine import URL, make_url


class DatabaseConfig(BaseSettings):
    """Database connection configuration.

    Contains all fields needed for a PostgreSQL connection. Used by both
    host-side orchestrators and agents inside containers.

    Reads from PG* environment variables automatically via pydantic-settings.
    """

    model_config = SettingsConfigDict(env_prefix="PG", frozen=True, populate_by_name=True)

    host: str = Field(alias="PGHOST")
    port: int = Field(alias="PGPORT")
    database: str = Field(alias="PGDATABASE")
    user: str = Field(alias="PGUSER")
    password: str = Field(alias="PGPASSWORD")

    @property
    def basic_auth_token(self) -> str:
        """Base64-encoded user:password for HTTP Basic auth."""
        return base64.b64encode(f"{self.user}:{self.password}".encode()).decode()

    @property
    def url(self) -> str:
        """PostgreSQL connection URL with properly escaped components."""
        return URL.create(
            "postgresql",
            username=self.user,
            password=self.password,
            host=self.host,
            port=self.port,
            database=self.database,
        ).render_as_string(hide_password=False)

    @property
    def sqlalchemy_url(self) -> URL:
        """Use the psycopg2 driver required by the Props composite adapter."""
        return make_url(self.url).set(drivername="postgresql+psycopg2")

    def to_env_dict(self) -> dict[str, str]:
        """Convert connection config to PostgreSQL environment variables."""
        return {
            "PGHOST": self.host,
            "PGPORT": str(self.port),
            "PGDATABASE": self.database,
            "PGUSER": self.user,
            "PGPASSWORD": self.password,
        }

    def with_database(self, database: str) -> DatabaseConfig:
        """Return a copy with different database name."""
        return self.model_copy(update={"database": database})

    def with_user(self, username: str, password: str) -> DatabaseConfig:
        """Return a copy with different user credentials."""
        return self.model_copy(update={"user": username, "password": password})

    def psycopg2_connect(self) -> psycopg2.extensions.connection:
        """Connect to database using psycopg2."""
        return psycopg2.connect(
            host=self.host, port=self.port, dbname=self.database, user=self.user, password=self.password
        )

    async def asyncpg_connect(self) -> asyncpg.Connection[asyncpg.Record]:
        """Connect to database using asyncpg."""
        return await asyncpg.connect(self.url)
