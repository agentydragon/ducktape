"""A grader starting with pending work grades and clusters the report."""

from __future__ import annotations

import asyncio

import pytest_bazel

from props.agents.grader.drift_handler import get_drift
from props.agents.grader.testing.mocks import unmatched_grader
from props.db.database import Database
from props.db.models import GradingEdge, IssueCluster
from props.testing.assertions import assert_no_pending
from props.testing.fixtures.runs import make_critic_report
from props.testing.models import DEFAULT_TEST_MODEL

# gazelle:include_dep //props/agents/testing:e2e_pytest_plugins
pytest_plugins = ("props.agents.testing.e2e_pytest_plugins",)


async def test_grader_picks_up_drift(e2e_stack, test_snapshot, all_files_scope, grader_image, db: Database):
    grading_done = asyncio.Event()
    issue = "test-issue-1"
    file = "subtract.py"
    mock = unmatched_grader(
        db, test_snapshot, file=file, issue_ids={issue}, rationale="Novel issues not in ground truth", done=grading_done
    )

    async with e2e_stack({DEFAULT_TEST_MODEL: mock}, images=[grader_image]) as stack:
        # Create drift BEFORE starting grader so it finds drift on first check.
        with db.session() as session:
            critic_run_id = make_critic_report(
                session=session, example=all_files_scope, model=stack.model, issue_id=issue, location_file=file
            )

        # Precondition: verify grading_pending has rows before starting grader
        drift = get_drift(test_snapshot, db)
        assert drift.grading, "grading_pending should have rows but is empty"

        # Start snapshot grader
        grader_handle = await stack.registry.start_snapshot_grader(
            image=stack.resolved_images["grader"], snapshot_slug=test_snapshot, model=stack.model
        )

        # Wait for grading + clustering to complete
        async with grader_handle:
            try:
                await asyncio.wait_for(grading_done.wait(), timeout=90)
            except TimeoutError:
                raise AssertionError("Grading did not complete within timeout")

        # Assert grading happened
        with db.session() as session:
            grading_edge = (
                session.query(GradingEdge).filter_by(critique_run_id=critic_run_id, critique_issue_id=issue).first()
            )
            assert grading_edge is not None, "GradingEdge was not created"
            assert grading_edge.credit == 0.0
            assert grading_edge.rationale is not None
            assert "No matching ground truth" in grading_edge.rationale

        # Assert clustering happened
        with db.session() as session:
            cluster = session.query(IssueCluster).filter_by(snapshot_slug=test_snapshot).first()
            assert cluster is not None, "Issue cluster was not created"

        # Assert no drift remains (grading + clustering)
        assert_no_pending(test_snapshot, db)


if __name__ == "__main__":
    pytest_bazel.main()
