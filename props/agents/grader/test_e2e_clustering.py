"""The grader clusters unmatched issues from two different critic runs together."""

from __future__ import annotations

import asyncio
import logging

import pytest_bazel

from props.agents.grader.drift_handler import get_drift
from props.agents.grader.testing.mocks import unmatched_grader
from props.db.database import Database
from props.db.models import IssueCluster, IssueClusterMember
from props.testing.assertions import assert_no_pending
from props.testing.fixtures.runs import make_critic_report
from props.testing.models import DEFAULT_TEST_MODEL

# gazelle:include_dep //props/agents/testing:e2e_pytest_plugins
pytest_plugins = ("props.agents.testing.e2e_pytest_plugins",)

logger = logging.getLogger(__name__)


async def test_grader_clusters_novel_issues_from_two_critiques(
    e2e_stack, test_snapshot, all_files_scope, grader_image, db: Database
):
    clustering_done = asyncio.Event()
    issues = ("null-check-1", "null-check-2")
    file = "parser.py"
    mock = unmatched_grader(
        db,
        test_snapshot,
        file=file,
        issue_ids=set(issues),
        cluster_id="missing-null-check",
        rationale="Both critics found the same missing null check",
        done=clustering_done,
    )

    async with e2e_stack({DEFAULT_TEST_MODEL: mock}, images=[grader_image]) as stack:
        with db.session() as session:
            critic_1_id, critic_2_id = (
                make_critic_report(
                    session=session, example=all_files_scope, model=stack.model, issue_id=issue, location_file=file
                )
                for issue in issues
            )

        # Precondition: verify grading_pending has rows
        assert get_drift(test_snapshot, db).grading, "grading_pending should have rows"

        # Start snapshot grader
        grader_handle = await stack.registry.start_snapshot_grader(
            image=stack.resolved_images["grader"], snapshot_slug=test_snapshot, model=stack.model
        )

        # Wait for clustering to complete
        async with grader_handle:
            try:
                await asyncio.wait_for(clustering_done.wait(), timeout=90)
            except TimeoutError:
                raise AssertionError("Clustering did not complete within timeout")

        # Assert cluster was created with 2 members
        with db.session() as session:
            cluster = (
                session.query(IssueCluster)
                .filter_by(snapshot_slug=test_snapshot, cluster_id="missing-null-check")
                .first()
            )
            assert cluster is not None, "Cluster 'missing-null-check' was not created"
            assert cluster.rationale == "Both critics found the same missing null check"

            members = (
                session.query(IssueClusterMember)
                .filter_by(snapshot_slug=test_snapshot, cluster_id="missing-null-check")
                .all()
            )
            assert len(members) == 2, f"Expected 2 cluster members, got {len(members)}"

            member_issues = {(m.critique_run_id, m.critique_issue_id) for m in members}
            assert (critic_1_id, "null-check-1") in member_issues
            assert (critic_2_id, "null-check-2") in member_issues
            logger.info("Cluster verified: 2 members from 2 critic runs")

        # Assert no drift remains
        assert_no_pending(test_snapshot, db)


if __name__ == "__main__":
    pytest_bazel.main()
