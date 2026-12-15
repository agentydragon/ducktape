"""Tests for the start_critic endpoint's HTTP error mapping (budget exceeded, image resolution, snapshot lookup)."""

from __future__ import annotations

from unittest.mock import AsyncMock

import pytest
import pytest_bazel
from fastapi import FastAPI
from fastapi.testclient import TestClient

from props.backend.auth import AdminRole, AuthenticatedIdentity, require_critic_run_access
from props.backend.deps import get_admin_db
from props.backend.routes import run_triggers
from props.db.database import Database
from props.orchestration.agent_run import BudgetExceededError, ImageResolutionError, ResolvedImage
from props.testing.fixtures.runs import FAKE_CRITIC_DIGEST
from props.testing.models import BUDGET_TEST_MODEL

# gazelle:include_dep //testing:postgres_fixtures
# gazelle:include_dep //props/testing/fixtures:db
pytest_plugins = ("testing.postgres_fixtures", "props.testing.fixtures.db")

# TestClient drives the app over httpx, imported inside starlette; gazelle cannot see it.
# gazelle:include_dep @pypi//httpx

FAKE_RESOLVED = ResolvedImage(digest=FAKE_CRITIC_DIGEST, oci_ref=f"localhost:5000/critic@{FAKE_CRITIC_DIGEST}")


@pytest.fixture
def run_critic_client(synced_db: Database):
    """FastAPI TestClient with mocked registry for testing start_critic endpoint.

    Creates a minimal FastAPI app with just the run_triggers router, overriding
    dependencies to avoid needing Docker/lifespan infrastructure.
    """
    mock_registry = AsyncMock()

    app = FastAPI()
    app.include_router(run_triggers.router, prefix="/api/runs")
    app.dependency_overrides[get_admin_db] = lambda: synced_db
    app.dependency_overrides[require_critic_run_access] = lambda: AuthenticatedIdentity(
        username="admin", password="admin", role=AdminRole()
    )
    app.state.registry = mock_registry

    client = TestClient(app, raise_server_exceptions=False)
    return client, mock_registry


def _critic_request(
    *, definition_id: str = FAKE_CRITIC_DIGEST, snapshot_slug: str = "test-fixtures/train1", budget_usd: float = 1.0
) -> dict[str, object]:
    return {
        "definition_id": definition_id,
        "example": {"kind": "whole_snapshot", "snapshot_slug": snapshot_slug},
        "critic_model": BUDGET_TEST_MODEL,
        "timeout_seconds": 60,
        "budget_usd": budget_usd,
    }


def test_run_critic_budget_exceeded_returns_422(run_critic_client) -> None:
    """POST /api/runs/critic returns 422 when budget exceeds parent's remaining."""
    client, mock_registry = run_critic_client

    mock_registry.resolve_image.return_value = FAKE_RESOLVED
    mock_registry.run_critic.side_effect = BudgetExceededError(
        "Cannot spawn child with $5.00 budget: parent has $0.75 remaining ($1.25 spent of $2.00)"
    )

    response = client.post("/api/runs/critic", json=_critic_request(budget_usd=5.0))

    assert response.status_code == 422
    assert "Cannot spawn child" in response.json()["detail"]
    assert "$5.00" in response.json()["detail"]
    mock_registry.run_critic.assert_awaited_once()
    assert mock_registry.run_critic.call_args.kwargs["wait_for_exit"] is False
    assert mock_registry.run_critic.call_args.kwargs["image"] is FAKE_RESOLVED


def test_run_critic_image_resolution_error_returns_422(run_critic_client) -> None:
    """POST /api/runs/critic returns 422 when image cannot be resolved."""
    client, mock_registry = run_critic_client

    mock_registry.resolve_image.side_effect = ImageResolutionError("Image not found: critic:nonexistent")

    response = client.post("/api/runs/critic", json=_critic_request(definition_id="nonexistent"))

    assert response.status_code == 422
    assert "Image not found" in response.json()["detail"]


def test_run_critic_registry_initializing_returns_503(run_critic_client) -> None:
    """POST /api/runs/critic returns 503 while backend slow-startup is initializing registry."""
    client, _ = run_critic_client
    client.app.state.registry = None

    response = client.post("/api/runs/critic", json=_critic_request())

    assert response.status_code == 503


def test_run_critic_snapshot_not_found_returns_404(run_critic_client) -> None:
    """POST /api/runs/critic returns 404 when snapshot doesn't exist."""
    client, mock_registry = run_critic_client

    response = client.post("/api/runs/critic", json=_critic_request(snapshot_slug="nonexistent/snapshot"))

    assert response.status_code == 404
    # Snapshot validation happens before image resolution
    mock_registry.resolve_image.assert_not_called()
    mock_registry.run_critic.assert_not_called()


if __name__ == "__main__":
    pytest_bazel.main()
