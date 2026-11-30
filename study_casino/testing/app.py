"""Fixtures and helpers for HTTP-surface tests of the Study Casino app."""

from __future__ import annotations

from collections.abc import Callable, Iterator
from pathlib import Path

import pytest
from fastapi.testclient import TestClient
from sqlalchemy import create_engine, select
from sqlalchemy.orm import Session

from study_casino.app import create_app
from study_casino.config import Settings
from study_casino.models import RngActionAuditRow, RngCallAuditRow

# TestClient drives the app over httpx, imported inside starlette; gazelle cannot see it.
# gazelle:include_dep @pypi//httpx

TEST_RNG_SECRET = "test-auditable-rng-secret-with-enough-bytes"

# Mid-afternoon Pacific (2023-11-14); stepping by whole days never crosses a
# Pacific-midnight boundary within a session.
BASE_MS = 1_700_000_000_000


def make_settings(tmp_path: Path, db_url: str, **kwargs: object) -> Settings:
    return Settings(
        database_url=db_url, frontend_dist_dir=tmp_path / "nonexistent_dist", rng_secret=TEST_RNG_SECRET, **kwargs
    )


@pytest.fixture
def client(tmp_path: Path, db_url: str) -> TestClient:
    """Default unauth client. The fallback user `default` is configured as
    an admin so existing prize-create/-delete tests still pass; non-admin
    behaviour is exercised via a separate fixture below."""
    return TestClient(create_app(make_settings(tmp_path, db_url, admin_users={"default"})))


@pytest.fixture
def non_admin_client(tmp_path: Path, db_url: str) -> TestClient:
    """Client where `default` is not an admin — used to verify 403 paths."""
    return TestClient(create_app(make_settings(tmp_path, db_url)))


@pytest.fixture
def admin_app(tmp_path: Path, db_url: str) -> Iterator[tuple[TestClient, Callable[[str], None]]]:
    """App where `rai` is the sole admin; yields `(client, set_user)` where
    `set_user(username)` switches the authenticated user via a dependency
    override."""
    app = create_app(make_settings(tmp_path, db_url, admin_users={"rai"}))
    dep = app.state.current_user_dep

    def set_user(username: str) -> None:
        app.dependency_overrides[dep] = lambda: username

    with TestClient(app) as client:
        yield client, set_user


def grant_credits(client: TestClient, n: int, action_id: str = "seed-credits") -> None:
    """Earn `n` credits via /actions/session/add-past (seconds = n * 60)."""
    r = client.post(
        "/actions/session/add-past",
        json={"client_action_id": action_id, "subject": "Seed", "seconds": n * 60, "ended_at_ms": BASE_MS},
    )
    assert r.status_code == 200, r.text


def grant_tokens(client: TestClient, n: int, action_prefix: str = "seed-tokens") -> None:
    grant_credits(client, n, action_id=f"{action_prefix}-credits")
    r = client.post("/actions/convert", json={"client_action_id": f"{action_prefix}-convert", "amount": n})
    assert r.status_code == 200, r.text


def rng_audit_rows(db_url: str, client_action_id: str) -> tuple[RngActionAuditRow | None, list[RngCallAuditRow]]:
    engine = create_engine(db_url)
    with Session(engine) as s:
        action = s.scalar(
            select(RngActionAuditRow).where(
                RngActionAuditRow.user_id == "default", RngActionAuditRow.client_action_id == client_action_id
            )
        )
        calls = (
            list(
                s.scalars(
                    select(RngCallAuditRow)
                    .where(RngCallAuditRow.user_id == "default", RngCallAuditRow.client_action_id == client_action_id)
                    .order_by(RngCallAuditRow.call_index)
                ).all()
            )
            if action is not None
            else []
        )
    engine.dispose()
    return action, calls
