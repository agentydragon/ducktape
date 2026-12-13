"""Grader-specific mock utilities."""

import asyncio
from collections import Counter
from collections.abc import Generator
from uuid import UUID

from sqlalchemy import text

from openai_utils.model import FunctionCallItem, ResponsesRequest
from openai_utils.testing.responses import DecoratorMock, PlayGen, raw_tool_roundtrip, tool_roundtrip
from props.agents.grader.drift_handler import Drift
from props.agents.grader.tools import (
    ClusterMemberSpec,
    CreateClusterArgs,
    EdgeSpec,
    FillRemainingArgs,
    FPRef,
    InsertEdgesArgs,
    ReportFailureArgs,
    SleepArgs,
    TPRef,
)
from props.core.ids import SnapshotSlug
from props.db.database import Database


class GraderMock(DecoratorMock):
    """Script a grader through its registered tools."""

    def report_failure(self, message: str) -> FunctionCallItem:
        """Return a report_failure tool call item (terminal - grader exits after this)."""
        return self.tool_call("report_failure", ReportFailureArgs(message=message))

    def sleep(self, summary: str) -> FunctionCallItem:
        """Signal that grading is complete and grader should sleep."""
        return self.tool_call("sleep", SleepArgs(summary=summary))

    def get_drift_roundtrip(self) -> Generator[FunctionCallItem, ResponsesRequest, Drift]:
        """Yield get_drift call and return parsed Drift result."""
        return tool_roundtrip(self.tool_call("get_drift", {}), Drift)

    def insert_edges_roundtrip(
        self, run: UUID, issue_id: str, edges: list[EdgeSpec], rationale: str
    ) -> Generator[FunctionCallItem, ResponsesRequest, str]:
        """Yield insert_edges call and return result message."""
        call = self.tool_call(
            "insert_edges", InsertEdgesArgs(run=run, issue_id=issue_id, edges=edges, rationale=rationale)
        )
        return raw_tool_roundtrip(call)

    def check_no_drift(self) -> Generator[FunctionCallItem, ResponsesRequest]:
        """Assert no pending work (grading or clustering)."""
        drift = yield from self.get_drift_roundtrip()
        assert not drift.has_pending, f"Expected no pending work: {drift!r}"


def matchable_refs(db: Database, snapshot: SnapshotSlug, file: str) -> tuple[list[TPRef], list[FPRef]]:
    """Read expected matches independently of the pending edges visible to the agent."""
    with db.session() as session:
        matches = session.execute(
            text("SELECT * FROM matchable_occurrences(:snapshot, ARRAY[:file])"), {"snapshot": snapshot, "file": file}
        ).all()
    tps = [TPRef(tp_id=row.tp_id, occurrence_id=row.tp_occurrence_id) for row in matches if row.tp_id]
    fps = [FPRef(fp_id=row.fp_id, occurrence_id=row.fp_occurrence_id) for row in matches if row.fp_id]
    return tps, fps


def unmatched_grader(
    db: Database,
    snapshot: SnapshotSlug,
    *,
    file: str,
    issue_ids: set[str],
    cluster_id: str = "novel-issues",
    rationale: str,
    done: asyncio.Event | None = None,
) -> GraderMock:
    """Give each issue on the file zero credit and group them in one cluster."""
    tps, fps = matchable_refs(db, snapshot, file)
    expected_count = len(tps) + len(fps)
    assert expected_count > 0

    @GraderMock.mock()
    def mock(m: GraderMock) -> PlayGen:
        yield None
        drift = yield from m.get_drift_roundtrip()
        pending = Counter((edge.critique_run_id, edge.critique_issue_id) for edge in drift.grading)
        assert {issue for _, issue in pending} == issue_ids
        assert len(pending) == len(issue_ids)

        members = []
        for (run, issue), count in pending.items():
            assert count == expected_count
            fill = FillRemainingArgs(
                run=run, issue_id=issue, expected_count=expected_count, rationale="No matching ground truth"
            )
            yield from raw_tool_roundtrip(m.tool_call("fill_remaining", fill))
            members.append(ClusterMemberSpec(run=run, issue_id=issue, rationale="Novel issue"))

        drift = yield from m.get_drift_roundtrip()
        assert not drift.grading
        assert len(drift.clustering) == len(pending)
        assert {(i.critique_run_id, i.critique_issue_id) for i in drift.clustering} == pending.keys()
        cluster = CreateClusterArgs(cluster_id=cluster_id, rationale=rationale, members=members)
        yield from raw_tool_roundtrip(m.tool_call("create_cluster", cluster))
        yield from m.check_no_drift()
        if done is not None:
            done.set()
        yield m.sleep("Graded and clustered all pending")
        raise AssertionError("Grader woke after clustering all issues")

    return mock
