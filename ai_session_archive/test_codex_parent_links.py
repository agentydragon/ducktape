# gazelle:include_dep //testing:postgres_fixtures
# gazelle:include_dep :testing
import json
from pathlib import Path

import pytest_bazel
from sqlalchemy import select
from sqlalchemy.engine import Engine
from sqlalchemy.orm import sessionmaker

from ai_session_archive.database import SessionRow
from ai_session_archive.models import Harness
from ai_session_archive.source_paths import HarnessRoot
from ai_session_archive.testing import backup, new_ingestor, new_repository

pytest_plugins = ["testing.postgres_fixtures", "ai_session_archive.testing"]


def test_codex_parent_links_resolve_late_and_mark_conflicting_identity_ambiguous(
    tmp_path: Path, postgres_engine: Engine
) -> None:
    repository, env = new_repository(tmp_path)
    home = Path(env["HOME"])
    sessions = home / ".codex/sessions/2026/10"
    sessions.mkdir(parents=True)
    factory = sessionmaker(postgres_engine, expire_on_commit=False)
    ingestor = new_ingestor(factory, repository, HarnessRoot(Harness.CODEX, "/.codex"), machine_id="codex-parent-test")

    def capture(filename: str, native_id: str, *, parent_id: str | None = None) -> str:
        payload = {"id": native_id}
        if parent_id is not None:
            payload["parent_thread_id"] = parent_id
        transcript = sessions / filename
        transcript.write_text(json.dumps({"type": "session_meta", "payload": payload}) + "\n")
        backup(env, Path(".codex"), cwd=home)
        report = ingestor.ingest()
        assert report.files_failed == report.snapshots_incomplete == report.codex_metadata_partial == 0
        return "/" + transcript.relative_to(home).as_posix()

    capture("child.jsonl", "child", parent_id="parent")
    with factory() as db:
        child = db.scalar(select(SessionRow).where(SessionRow.machine_id == "codex-parent-test"))
        assert child is not None
        assert child.native_session_id == "child"
        assert child.parent_native_session_id == "parent"
        assert child.parent_session_id is None
        assert child.parent_link_kind == "codex_parent_thread_id_unresolved"

    parent_path = capture("parent.jsonl", "parent")
    with factory() as db:
        child = db.scalar(select(SessionRow).where(SessionRow.native_session_id == "child"))
        parent = db.scalar(select(SessionRow).where(SessionRow.native_session_id == "parent"))
        assert child is not None
        assert parent is not None
        assert child.parent_session_id == parent.id
        assert child.parent_link_kind == "codex_parent_thread_id"

    capture("parent.jsonl", "replaced-parent")
    with factory() as db:
        child = db.scalar(select(SessionRow).where(SessionRow.native_session_id == "child"))
        conflicted_parent = db.scalar(select(SessionRow).where(SessionRow.source_path == parent_path))
        assert child is not None
        assert conflicted_parent is not None
        assert conflicted_parent.native_session_id is None
        assert conflicted_parent.native_session_id_conflict
        assert conflicted_parent.native_session_id_candidates == ["parent", "replaced-parent"]
        assert child.parent_session_id is None
        assert child.parent_link_kind == "codex_parent_thread_id_inconsistent"

    duplicate_parent_path = capture("parent-copy.jsonl", "parent")
    with factory() as db:
        parents = list(db.scalars(select(SessionRow).where(SessionRow.native_session_id == "parent")))
        child = db.scalar(select(SessionRow).where(SessionRow.native_session_id == "child"))
        assert len(parents) == 1
        assert parents[0].source_path == duplicate_parent_path
        assert child is not None
        assert child.parent_native_session_id == "parent"
        assert child.parent_session_id is None
        assert child.parent_link_kind == "codex_parent_thread_id_inconsistent"

    capture("child.jsonl", "child", parent_id="other-parent")
    with factory() as db:
        child = db.scalar(select(SessionRow).where(SessionRow.native_session_id == "child"))
        assert child is not None
        assert child.parent_native_session_id is None
        assert child.parent_native_session_id_conflict
        assert child.parent_native_session_id_candidates == ["other-parent", "parent"]
        assert child.parent_session_id is None
        assert child.parent_link_kind == "codex_parent_thread_id_inconsistent"


if __name__ == "__main__":
    pytest_bazel.main()
