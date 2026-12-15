"""Exercise the dev launcher against the real backend and an isolated database."""

import os
from pathlib import Path

import pytest_bazel

from props.db.database import Database
from props.frontend.dev_server_testing import dev_server

# gazelle:include_dep //props/testing/fixtures:db
# gazelle:include_dep //testing:postgres_fixtures
pytest_plugins = ("testing.postgres_fixtures", "props.testing.fixtures.db")


def test_dev_server_reaches_backend(db: Database, tmp_path: Path) -> None:
    config = tmp_path / "config.toml"
    config.write_text(
        'backend_url = "http://127.0.0.1:8000"\nllm_proxy_url = "http://127.0.0.1:8001"\nagent_env = {}\n'
    )
    env = os.environ | db.config.to_env_dict() | {"PROPS_CONFIG_FILE": str(config)}
    headers = {"Authorization": f"Bearer {db.config.basic_auth_token}"}
    with dev_server("/api/stats/overview", env=env, headers=headers) as (_, response):
        assert response.headers["content-type"].split(";")[0] == "application/json"
        assert "example_counts" in response.json()


if __name__ == "__main__":
    pytest_bazel.main()
