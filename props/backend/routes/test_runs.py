"""Tests for the agent_run_budget_status view and the active-runs endpoint, against real Postgres."""

from __future__ import annotations

from uuid import UUID, uuid4

import pytest
import pytest_bazel
from fastapi import FastAPI
from fastapi.testclient import TestClient

from props.backend.auth import get_caller_db
from props.backend.routes import runs
from props.db.database import Database
from props.db.models import AgentRunBudgetStatus, AgentRunStatus
from props.orchestration.agent_run import ResolvedImage
from props.testing.examples import TRAIN_EXAMPLE
from props.testing.fixtures.runs import FAKE_CRITIC_DIGEST, make_fake_critic_run, make_llm_request
from props.testing.models import BUDGET_TEST_MODEL

# gazelle:include_dep //testing:postgres_fixtures
# gazelle:include_dep //props/testing/fixtures:db
pytest_plugins = ("testing.postgres_fixtures", "props.testing.fixtures.db")

# TestClient drives the app over httpx, imported inside starlette; gazelle cannot see it.
# gazelle:include_dep @pypi//httpx

FAKE_RESOLVED = ResolvedImage(digest=FAKE_CRITIC_DIGEST, oci_ref=f"localhost:5000/critic@{FAKE_CRITIC_DIGEST}")


@pytest.fixture
def parent_run(synced_db: Database) -> UUID:
    """Create a parent agent run with $2.00 budget, return its ID."""
    run_id = uuid4()
    with synced_db.session() as session:
        run = make_fake_critic_run(
            session=session,
            example=TRAIN_EXAMPLE,
            model=BUDGET_TEST_MODEL,
            status=AgentRunStatus.IN_PROGRESS,
            agent_run_id=run_id,
            budget_usd=2.0,
        )
        session.add(run)
        session.commit()
    return run_id


def test_budget_view_no_spend(synced_db: Database, parent_run: UUID) -> None:
    """View shows full budget remaining when no LLM requests exist."""
    with synced_db.session() as session:
        status = session.get(AgentRunBudgetStatus, parent_run)
        assert status is not None
        assert status.budget_usd == 2.0
        assert status.own_spent_usd == 0.0
        assert status.tree_spent_usd == 0.0
        assert status.remaining_usd == 2.0


def test_budget_view_with_spend(synced_db: Database, parent_run: UUID) -> None:
    """View subtracts LLM request costs from remaining budget."""
    with synced_db.session() as session:
        # 1M input tokens at $1.25/M = $1.25 spent, leaving $0.75
        session.add(make_llm_request(agent_run_id=parent_run, input_tokens=1_000_000))
        session.commit()

    with synced_db.session() as session:
        status = session.get(AgentRunBudgetStatus, parent_run)
        assert status is not None
        assert status.budget_usd == 2.0
        assert status.own_spent_usd == pytest.approx(1.25, abs=0.01)
        assert status.tree_spent_usd == pytest.approx(1.25, abs=0.01)
        assert status.remaining_usd == pytest.approx(0.75, abs=0.01)


def test_budget_view_includes_child_costs(synced_db: Database, parent_run: UUID) -> None:
    """View includes costs from child (descendant) runs in parent's spent."""
    with synced_db.session() as session:
        child = make_fake_critic_run(
            session=session,
            example=TRAIN_EXAMPLE,
            model=BUDGET_TEST_MODEL,
            status=AgentRunStatus.IN_PROGRESS,
            parent_agent_run_id=parent_run,
            budget_usd=1.0,
        )
        session.add(child)
        session.flush()
        session.add(make_llm_request(agent_run_id=child.agent_run_id, input_tokens=500_000))
        session.commit()

    with synced_db.session() as session:
        status = session.get(AgentRunBudgetStatus, parent_run)
        assert status is not None
        # 500k input tokens at $1.25/M = $0.625
        assert status.own_spent_usd == 0.0  # Parent itself spent nothing
        assert status.tree_spent_usd == pytest.approx(0.625, abs=0.01)
        assert status.remaining_usd == pytest.approx(1.375, abs=0.01)


def test_active_runs_returns_only_active_run_details(synced_db: Database, parent_run: UUID) -> None:
    with synced_db.session() as session:
        finished = make_fake_critic_run(session=session, example=TRAIN_EXAMPLE, status=AgentRunStatus.EXITED)
        finished_id = finished.agent_run_id
        session.add(finished)
        session.commit()

    app = FastAPI()
    app.include_router(runs.router, prefix="/api/runs")
    app.dependency_overrides[get_caller_db] = lambda: synced_db
    with TestClient(app) as client:
        response = client.get("/api/runs/active")

    assert response.status_code == 200
    rows = {row["agent_run_id"]: row for row in response.json()["runs"]}
    assert str(finished_id) not in rows
    active = rows[str(parent_run)]
    assert active["image_digest"] == FAKE_CRITIC_DIGEST
    assert active["model"] == BUDGET_TEST_MODEL
    assert active["status"] == "in_progress"
    assert active["created_at"]


if __name__ == "__main__":
    pytest_bazel.main()
