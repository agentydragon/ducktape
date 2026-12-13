"""Shared fixtures for haku/console tests: a real Postgres (testcontainer) and a TestClient
over the console app wired to it.

Postgres is required by the console (operator identity + browser login flow), so every test that
builds the app runs against a fresh per-test database. `db_url` is a pristine empty database (used by
the migration tests, which drive alembic themselves); `migrated_db_url` is a fresh clone of a
session-scoped database upgraded to head (used by everything else, including `make_client`).

This file is expensive to *import*, not just to use: `create_app` drags in the whole composition
root, which pytest pays at collection for every test under `haku/console/` whose target depends on
`//haku/console:conftest` — fixtures nobody requested included. So a subpackage of leaf tests that
uses none of these fixtures should leave the dep off (see `tools/BUILD.bazel`).
"""

from __future__ import annotations

from collections.abc import AsyncGenerator, Callable, Iterator
from contextlib import contextmanager
from pathlib import Path
from typing import Any

import pytest
from fastapi.testclient import TestClient
from pydantic import SecretStr
from sqlalchemy.ext.asyncio import AsyncEngine, AsyncSession, async_sessionmaker, create_async_engine

from haku.console.app import create_app
from haku.console.config import OperatorIdentityConfig, OperatorOidcConfig
from haku.console.database_migrate import apply_migrations
from haku.console.identity import operator_auth
from haku.console.settings import Settings
from testing.postgres import DatabaseClones, PostgresDatabaseTemplate
from testing.postgres_fixtures import (
    database_clones,
    database_names,
    postgres_admin_url,
    postgres_container,
    postgres_image,
)
from testing.sqlalchemy_engines import managed_async_engine

# TestClient drives the app over httpx, imported inside starlette; gazelle cannot see it.
# gazelle:include_dep @pypi//httpx

# Fixtures hand out postgresql+psycopg:// and postgresql+asyncpg:// URLs; SQLAlchemy
# loads both dialects at runtime, so gazelle cannot see either dependency.
# gazelle:include_dep @pypi//asyncpg
# gazelle:include_dep @pypi//psycopg

TEST_OPERATOR_OIDC = OperatorOidcConfig(
    issuer="https://auth.test/application/o/haku-console/",
    client_id="console",
    client_secret=SecretStr("client-secret"),
    session_secret=SecretStr("test-operator-session-secret"),
)
TEST_OPERATOR_IDENTITY = OperatorIdentityConfig(trust_domain="auth.test/authentik-user-id/v1")


class StubOAuth:
    """The authlib registry at `/auth/callback`, doubling as its Authentik client: the code exchange
    returns the given claims as `userinfo`, or raises the given `OAuthError`."""

    def __init__(self, outcome: dict[str, str] | operator_auth.OAuthError) -> None:
        self._outcome = outcome

    def create_client(self, _name: str) -> StubOAuth:
        return self

    async def authorize_access_token(self, _request: object) -> dict[str, object]:
        if isinstance(self._outcome, operator_auth.OAuthError):
            raise self._outcome
        return {"userinfo": self._outcome}


def console_settings(migrated_db_url: str, tmp_path: Path, **overrides: Any) -> Settings:
    """Load the same profile catalog for TestClient and real HTTP server tests."""
    config = tmp_path / "console_default.yaml"
    config.write_text("access_profiles: [{id: no_auto_approval}]\ndefault_access_profile_id: no_auto_approval\n")
    defaults: dict[str, Any] = {
        "config_file": config,
        "haku_ui_url": "https://haku-ui.test",
        "auth_origin": "https://auth.test",
        "database_url": SecretStr(migrated_db_url),
        "public_base_url": "https://haku.test",
        "operator_oidc": TEST_OPERATOR_OIDC,
        "operator_identity": TEST_OPERATOR_IDENTITY,
    }
    defaults.update(overrides)
    return Settings(**defaults)


@pytest.fixture(scope="session")
def empty_database_template(postgres_admin_url: str) -> Iterator[PostgresDatabaseTemplate]:
    """Migration tests clone this pristine empty database."""
    with PostgresDatabaseTemplate(postgres_admin_url, "haku_console_empty_template") as template:
        yield template


@pytest.fixture
def db_url(empty_database_template: PostgresDatabaseTemplate, database_clones: DatabaseClones) -> str:
    """A pristine, empty per-test database (no migrations)."""
    return database_clones.clone(empty_database_template, drivername="postgresql+asyncpg")


@pytest.fixture(scope="session")
def migrated_database_template(postgres_admin_url: str) -> Iterator[PostgresDatabaseTemplate]:
    """Migrate once, then provide isolated clones to runtime tests."""
    with PostgresDatabaseTemplate(postgres_admin_url, "haku_console_template") as template:
        apply_migrations(template.url)
        yield template


@pytest.fixture
def migrated_db_url(migrated_database_template: PostgresDatabaseTemplate, database_clones: DatabaseClones) -> str:
    """A fresh writable clone at head; the app still runs its normal startup schema check."""
    return database_clones.clone(migrated_database_template, drivername="postgresql+asyncpg")


@pytest.fixture
async def migrated_engine(migrated_db_url: str) -> AsyncGenerator[AsyncEngine]:
    """A shared async engine for tests that need direct database access.

    The fixture owns disposal so tests can share the same pool without leaking one engine per
    helper call.
    """
    async with managed_async_engine(create_async_engine(migrated_db_url, pool_pre_ping=True)) as engine:
        yield engine


@pytest.fixture
def migrated_sessions(migrated_engine: AsyncEngine) -> async_sessionmaker[AsyncSession]:
    """Sessionmaker bound to the shared migrated test engine."""
    return async_sessionmaker(migrated_engine, expire_on_commit=False)


@pytest.fixture
def make_client(migrated_db_url: str, tmp_path: Path) -> Callable[..., TestClient]:
    """Build a TestClient with a migrated database and optional Settings overrides."""

    def _make(**settings_overrides: Any) -> TestClient:
        settings = console_settings(migrated_db_url, tmp_path, **settings_overrides)
        app = create_app(settings)
        # When the session cookie is Secure (https public_base_url → https_only), drive the client
        # over https so the middleware's re-signed cookie is retained and resent across requests.
        https = settings.public_base_url.startswith("https://")
        return TestClient(app, base_url="https://testserver" if https else "http://testserver")

    return _make


@pytest.fixture
def client(make_operator_client: Callable[..., Any]) -> Iterator[TestClient]:
    with make_operator_client() as c:
        yield c


@pytest.fixture
def make_operator_client(make_client: Callable[..., Any]) -> Callable[..., Any]:
    """Let the callback resolve the identity and issue the session. Only stub the code exchange."""

    @contextmanager
    def _make(**settings_overrides: Any) -> Iterator[TestClient]:
        with make_client(**settings_overrides) as c:
            settings = c.app.state.settings
            claims = {
                "iss": settings.operator_oidc.issuer,
                "sub": "operator-sub",
                "preferred_username": "operator@example.com",
            }
            with pytest.MonkeyPatch.context() as patch:
                patch.setattr(c.app.state, "operator_oauth", StubOAuth(claims))
                response = c.get("/auth/callback", follow_redirects=False)
                assert response.status_code == 303, response.text
            c.headers["Origin"] = settings.public_base_url.rstrip("/")
            yield c

    return _make
