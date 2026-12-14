"""Access checks and caller-scoped database credentials."""

from __future__ import annotations

import base64
import contextlib
from unittest.mock import MagicMock, patch
from uuid import uuid4

import pytest
import pytest_bazel
from fastapi import HTTPException

from props.backend.auth import (
    AdminRole,
    AgentRole,
    AnonymousIdentity,
    AuthenticatedIdentity,
    EvaluatorRole,
    RequestIdentity,
    SessionIdentity,
    get_caller_db,
    parse_credentials,
    require_critic_run_access,
    require_evaluator_or_admin_access,
)
from props.db.config import DatabaseConfig
from props.db.database import Database
from props.db.models import AgentType

_ADMIN_IDENTITIES = [
    pytest.param(AuthenticatedIdentity(username="postgres", password="secret", role=AdminRole()), id="admin"),
    pytest.param(SessionIdentity(email="admin@test.invalid"), id="sso_session"),
]


@pytest.mark.parametrize("scheme", ["Basic", "Bearer"])
def test_parse_credentials_preserves_password_colons(scheme: str) -> None:
    token = base64.b64encode(b"test:pass:word").decode()
    assert parse_credentials(f"{scheme} {token}") == ("test", "pass:word")


@pytest.mark.parametrize(
    ("scheme", "token"),
    [
        ("Other", base64.b64encode(b"user:pass").decode()),
        ("Basic", "abcde"),
        ("Basic", base64.b64encode(b"user:\xff").decode()),
        ("Bearer", base64.b64encode(b"no separator").decode()),
    ],
)
def test_malformed_credentials_return_401(scheme: str, token: str) -> None:
    with pytest.raises(HTTPException) as denied:
        parse_credentials(f"{scheme} {token}")
    assert denied.value.status_code == 401
    assert token not in denied.value.detail


@pytest.mark.parametrize("auth", _ADMIN_IDENTITIES)
def test_get_caller_db_admin_identities_return_admin_db(auth, exhaust_generator):
    """Admins and SSO browser sessions (admin-only) get the shared admin database connection."""
    admin_db = MagicMock(spec=Database)

    gen = get_caller_db(admin_db=admin_db, auth=auth)
    db = exhaust_generator(gen)
    assert db is admin_db


@pytest.mark.parametrize(
    "auth",
    [
        *_ADMIN_IDENTITIES,
        pytest.param(
            AuthenticatedIdentity(username="evaluator", password="secret", role=EvaluatorRole()), id="evaluator"
        ),
    ],
)
def test_privileged_callers_can_launch_critics_and_other_agents(auth: RequestIdentity) -> None:
    assert require_critic_run_access(auth) is auth
    require_evaluator_or_admin_access(auth)


@pytest.mark.parametrize("agent_type", [AgentType.CRITIC_DEV_OPTIMIZE, AgentType.CRITIC_DEV_IMPROVE])
def test_critic_developers_can_only_launch_critics(agent_type: AgentType) -> None:
    auth = AuthenticatedIdentity(
        username="agent", password="secret", role=AgentRole(agent_type=agent_type, agent_run_id=uuid4())
    )
    assert require_critic_run_access(auth) is auth
    with pytest.raises(HTTPException) as denied:
        require_evaluator_or_admin_access(auth)
    assert denied.value.status_code == 403


def test_critic_denial_keeps_credentials_private() -> None:
    auth = AuthenticatedIdentity(
        username="test-user",
        password="test-password",
        role=AgentRole(agent_type=AgentType.FREEFORM, agent_run_id=uuid4()),
    )

    with pytest.raises(HTTPException) as denied:
        require_critic_run_access(auth)

    assert denied.value.status_code == 403
    assert "run critics" in denied.value.detail
    assert auth.password not in denied.value.detail
    assert auth.password not in repr(auth)


def test_get_caller_db_anonymous_raises_401():
    """Anonymous (unauthenticated) callers get 401."""
    admin_db = MagicMock(spec=Database)
    auth = AnonymousIdentity()

    gen = get_caller_db(admin_db=admin_db, auth=auth)
    with pytest.raises(HTTPException) as exc_info:
        next(gen)
    assert exc_info.value.status_code == 401


def test_get_caller_db_agent_creates_and_disposes_per_request_db():
    """Agent callers get a Database.per_request() instance with their credentials, disposed after the request."""
    run_id = uuid4()
    admin_config = DatabaseConfig(host="localhost", port=5432, database="testdb", user="admin", password="admin_pass")
    admin_db = MagicMock(spec=Database)
    admin_db.config = admin_config

    auth = AuthenticatedIdentity(
        username=f"agent_{run_id}",
        password="agent_pass",
        role=AgentRole(agent_type=AgentType.CRITIC_DEV_OPTIMIZE, agent_run_id=run_id),
    )

    mock_caller_db = MagicMock(spec=Database)
    with patch.object(Database, "per_request", return_value=mock_caller_db) as mock_pr:
        gen = get_caller_db(admin_db=admin_db, auth=auth)
        db = next(gen)

        # Verify per_request was called with agent credentials
        mock_pr.assert_called_once()
        config = mock_pr.call_args[0][0]
        assert config.user == f"agent_{run_id}"
        assert config.password == "agent_pass"
        assert config.host == "localhost"
        assert config.database == "testdb"

        # Verify it's the per_request instance, not admin
        assert db is mock_caller_db
        assert db is not admin_db

        mock_caller_db.dispose.assert_not_called()

        # Exhaust the generator (triggers finally block)
        with contextlib.suppress(StopIteration):
            next(gen)

        mock_caller_db.dispose.assert_called_once()


if __name__ == "__main__":
    pytest_bazel.main()
