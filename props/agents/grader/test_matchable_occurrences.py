"""Check SQL occurrence matching against the file restrictions in the synced specimen."""

from __future__ import annotations

import pytest
import pytest_bazel
from sqlalchemy import text
from sqlalchemy.orm import Session

from props.db.models import FalsePositiveOccurrenceORM, FileSetMember, TruePositiveOccurrenceORM

# gazelle:include_dep //testing:postgres_fixtures
# gazelle:include_dep //props/testing/fixtures:db
# gazelle:include_dep //props/testing/fixtures:runs
pytest_plugins = ("testing.postgres_fixtures", "props.testing.fixtures.db", "props.testing.fixtures.runs")


@pytest.mark.parametrize(
    "files",
    [[], ["subtract.py"], ["add.py"], ["subtract.py", "add.py"]],
    ids=["unrestricted-only", "subtract", "add", "both"],
)
def test_matchable_occurrences(synced_test_session: Session, test_snapshot, files: list[str]) -> None:
    session = synced_test_session
    members = session.query(FileSetMember).filter_by(snapshot_slug=test_snapshot).all()
    tps = session.query(TruePositiveOccurrenceORM).filter_by(snapshot_slug=test_snapshot).all()
    fps = session.query(FalsePositiveOccurrenceORM).filter_by(snapshot_slug=test_snapshot).all()

    # Keep both single-file cases meaningful even as the specimen evolves.
    for file in files:
        local = {member.files_hash for member in members if member.file_path == file}
        assert any(tp.match_file_restriction in local for tp in tps)

    allowed = {member.files_hash for member in members if member.file_path in files}
    expected_tps = {
        (tp.tp_id, tp.occurrence_id, None, None)
        for tp in tps
        if tp.match_file_restriction is None or tp.match_file_restriction in allowed
    }
    expected_fps = {
        (None, None, fp.fp_id, fp.occurrence_id)
        for fp in fps
        if fp.match_file_restriction is None or fp.match_file_restriction in allowed
    }
    assert expected_tps
    assert expected_fps

    rows = session.execute(
        text("SELECT * FROM matchable_occurrences(:snapshot, CAST(:files AS varchar[]))"),
        {"snapshot": test_snapshot, "files": files},
    ).all()
    assert len(rows) == len(expected_tps) + len(expected_fps)
    assert {tuple(row) for row in rows} == expected_tps | expected_fps


if __name__ == "__main__":
    pytest_bazel.main()
