"""A snapshot grader starting with pending reports grades and clusters them together."""

from __future__ import annotations

import asyncio

import pytest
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


@pytest.mark.parametrize(
    ("file", "issues"),
    [
        pytest.param("subtract.py", {"test-issue-1"}, id="one-report"),
        pytest.param("parser.py", {"null-check-1", "null-check-2"}, id="two-critics"),
    ],
)
async def test_grader_picks_up_drift(
    e2e_stack, test_snapshot, all_files_scope, grader_image, db: Database, file: str, issues: set[str]
):
    done = asyncio.Event()
    cluster_id = "novel-finding"
    rationale = "Reports of the same issue outside ground truth"
    mock = unmatched_grader(
        db, test_snapshot, file=file, issue_ids=issues, cluster_id=cluster_id, rationale=rationale, done=done
    )

    async with e2e_stack({DEFAULT_TEST_MODEL: mock}, images=[grader_image]) as stack:
        with db.session() as session:
            reports = set()
            for issue in issues:
                run = make_critic_report(
                    session=session, example=all_files_scope, model=stack.model, issue_id=issue, location_file=file
                )
                reports.add((run, issue))

        pending = get_drift(test_snapshot, db).grading
        assert {(e.critique_run_id, e.critique_issue_id) for e in pending} == reports
        grader = await stack.registry.start_snapshot_grader(
            image=stack.resolved_images["grader"], snapshot_slug=test_snapshot, model=stack.model
        )
        async with grader:
            await asyncio.wait_for(done.wait(), timeout=90)

        with db.session() as session:
            edges = session.query(GradingEdge).filter_by(snapshot_slug=test_snapshot).all()
            assert len(edges) == len(pending)
            for edge in edges:
                assert edge.credit == 0.0
                assert "No matching ground truth" in edge.rationale

            cluster = session.query(IssueCluster).filter_by(snapshot_slug=test_snapshot).one()
            assert cluster.cluster_id == cluster_id
            assert cluster.rationale == rationale
            assert {(m.critique_run_id, m.critique_issue_id) for m in cluster.members} == reports

        assert_no_pending(test_snapshot, db)


if __name__ == "__main__":
    pytest_bazel.main()
