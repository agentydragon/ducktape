"""A running snapshot grader handles a second report after its first sleep."""

from __future__ import annotations

import asyncio
from uuid import UUID

import pytest
import pytest_bazel
from sqlalchemy import text

from openai_utils.testing.responses import PlayGen
from props.agents.grader.drift_handler import get_drift
from props.agents.grader.testing.mocks import GraderMock
from props.agents.grader.tools import EdgeSpec, FPRef, TPRef
from props.db.database import Database
from props.db.models import GradingEdge
from props.testing.assertions import assert_no_pending
from props.testing.fixtures.runs import make_critic_report
from props.testing.models import DEFAULT_TEST_MODEL

# gazelle:include_dep //props/agents/testing:e2e_pytest_plugins
pytest_plugins = ("props.agents.testing.e2e_pytest_plugins",)


async def test_grader_sleep_wake_cycle(e2e_stack, test_snapshot, all_files_scope, grader_image, db: Database):
    # Use the fixture's matchable occurrences independently of what the grader reports as pending.
    file = "subtract.py"
    with db.session() as session:
        matches = session.execute(
            text("SELECT * FROM matchable_occurrences(:snapshot, ARRAY[:file])"),
            {"snapshot": test_snapshot, "file": file},
        ).all()
    tps = [TPRef(tp_id=row.tp_id, occurrence_id=row.tp_occurrence_id) for row in matches if row.tp_id]
    fps = [FPRef(fp_id=row.fp_id, occurrence_id=row.fp_occurrence_id) for row in matches if row.fp_id]
    assert tps
    assert fps

    first_done = asyncio.Event()
    second_done = asyncio.Event()

    @GraderMock.mock()
    def mock(m: GraderMock) -> PlayGen:
        yield None
        for issue, credit, done in (("issue-1", 0.1, first_done), ("issue-2", 0.2, second_done)):
            drift = yield from m.get_drift_roundtrip()
            run_id = drift.grading[0].critique_run_id
            assert {(edge.critique_run_id, edge.critique_issue_id) for edge in drift.grading} == {(run_id, issue)}
            edges = [EdgeSpec(gt_ref=tp, credit=credit) for tp in tps]
            edges.extend(EdgeSpec(gt_ref=fp, credit=0.0) for fp in fps)
            yield from m.insert_edges_roundtrip(run_id, issue, edges, f"All edges for {issue}")
            yield from m.check_no_drift()
            done.set()
            yield m.sleep(f"Graded {issue}")
        raise AssertionError("Grader woke after the second report")

    def assert_credits(run_id: UUID, issue: str, credit: float) -> None:
        with db.session() as session:
            edges = session.query(GradingEdge).filter_by(critique_run_id=run_id, critique_issue_id=issue).all()
            assert len(edges) == len(matches)
            assert {(e.tp_id, e.tp_occurrence_id): e.credit for e in edges if e.tp_id} == pytest.approx(
                {(tp.tp_id, tp.occurrence_id): credit for tp in tps}
            )
            assert {(e.fp_id, e.fp_occurrence_id): e.credit for e in edges if e.fp_id} == {
                (fp.fp_id, fp.occurrence_id): 0.0 for fp in fps
            }

    async with e2e_stack({DEFAULT_TEST_MODEL: mock}, images=[grader_image]) as stack:

        def report(issue: str) -> UUID:
            with db.session() as session:
                return make_critic_report(
                    session=session, example=all_files_scope, model=stack.model, issue_id=issue, location_file=file
                )

        first = report("issue-1")
        assert get_drift(test_snapshot, db).grading
        grader = await stack.registry.start_snapshot_grader(
            image=stack.resolved_images["grader"], snapshot_slug=test_snapshot, model=stack.model
        )
        async with grader:
            await asyncio.wait_for(first_done.wait(), timeout=90)
            assert_credits(first, "issue-1", 0.1)
            # Committing a second report must wake this same grader.
            second = report("issue-2")
            await asyncio.wait_for(second_done.wait(), timeout=90)

        assert_credits(first, "issue-1", 0.1)
        assert_credits(second, "issue-2", 0.2)
        assert_no_pending(test_snapshot, db)


if __name__ == "__main__":
    pytest_bazel.main()
