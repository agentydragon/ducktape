"""Dispatcher Goose schema creation, idempotency and concurrent migration."""

import subprocess
from concurrent.futures import ThreadPoolExecutor

import pytest_bazel
from python.runfiles import Runfiles
from sqlalchemy import Engine, text

from agentplane.testing.postgres_url import go_postgres_url

_SERVICE = Runfiles.CreateOrRaise().root() / "ducktape/agentplane/controlplane/cmd/control-plane_/control-plane"
_VERSION = "runner_gateway_dispatcher_goose_version"


def test_migration_and_serving_require_different_inputs() -> None:
    migration = subprocess.run(
        [_SERVICE, "--migrate-only"], env={}, text=True, capture_output=True, timeout=10, check=False
    )
    assert migration.returncode == 1
    assert "AGENTPLANE_SESSIONS_DISPATCHER_DATABASE_URL" in migration.stderr

    serving = subprocess.run([_SERVICE], env={}, text=True, capture_output=True, timeout=10, check=False)
    assert serving.returncode == 2
    assert "AGENTPLANE_SESSIONS_CONFIG_FILE" in serving.stderr


def _run(url: str) -> None:
    result = subprocess.run(
        [_SERVICE, "--migrate-only"],
        env={"AGENTPLANE_SESSIONS_DISPATCHER_DATABASE_URL": go_postgres_url(url)},
        text=True,
        capture_output=True,
        timeout=60,
        check=False,
    )
    assert result.returncode == 0, (result.stdout, result.stderr)


def test_fresh_database_and_repeat_are_idempotent(empty_postgres_url: str, empty_postgres_engine: Engine) -> None:
    _run(empty_postgres_url)
    _run(empty_postgres_url)
    with empty_postgres_engine.connect() as conn:
        assert conn.scalar(text("SELECT to_regclass('dispatch_record') IS NOT NULL"))
        assert conn.scalar(text("SELECT to_regclass('session_record') IS NOT NULL"))
        assert not conn.scalar(
            text(
                "SELECT EXISTS ("
                "SELECT 1 FROM information_schema.columns "
                "WHERE table_schema = current_schema() "
                "AND table_name = 'session_record' AND column_name = 'creator_delegator_account_uid'"
                ")"
            )
        )


def test_concurrent_runners_serialize(empty_postgres_url: str, empty_postgres_engine: Engine) -> None:
    with ThreadPoolExecutor(max_workers=2) as pool:
        list(pool.map(_run, (empty_postgres_url, empty_postgres_url)))
    with empty_postgres_engine.connect() as conn:
        assert conn.scalar(text(f"SELECT count(*) FROM {_VERSION} WHERE version_id=56 AND is_applied")) == 1


if __name__ == "__main__":
    pytest_bazel.main()
